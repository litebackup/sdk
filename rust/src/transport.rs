//! HTTP/1.1 over the daemon's unix socket, with a small keep-alive pool.
//!
//! Each connection is a hyper `http1` connection on a [`UnixStream`], driven
//! by a task of its own. A GET whose reused connection turns out to be
//! closed before any byte of an answer arrives is sent once more, on a new
//! connection, and only once: the request never reached the daemon. Nothing
//! else is ever sent twice. The caller bounds the whole call, connecting,
//! the retry, the answer's head, and its whole body, with one deadline.

use std::io;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};

use bytes::Bytes;
use http_body_util::{BodyExt, Full, Limited};
use hyper::client::conn::http1::{self, SendRequest};
use hyper::header::{CONNECTION, CONTENT_TYPE, HOST};
use hyper::{Request, StatusCode};
use hyper_util::rt::TokioIo;
use tokio::io::{AsyncRead, AsyncWrite, ReadBuf};
use tokio::net::UnixStream;

use crate::error::BoxError;
use crate::wire::{
    CLIENT_VERSION_HEADER, Method, REQUEST_ID_HEADER, RESPONSE_LIMIT, SDK_VERSION_HEADER, sdk_version_value,
};

/// How many idle connections the pool keeps.
const POOL_SIZE: usize = 4;

/// One whole answer.
#[derive(Debug)]
pub(crate) struct Answer {
    pub(crate) status: u16,
    /// The daemon's version, empty when the answer has none.
    pub(crate) daemon_version: String,
    /// The `Litebackup-Request-ID` header, when the answer has one.
    pub(crate) request_id: Option<String>,
    pub(crate) body: Bytes,
}

/// Why a call ended without a whole answer.
#[derive(Debug)]
pub(crate) enum TransportFailure {
    /// The socket refused the connection, or the connection broke: what
    /// failed, and the hyper or I/O error that says why.
    Connection { message: String, source: BoxError },
    /// The answer's body is over [`RESPONSE_LIMIT`].
    TooLarge,
}

impl TransportFailure {
    fn connection(message: impl Into<String>, source: impl Into<BoxError>) -> Self {
        Self::Connection { message: message.into(), source: source.into() }
    }
}

/// One connection to the daemon: its sender, and how many bytes the daemon
/// has sent on it, which tells a request no answer reached from one whose
/// answer broke off.
#[derive(Debug)]
struct Connection {
    sender: SendRequest<Full<Bytes>>,
    bytes_read: Arc<AtomicU64>,
}

impl Connection {
    fn bytes_read(&self) -> u64 {
        self.bytes_read.load(Ordering::Relaxed)
    }
}

/// The connections of one client to one socket.
#[derive(Debug)]
pub(crate) struct Transport {
    socket_path: PathBuf,
    idle: Mutex<Vec<Connection>>,
}

impl Transport {
    pub(crate) fn new(socket_path: &Path) -> Self {
        Self { socket_path: socket_path.to_path_buf(), idle: Mutex::new(Vec::new()) }
    }

    /// Drops the idle connections, which ends their tasks.
    pub(crate) fn close_idle(&self) {
        self.idle_connections().clear();
    }

    fn idle_connections(&self) -> std::sync::MutexGuard<'_, Vec<Connection>> {
        // A panic while the lock was held leaves only a list of connections.
        self.idle.lock().unwrap_or_else(std::sync::PoisonError::into_inner)
    }

    /// Sends one request and reads its whole answer.
    pub(crate) async fn request(
        &self,
        method: Method,
        target: &str,
        body: Option<Vec<u8>>,
    ) -> Result<Answer, TransportFailure> {
        let mut retried = false;
        loop {
            let (mut connection, reused) = match self.idle_connection(retried) {
                Some(connection) => (connection, true),
                None => (self.connect().await?, false),
            };
            let request = build_request(method, target, body.clone())?;
            let read_before = connection.bytes_read();
            let response = match connection.sender.send_request(request).await {
                Ok(response) => response,
                // A GET on a reused connection that the daemon closed while
                // it was idle, before a byte of an answer arrived, never
                // reached the daemon: it goes once more, on a new connection.
                Err(error)
                    if reused
                        && !retried
                        && method == Method::Get
                        && connection.bytes_read() == read_before
                        && closed_connection(&error) =>
                {
                    drop(error);
                    retried = true;
                    continue;
                }
                Err(error) => return Err(TransportFailure::connection(error.to_string(), error)),
            };
            let status = response.status();
            let daemon_version = response
                .headers()
                .get(CLIENT_VERSION_HEADER)
                .and_then(|value| value.to_str().ok())
                .unwrap_or_default()
                .to_owned();
            let request_id = response
                .headers()
                .get(REQUEST_ID_HEADER)
                .and_then(|value| value.to_str().ok())
                .filter(|value| !value.is_empty())
                .map(str::to_owned);
            let reusable = !response
                .headers()
                .get(CONNECTION)
                .and_then(|value| value.to_str().ok())
                .is_some_and(|value| value.eq_ignore_ascii_case("close"));
            let body = Limited::new(response.into_body(), RESPONSE_LIMIT).collect().await.map_err(|error| {
                if error.is::<http_body_util::LengthLimitError>() {
                    TransportFailure::TooLarge
                } else {
                    TransportFailure::connection(format!("the daemon closed the connection mid-answer: {error}"), error)
                }
            })?;
            if reusable {
                self.return_connection(connection);
            }
            return Ok(Answer { status: status_code(status), daemon_version, request_id, body: body.to_bytes() });
        }
    }

    /// An idle connection that is still open, unless a new one is wanted.
    fn idle_connection(&self, fresh: bool) -> Option<Connection> {
        if fresh {
            return None;
        }
        let mut idle = self.idle_connections();
        while let Some(connection) = idle.pop() {
            if !connection.sender.is_closed() && connection.sender.is_ready() {
                return Some(connection);
            }
        }
        None
    }

    fn return_connection(&self, connection: Connection) {
        let mut idle = self.idle_connections();
        if idle.len() < POOL_SIZE && !connection.sender.is_closed() {
            idle.push(connection);
        }
    }

    async fn connect(&self) -> Result<Connection, TransportFailure> {
        let failed = |error: BoxError| {
            TransportFailure::connection(format!("connecting to {} failed: {error}", self.socket_path.display()), error)
        };
        let stream = UnixStream::connect(&self.socket_path).await.map_err(|error| failed(error.into()))?;
        let bytes_read = Arc::new(AtomicU64::new(0));
        let counted = ReadCounted { stream, bytes_read: Arc::clone(&bytes_read) };
        let (sender, driver) = http1::handshake(TokioIo::new(counted)).await.map_err(|error| failed(error.into()))?;
        // The connection's task ends when the daemon closes it or every
        // sender is dropped.
        let runtime = tokio::runtime::Handle::try_current().map_err(|error| failed(error.into()))?;
        runtime.spawn(async move {
            let _ = driver.await;
        });
        Ok(Connection { sender, bytes_read })
    }
}

/// Whether a request failed because its connection was closed or broken, as
/// a connection the daemon closed while it was idle is, rather than because
/// of what the daemon answered.
fn closed_connection(error: &hyper::Error) -> bool {
    if error.is_incomplete_message() || error.is_canceled() || error.is_closed() {
        return true;
    }
    let mut cause = std::error::Error::source(error);
    while let Some(current) = cause {
        if let Some(io_error) = current.downcast_ref::<io::Error>() {
            return matches!(
                io_error.kind(),
                io::ErrorKind::BrokenPipe
                    | io::ErrorKind::ConnectionReset
                    | io::ErrorKind::ConnectionAborted
                    | io::ErrorKind::NotConnected
                    | io::ErrorKind::UnexpectedEof
            );
        }
        cause = current.source();
    }
    false
}

/// A socket that counts the bytes read from it.
#[derive(Debug)]
struct ReadCounted {
    stream: UnixStream,
    bytes_read: Arc<AtomicU64>,
}

impl AsyncRead for ReadCounted {
    fn poll_read(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
        buffer: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        let before = buffer.filled().len();
        let polled = Pin::new(&mut self.stream).poll_read(context, buffer);
        let read = buffer.filled().len().saturating_sub(before);
        self.bytes_read.fetch_add(u64::try_from(read).unwrap_or(u64::MAX), Ordering::Relaxed);
        polled
    }
}

impl AsyncWrite for ReadCounted {
    fn poll_write(mut self: Pin<&mut Self>, context: &mut Context<'_>, buffer: &[u8]) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.stream).poll_write(context, buffer)
    }

    fn poll_write_vectored(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
        buffers: &[io::IoSlice<'_>],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.stream).poll_write_vectored(context, buffers)
    }

    fn is_write_vectored(&self) -> bool {
        self.stream.is_write_vectored()
    }

    fn poll_flush(mut self: Pin<&mut Self>, context: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.stream).poll_flush(context)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, context: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.stream).poll_shutdown(context)
    }
}

fn status_code(status: StatusCode) -> u16 {
    status.as_u16()
}

fn build_request(
    method: Method,
    target: &str,
    body: Option<Vec<u8>>,
) -> Result<Request<Full<Bytes>>, TransportFailure> {
    let mut builder = Request::builder()
        .method(method.as_str())
        .uri(target)
        .header(HOST, "litebackup")
        .header(SDK_VERSION_HEADER, sdk_version_value());
    if body.is_some() {
        builder = builder.header(CONTENT_TYPE, "application/json");
    }
    builder.body(Full::new(body.map(Bytes::from).unwrap_or_default())).map_err(|error| {
        TransportFailure::connection(format!("building the request to {target} failed: {error}"), error)
    })
}
