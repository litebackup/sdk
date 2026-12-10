<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Litebackup\BackupRule;
use Litebackup\ErrorCode;
use Litebackup\ErrorGroup;
use Litebackup\LitebackupException;
use Throwable;

/**
 * Makes the SDK's errors.
 *
 * @internal
 */
final class Errors
{
    public static function fromCode(
        ErrorCode $code,
        string $message,
        int $status = 0,
        ?Throwable $previous = null,
        ?string $requestId = null,
        ?string $field = null,
        ?BackupRule $rule = null,
        string $reportedCode = '',
    ): LitebackupException {
        return new LitebackupException($code, $message, $status, $previous, $requestId, $field, $rule, $reportedCode);
    }

    /** The error for a failed local check. */
    public static function invalidArgument(string $message): LitebackupException
    {
        return new LitebackupException(ErrorCode::InvalidArgument, $message);
    }

    /** The error of a call whose client was closed. */
    public static function closed(string $message = 'the client is closed'): LitebackupException
    {
        return new LitebackupException(ErrorCode::Closed, $message);
    }

    /**
     * Throws one error alone, or several as an ErrorGroup, first one first;
     * returns when there are none.
     *
     * @param list<Throwable> $failures
     */
    public static function throwTogether(array $failures, string $message): void
    {
        if (count($failures) === 1) {
            throw $failures[0];
        }
        if ($failures !== []) {
            throw new ErrorGroup($message, $failures);
        }
    }
}
