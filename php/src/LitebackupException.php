<?php

declare(strict_types=1);

namespace Litebackup;

use RuntimeException;
use Throwable;

/**
 * Every failure the SDK raises: the daemon's answer, or an error the SDK
 * raised itself with status 0. There is one exception type; check a code
 * with isCode():
 *
 *     catch (LitebackupException $error) {
 *         if (!$error->isCode(ErrorCode::LockUnavailable)) {
 *             throw $error;
 *         }
 *     }
 *
 * Exception::getCode() is final and an integer, so the code is two
 * properties: errorCode, an ErrorCode that is ErrorCode::Unknown for a code
 * this SDK does not know, and reportedCode, always the code as sent, such
 * as a newer daemon's code or http_502. rule() is the saved rule a
 * rule_exists answer carries, and leaseCleanup the leased database a
 * lease_cleanup_failed error could not clean up. The underlying error, when
 * there is one, is getPrevious(). requestId is the answer's request_id, or
 * else the Litebackup-Request-ID header, or else null: quote it when
 * reporting a problem. field is the request field at fault, or null.
 */
final class LitebackupException extends RuntimeException
{
    /** the code as sent; errorCode's value when the SDK raised the error itself */
    public readonly string $reportedCode;

    /**
     * @param string $reportedCode the code as the daemon answered it, when
     *     it is not errorCode's value; empty means errorCode's value
     * @param ?LeaseCleanup $leaseCleanup the leased database a pool could
     *     not clean up, with code lease_cleanup_failed
     */
    public function __construct(
        public readonly ErrorCode $errorCode,
        string $message,
        public readonly int $status = 0,
        ?Throwable $previous = null,
        public readonly ?string $requestId = null,
        public readonly ?string $field = null,
        private readonly ?BackupRule $savedRule = null,
        string $reportedCode = '',
        public readonly ?LeaseCleanup $leaseCleanup = null,
    ) {
        parent::__construct($message, 0, $previous);
        $this->reportedCode = $reportedCode !== '' ? $reportedCode : $errorCode->value;
    }

    /**
     * Whether the code as sent is $code. A string matches a code this SDK
     * does not know; ErrorCode::Unknown matches no error.
     */
    public function isCode(ErrorCode|string $code): bool
    {
        if ($code === ErrorCode::Unknown) {
            return false;
        }
        return $this->reportedCode === ($code instanceof ErrorCode ? $code->value : $code);
    }

    /** The saved rule a rule_exists answer carries, or null. */
    public function rule(): ?BackupRule
    {
        return $this->savedRule;
    }

    /** The code as sent and the message, as a log line shows them. */
    public function describe(): string
    {
        return $this->reportedCode . ': ' . $this->getMessage();
    }
}
