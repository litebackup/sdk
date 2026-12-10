import { LitebackupError } from "./errors.js";
import { lstatSync, mkdirSync, readFileSync } from "node:fs";
import { homedir, tmpdir, userInfo } from "node:os";
import { isAbsolute, join } from "node:path";

/** The session used when neither the caller nor LITEBACKUP_SESSION names one. */
export const defaultSession = "default";

/** Records a `litebackup install service` install, as litebackup reads it. */
export const systemConfigurationPath = "/etc/litebackup/client.json";

/** Matches litebackup's session names, which start with a letter or digit. */
const sessionPattern = /^[a-z0-9][a-z0-9._-]*$/;

/**
 * The newest format of a service install this SDK reads; Litebackup 2.0.0 wrote the first, 1.
 * It is the service records' own number, not the daemon's state format, and rises only when these records change.
 */
const serviceFormat = 1;

/** A service install: who runs it, if the system's, and where its sessions live. */
interface ServiceConfiguration {
  format: number;
  uid?: number;
  runtime_directory: string;
}

/**
 * Reads a service install, or undefined when there is none. A file of a
 * format before Litebackup 2.0.0's or newer than this SDK reads is refused,
 * so a caller never reaches another socket.
 */
function serviceConfiguration(path: string): ServiceConfiguration | undefined {
  let text: string;
  try {
    text = readFileSync(path, "utf8");
  } catch (error) {
    const code = (error as NodeJS.ErrnoException).code;
    if (code === "ENOENT" || code === "ENOTDIR") return undefined;
    throw new LitebackupError("invalid_argument", `reading ${path} failed: ${String(error)}`, 0, { cause: error });
  }
  let parsed: Partial<ServiceConfiguration> | null = null;
  try {
    parsed = JSON.parse(text) as Partial<ServiceConfiguration> | null;
  } catch {
    // Refused below.
  }
  const notService = `${path} is not a Litebackup 2.0.0 service configuration; start a fresh installation of Litebackup 2.0.0`;
  // The format is checked first: a newer one may change every other field.
  const format = parsed?.format;
  if (!Number.isSafeInteger(format) || (format as number) < 1) {
    throw new LitebackupError("invalid_argument", notService, 0);
  }
  if ((format as number) > serviceFormat) {
    throw new LitebackupError("invalid_argument", `${path} has service format ${String(format)}, newer than this SDK reads (${String(serviceFormat)}); upgrade the SDK`, 0);
  }
  if (typeof parsed?.runtime_directory !== "string" || !parsed.runtime_directory) {
    throw new LitebackupError("invalid_argument", notService, 0);
  }
  return parsed as ServiceConfiguration;
}

/**
 * Resolves the session name and its socket exactly as litebackup does. Where
 * `litebackup install service` ran as root, root and the service's user use
 * the service's socket under its runtime directory; where a user installed a
 * service of their own, that user uses the directory it recorded, whatever
 * this process's environment. Everyone else uses
 * $XDG_RUNTIME_DIR/litebackup/<session>/client.sock, or a per-user directory
 * under the temporary directory, which must be this user's alone.
 */
export function sessionSocket(
  session: string | undefined,
  environment: NodeJS.ProcessEnv,
  configurationPath: string = systemConfigurationPath,
): { session: string; socketPath: string } {
  const name = session || environment.LITEBACKUP_SESSION || defaultSession;
  if (!sessionPattern.test(name)) {
    throw new LitebackupError("invalid_argument", `session names use [a-z0-9._-] and start with a letter or digit, got ${JSON.stringify(name)}`, 0);
  }
  const uid = userInfo().uid;
  const system = serviceConfiguration(configurationPath);
  if (system && (uid === 0 || uid === system.uid)) {
    return { session: name, socketPath: join(system.runtime_directory, name, "client.sock") };
  }
  const home = environment.HOME || homedir();
  // A relative HOME is refused, as the litebackup command refuses it.
  if (!isAbsolute(home)) {
    throw new LitebackupError(
      "invalid_argument",
      `no home directory to keep Litebackup's files in (HOME is ${JSON.stringify(home)}); set HOME to an absolute directory`,
      0,
    );
  }
  const user = serviceConfiguration(join(home, ".config", "litebackup", "service.json"));
  if (user) {
    return { session: name, socketPath: join(user.runtime_directory, name, "client.sock") };
  }
  // A relative XDG_RUNTIME_DIR is ignored, as the litebackup command does.
  let runtimeRoot = environment.XDG_RUNTIME_DIR;
  if (!runtimeRoot || !isAbsolute(runtimeRoot)) {
    const temporary = environment.TMPDIR || tmpdir();
    if (!isAbsolute(temporary)) {
      throw new LitebackupError(
        "invalid_argument",
        `no temporary directory for the client socket (TMPDIR is ${JSON.stringify(temporary)}); set XDG_RUNTIME_DIR or TMPDIR to an absolute directory`,
        0,
      );
    }
    runtimeRoot = join(temporary, `litebackup-${uid}`);
    privateRuntimeDirectory(runtimeRoot, uid);
  }
  return { session: name, socketPath: join(runtimeRoot, "litebackup", name, "client.sock") };
}

/**
 * Makes sure the per-user runtime directory used without XDG_RUNTIME_DIR is
 * this user's own, as litebackup does: the temporary directory is shared, so
 * another local user could create it first and answer as the daemon. It
 * creates the directory with mode 0700 when it is missing, and refuses one
 * that is a symlink, is not a directory, belongs to another user, or is open
 * to anyone else.
 */
function privateRuntimeDirectory(directory: string, uid: number): void {
  try {
    mkdirSync(directory, { mode: 0o700 });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") {
      throw new LitebackupError("invalid_argument", `creating ${directory} failed: ${String(error)}`, 0, { cause: error });
    }
  }
  const status = lstatSync(directory);
  if (!status.isDirectory() || status.uid !== uid || (status.mode & 0o077) !== 0) {
    throw new LitebackupError(
      "invalid_argument",
      `${directory} is not a directory of this user's alone; remove it or set XDG_RUNTIME_DIR to this user's own directory`,
      0,
    );
  }
}
