import { request } from "node:http";

/** A response read whole from the client socket. */
export interface SocketResponse {
  status: number;
  headers: Record<string, string>;
  body: string;
}

/** Options for one request over the client's unix socket. */
export interface SocketRequest {
  socketPath: string;
  method: "GET" | "POST";
  path: string;
  headers: Record<string, string>;
  body?: string;
  signal?: AbortSignal;
}

/**
 * Sends one HTTP request over a unix socket and reads the whole response.
 * The client API answers small JSON documents, so buffering is fine. A GET
 * whose reused pooled connection turns out to be closed before any answer
 * arrives is sent once more, on a new connection: the request never reached
 * the daemon. Nothing else is ever sent twice.
 */
export async function socketFetch(options: SocketRequest): Promise<SocketResponse> {
  const first: Attempt = { newConnection: false, foundClosed: false };
  try {
    return await send(options, first);
  } catch (error) {
    if (!first.foundClosed || options.method !== "GET" || options.signal?.aborted) throw error;
    return send(options, { newConnection: true, foundClosed: false });
  }
}

/** One sending of a request: whether it takes a new connection, and whether its reused pooled connection was found closed before any answer. */
interface Attempt {
  newConnection: boolean;
  foundClosed: boolean;
}

/** Socket error codes of a connection the daemon closed while it sat idle in the pool. */
const closedConnectionCodes = new Set(["ECONNRESET", "EPIPE"]);

/** Sends the request once and records in attempt whether a reused connection was found closed. */
function send(options: SocketRequest, attempt: Attempt): Promise<SocketResponse> {
  return new Promise((resolve, reject) => {
    let answered = false;
    const outgoing = request(
      {
        socketPath: options.socketPath,
        method: options.method,
        path: options.path,
        headers: {
          ...options.headers,
          ...(options.body === undefined ? {} : { "content-type": "application/json", "content-length": Buffer.byteLength(options.body) }),
        },
        signal: options.signal,
        ...(attempt.newConnection ? { agent: false } : {}),
      },
      (incoming) => {
        answered = true;
        const chunks: Buffer[] = [];
        incoming.on("data", (chunk: Buffer) => chunks.push(chunk));
        incoming.on("error", reject);
        incoming.on("end", () => {
          const headers: Record<string, string> = {};
          for (const [name, value] of Object.entries(incoming.headers)) {
            if (typeof value === "string") {
              headers[name] = value;
            } else if (Array.isArray(value)) {
              headers[name] = value.join(", ");
            }
          }
          resolve({
            status: incoming.statusCode ?? 0,
            headers,
            body: Buffer.concat(chunks).toString("utf8"),
          });
        });
      },
    );
    outgoing.on("error", (error: NodeJS.ErrnoException) => {
      attempt.foundClosed = !answered && outgoing.reusedSocket && closedConnectionCodes.has(error.code ?? "");
      reject(error);
    });
    if (options.body !== undefined) {
      outgoing.write(options.body);
    }
    outgoing.end();
  });
}
