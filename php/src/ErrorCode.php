<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * LitebackupException::$errorCode: the daemon's codes, from the socket API
 * spec, and the ones the SDK raises itself with status 0. A code a newer
 * daemon answers with that this SDK does not know, and an answer that is
 * not a coded JSON error (http_<status>), decode to Unknown;
 * LitebackupException::describe() still names them.
 */
enum ErrorCode: string
{
    /** Another job or a continuous backup has a foreground backup's writer lock. */
    case Busy = 'busy';
    /** The wait was cancelled; the daemon may still finish the operation. */
    case Cancelled = 'cancelled';
    /** An offload or acquire was refused because the local file changed under it. */
    case Changed = 'changed';
    /** The server needs a newer litebackup on this machine. */
    case ClientUnsupported = 'client_unsupported';
    case Conflict = 'conflict';
    /**
     * An events cursor is older than the oldest event the daemon keeps; a
     * watch ends with it, and the caller picks a new cursor.
     */
    case CursorExpired = 'cursor_expired';
    /**
     * litebackup launch refused apiKey, a credential other than the one the
     * session's client locked its databases with; session->shutdown() with
     * the current credential releases them first.
     */
    case DrainRequired = 'drain_required';
    /** The file a restore or an acquire would write, or a journal file beside it, already exists. */
    case FileExists = 'file_exists';
    case Forbidden = 'forbidden';
    case Integrity = 'integrity';
    case Internal = 'internal';
    /** An argument failed local validation; nothing was sent. */
    case InvalidArgument = 'invalid_argument';
    /** litebackup launch ran and failed. */
    case LaunchFailed = 'launch_failed';
    case LimitExceeded = 'limit_exceeded';
    /** This machine lost the database's write lock, as a pool's lease does when another machine broke it. */
    case LockLost = 'lock_lost';
    /** Another machine writes the database. */
    case LockUnavailable = 'lock_unavailable';
    case MethodNotAllowed = 'method_not_allowed';
    case NotConfigured = 'not_configured';
    case NotDurable = 'not_durable';
    case NotFound = 'not_found';
    case PlanLimit = 'plan_limit';
    case RateLimited = 'rate_limited';
    /**
     * A backup rule on this machine owns the database and its write lock, so
     * it cannot be released; stop its backup instead.
     */
    case RuleDatabase = 'rule_database';
    /** The path already has a backup rule with different settings; LitebackupException::rule() is the saved rule. */
    case RuleExists = 'rule_exists';
    /** This SDK is older than the daemon accepts. */
    case SdkUnsupported = 'sdk_unsupported';
    /** A process still has the database open, so it cannot be released. */
    case StillOpen = 'still_open';
    /** The operation's timeout ran out. */
    case Timeout = 'timeout';
    case Unauthenticated = 'unauthenticated';
    case Unavailable = 'unavailable';
    case WrongServer = 'wrong_server';
    /** No litebackup binary was found to start the daemon or a foreground backup. */
    case BinaryNotFound = 'binary_not_found';
    /** The socket refused the connection or closed it mid-call. */
    case ConnectionFailed = 'connection_failed';
    /** The daemon is older than Version::MINIMUM_DAEMON_VERSION. */
    case DaemonUnsupported = 'daemon_unsupported';
    /** The client was closed. */
    case Closed = 'closed';
    /** The daemon answered 200 with a body the SDK cannot decode. */
    case InvalidResponse = 'invalid_response';
    /** A pool could not close or release a leased database; its leaseCleanup names the database. */
    case LeaseCleanupFailed = 'lease_cleanup_failed';
    /** A foreground backup failed without a code of its own; the message is the end of its error output. */
    case BackupFailed = 'backup_failed';
    case Unknown = 'unknown';
}
