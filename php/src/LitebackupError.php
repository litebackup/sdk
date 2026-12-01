<?php

declare(strict_types=1);

namespace Litebackup;

use RuntimeException;
use Throwable;

/**
 * Every failure the SDK raises: the daemon's answer, or an error the SDK
 * raised itself with status 0.
 *
 * The wire code is errorCode, a string such as lock_unavailable, because
 * Exception::getCode() is final and an integer. attributes holds the answer's
 * fields besides code, message, request_id, and field, except those whose
 * value is null, under their wire names, such as rule for rule_exists from
 * backups->start. For lease_cleanup_failed it holds step,
 * name, path, and acquired or durability. The underlying error, when there
 * is one, is getPrevious(). requestId is the body's request_id, or else the
 * Litebackup-Request-ID header, or else null: quote it when reporting a
 * problem. field is the request field at fault, or null.
 */
class LitebackupError extends RuntimeException
{
    /**
     * @param array<string, mixed> $attributes
     */
    public function __construct(
        public readonly string $errorCode,
        string $message,
        public readonly int $status = 0,
        public readonly array $attributes = [],
        ?Throwable $previous = null,
        public readonly ?string $requestId = null,
        public readonly ?string $field = null,
    ) {
        parent::__construct($message, 0, $previous);
    }

    /** The error for a failed local check. */
    public static function invalidArgument(string $message): self
    {
        return new self(ErrorCode::INVALID_ARGUMENT, $message);
    }

    /** The code and the message, as a log line shows them. */
    public function describe(): string
    {
        return $this->errorCode . ': ' . $this->getMessage();
    }
}
