//! A caller's signal to stop waiting: [`Cancellation`].

use tokio_util::sync::CancellationToken;

/// Stops a pool lease's waits once cancelled, as an `AbortSignal` does in
/// TypeScript: see [`LeaseOptions::cancellation`](crate::LeaseOptions::cancellation).
/// Clones share one state, so cancelling any clone cancels them all.
///
/// Every other call stops waiting when its future is dropped, as in
/// `tokio::select!`, so it takes no cancellation.
///
/// ```
/// let cancellation = litebackup::Cancellation::new();
/// let options = litebackup::LeaseOptions::default().cancellation(cancellation.clone());
/// cancellation.cancel();
/// assert!(cancellation.is_cancelled());
/// # drop(options);
/// ```
#[derive(Debug, Clone, Default)]
pub struct Cancellation {
    token: CancellationToken,
}

impl Cancellation {
    /// A cancellation not yet cancelled.
    #[must_use]
    pub fn new() -> Self {
        Self::default()
    }

    /// Cancels it, and every clone of it. Cancelling again does nothing.
    pub fn cancel(&self) {
        self.token.cancel();
    }

    /// Whether it was cancelled.
    #[must_use]
    pub fn is_cancelled(&self) -> bool {
        self.token.is_cancelled()
    }

    /// Completes once it is cancelled, at once when it already was.
    pub async fn cancelled(&self) {
        self.token.cancelled().await;
    }
}
