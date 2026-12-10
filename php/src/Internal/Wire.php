<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Closure;
use DateTimeImmutable;
use DateTimeInterface;
use DateTimeZone;
use JsonException;
use Litebackup\AcquireResult;
use Litebackup\BackupRule;
use Litebackup\DatabaseStatus;
use Litebackup\Durability;
use Litebackup\ErrorCode;
use Litebackup\FailoverStatus;
use Litebackup\LitebackupException;
use Litebackup\PrefixReplica;
use Litebackup\ReleaseResult;
use Litebackup\RestoreResult;
use Litebackup\RevertResult;
use Litebackup\ShutdownResult;
use Litebackup\Status;
use Litebackup\StatusSummary;
use Litebackup\StopBackupResult;
use Litebackup\Version;
use Litebackup\WatchMethod;
use Litebackup\WriteProtection;
use Litebackup\Writer;
use Litebackup\WriterReadiness;
use SplFileInfo;
use stdClass;
use Stringable;
use TypeError;
use UnexpectedValueException;
use ValueError;

/**
 * Request building and answer decoding, apart from the transport: every
 * operation is a method returning a Call, the request to send and how to
 * decode its answer.
 *
 * @internal
 */
final class Wire
{
    public const SDK_VERSION_HEADER = 'Litebackup-SDK-Version';
    public const CLIENT_VERSION_HEADER = 'litebackup-client-version';
    public const REQUEST_ID_HEADER = 'litebackup-request-id';
    public const SDK_VERSION_VALUE = 'php/' . Version::VERSION;
    /** Litebackup 2.0.0, which works with no 1.x peer; a daemon older than it is a 1.x daemon. */
    private const FIRST_VERSION = '2.0.0';
    /**
     * Added to a call's server-side timeout for its client-side deadline, so
     * the daemon's own timeout answer arrives first.
     */
    public const DEADLINE_GRACE_SECONDS = 30.0;
    public const EVENT_WAIT_SECONDS = 30.0;
    public const FIRST_RETRY_SECONDS = 0.25;
    public const MAXIMUM_RETRY_SECONDS = 10.0;
    /** The longest backup latency a rule may set: a day. */
    public const MAXIMUM_LATENCY_SECONDS = 86_400;
    /** Limits one answer. */
    public const RESPONSE_LIMIT = 64 << 20;
    public const JOURNAL_MODE_ROLLBACK = 'rollback';
    /** The page size of the list calls that read every page: the most a page holds. */
    public const LIST_PAGE_LIMIT = 1000;
    /** The page size of a page() call that does not set one. */
    public const DEFAULT_PAGE_LIMIT = 100;
    /** The minimum lease the daemon's writer readiness checks by default, in milliseconds. */
    public const DEFAULT_MINIMUM_LEASE_MILLIS = 5000;

    /** Errors that end an event watch instead of being retried. */
    public const TERMINAL_WATCH_CODES = [
        ErrorCode::SdkUnsupported,
        ErrorCode::DaemonUnsupported,
        ErrorCode::Closed,
        ErrorCode::Cancelled,
        ErrorCode::InvalidArgument,
        ErrorCode::CursorExpired,
    ];

    /** @return Closure(mixed): null */
    public static function nothing(): Closure
    {
        return static fn(mixed $value): mixed => null;
    }

    /**
     * Decodes an answer, throwing LitebackupException for anything but 200.
     *
     * @template T
     * @param Call<T> $call
     * @return T
     */
    public static function decodeAnswer(Call $call, int $status, string $body, ?string $requestId = null): mixed
    {
        if ($status !== 200) {
            throw self::responseError($status, $body, $requestId);
        }
        try {
            $decoded = json_decode($body, true, 512, JSON_THROW_ON_ERROR);
            return ($call->decoder)($decoded);
        } catch (JsonException|UnexpectedValueException|TypeError|ValueError $error) {
            throw Errors::fromCode(
                ErrorCode::InvalidResponse,
                'decoding ' . $call->path . ': ' . $error->getMessage(),
                $status,
                $error,
            );
        }
    }

    /**
     * A non-200 answer: a JSON object's code and message, or http_<status>
     * with the text. For any JSON object, with a code or without one, the
     * request ID is the object's request_id, or else the header's, and the
     * field is the object's field; an empty one is none. rule_exists carries
     * the saved rule.
     */
    public static function responseError(int $status, string $body, ?string $headerRequestId = null): LitebackupException
    {
        $text = self::validText($body);
        $headerRequestId = $headerRequestId === '' ? null : $headerRequestId;
        try {
            $shape = json_decode($text, false, 512, JSON_THROW_ON_ERROR);
            $decoded = json_decode($text, true, 512, JSON_THROW_ON_ERROR);
        } catch (JsonException) {
            $shape = $decoded = null;
        }
        if (!$shape instanceof stdClass || !is_array($decoded)) {
            return Errors::fromCode(ErrorCode::Unknown, trim($text), $status, null, $headerRequestId, null, null, 'http_' . $status);
        }
        $code = $decoded['code'] ?? null;
        $message = $decoded['message'] ?? null;
        $bodyRequestId = $decoded['request_id'] ?? null;
        $requestId = is_string($bodyRequestId) && $bodyRequestId !== '' ? $bodyRequestId : $headerRequestId;
        $bodyField = $decoded['field'] ?? null;
        $field = is_string($bodyField) && $bodyField !== '' ? $bodyField : null;
        if (!is_string($code) || $code === '') {
            return Errors::fromCode(
                ErrorCode::Unknown,
                is_string($message) ? $message : trim($text),
                $status,
                null,
                $requestId,
                $field,
                null,
                'http_' . $status,
            );
        }
        $errorCode = Decode::errorCode($code);
        return Errors::fromCode(
            $errorCode,
            is_string($message) ? $message : '',
            $status,
            null,
            $requestId,
            $field,
            self::savedRule($decoded['rule'] ?? null),
            $errorCode === ErrorCode::Unknown ? $code : '',
        );
    }

    /** The rule an error answer carries, or null when it has none or it does not decode. */
    private static function savedRule(mixed $value): ?BackupRule
    {
        if ($value === null) {
            return null;
        }
        try {
            return Decode::backupRule(Generated\BackupRule::fromWire($value));
        } catch (UnexpectedValueException|TypeError|ValueError) {
            return null;
        }
    }

    /** The text with invalid UTF-8 replaced, so it can go into an error message. */
    public static function validText(string $bytes): string
    {
        if (preg_match('//u', $bytes) === 1) {
            return $bytes;
        }
        if (function_exists('mb_scrub')) {
            return mb_scrub($bytes, 'UTF-8');
        }
        return (string) preg_replace('/[\x80-\xff]/', '?', $bytes);
    }

    /**
     * Orders dotted numeric versions, ignoring any -suffix; parts that are
     * not numbers count as zero.
     */
    public static function compareVersions(string $left, string $right): int
    {
        $parts = static function (string $version): array {
            $release = explode('-', $version, 2)[0];
            return array_map(
                static fn(string $part): int => preg_match('/\A\d+\z/', $part) === 1 ? (int) $part : 0,
                explode('.', $release),
            );
        };
        $leftParts = $parts($left);
        $rightParts = $parts($right);
        $length = max(count($leftParts), count($rightParts));
        for ($index = 0; $index < $length; $index++) {
            $comparison = ($leftParts[$index] ?? 0) <=> ($rightParts[$index] ?? 0);
            if ($comparison !== 0) {
                return $comparison;
            }
        }
        return 0;
    }

    /**
     * Refuses a daemon older than MINIMUM_DAEMON_VERSION, saying how to replace it. $sent says the
     * refused answer was to a call the daemon received, which it may have carried out.
     */
    public static function checkDaemonVersion(string $daemonVersion, ?string $session, bool $sent = false): void
    {
        if ($daemonVersion !== '' && self::compareVersions($daemonVersion, Version::MINIMUM_DAEMON_VERSION) >= 0) {
            return;
        }
        $reported = $daemonVersion === '' ? 'does not report its version' : 'is version ' . $daemonVersion;
        $acted = $sent ? 'The request was sent, and the daemon may have acted on it. ' : '';
        // A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
        $freshInstall = $daemonVersion !== '' && self::compareVersions($daemonVersion, self::FIRST_VERSION) < 0
            ? 'Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade data written by 1.x, '
                . 'so start a fresh installation. '
            : '';
        $drain = $session !== null ? 'litebackup drain --session ' . $session : 'litebackup drain';
        throw Errors::fromCode(
            ErrorCode::DaemonUnsupported,
            'the litebackup daemon ' . $reported . ', and this SDK needs ' . Version::MINIMUM_DAEMON_VERSION
            . ' or later. ' . $acted . $freshInstall
            . 'Upgrade the server and all clients together. First stop the daemon with `' . $drain . '`, '
            . 'or stop the service if `litebackup install service` runs it; '
            . 'then install litebackup ' . Version::MINIMUM_DAEMON_VERSION . ' on the server and all clients '
            . 'and restart them',
        );
    }

    /**
     * The connect probe every SDK sends.
     *
     * @return Call<Generated\Status>
     */
    public static function connectProbe(): Call
    {
        return Call::get('/v1/status/get', ['limit' => '1'], Generated\Status::fromWire(...));
    }

    /** Whether an optional argument holds something: not null and not ''. */
    public static function supplied(mixed $value): bool
    {
        return $value !== null && $value !== '';
    }

    /** A path as text: a string, an SplFileInfo, or anything Stringable. */
    public static function pathText(string|Stringable $source): string
    {
        if (is_string($source)) {
            return $source;
        }
        if ($source instanceof SplFileInfo) {
            return $source->getPathname();
        }
        return (string) $source;
    }

    /**
     * Resolves a path against the working directory and cleans it
     * lexically; the daemon needs absolute paths. A ~ is a name like any other.
     */
    public static function absolutePath(string|Stringable $source): string
    {
        $path = self::pathText($source);
        if (!str_starts_with($path, '/')) {
            $workingDirectory = getcwd();
            if ($workingDirectory === false) {
                throw Errors::invalidArgument('the working directory cannot be read, so ' . $path . ' cannot be resolved');
            }
            $path = $workingDirectory . '/' . $path;
        }
        $segments = [];
        foreach (explode('/', $path) as $segment) {
            if ($segment === '' || $segment === '.') {
                continue;
            }
            if ($segment === '..') {
                array_pop($segments);
                continue;
            }
            $segments[] = $segment;
        }
        return '/' . implode('/', $segments);
    }

    /**
     * A duration in seconds, or null when unset or zero, so the daemon's
     * default applies. Durations are seconds as an int or a float, such as
     * 90 or 1.5.
     */
    public static function seconds(int|float|null $duration, string $name): ?float
    {
        if ($duration === null) {
            return null;
        }
        $durationSeconds = (float) $duration;
        if (is_nan($durationSeconds) || $durationSeconds < 0) {
            throw Errors::invalidArgument($name . ' must not be negative');
        }
        if (is_infinite($durationSeconds)) {
            throw Errors::invalidArgument($name . ' must be finite');
        }
        return $durationSeconds === 0.0 ? null : $durationSeconds;
    }

    public static function millis(?float $durationSeconds): ?int
    {
        return $durationSeconds === null ? null : (int) round($durationSeconds * 1000);
    }

    /** UTC with Z, fractional seconds only when they are not zero. */
    public static function wireTime(DateTimeInterface $time): string
    {
        $utc = DateTimeImmutable::createFromInterface($time)->setTimezone(new DateTimeZone('UTC'));
        $text = $utc->format('Y-m-d\TH:i:s');
        $fraction = rtrim($utc->format('u'), '0');
        return $text . ($fraction === '' ? '' : '.' . $fraction) . 'Z';
    }

    /**
     * A request body without its unset fields: null, false, and '' are left out.
     *
     * @param array<string, mixed> $fields
     * @return array<string, mixed>
     */
    public static function compactBody(array $fields): array
    {
        return array_filter($fields, static fn(mixed $value): bool => $value !== null && $value !== false && $value !== '');
    }

    /** A page limit the daemon accepts: a whole number from 1 to 1000. */
    public static function pageLimit(int $limit): string
    {
        if ($limit < 1 || $limit > self::LIST_PAGE_LIMIT) {
            throw Errors::invalidArgument('the limit must be a whole number from 1 to 1000');
        }
        return (string) $limit;
    }

    /**
     * A list page's query: its cursor, when there is one, and its limit.
     *
     * @return array<string, string>
     */
    public static function pageQuery(?string $cursor, int $limit): array
    {
        $query = ['limit' => self::pageLimit($limit)];
        if ($cursor !== null && $cursor !== '') {
            $query['cursor'] = $cursor;
        }
        return $query;
    }

    /**
     * A durability a call sends: Server or Bucket, never None or Unknown.
     */
    public static function serverOrBucket(Durability $durability, string $name): string
    {
        if ($durability !== Durability::Server && $durability !== Durability::Bucket) {
            throw Errors::invalidArgument($name . ' must be server or bucket');
        }
        return $durability->value;
    }

    /** An offload durability as sent: null for the daemon's default, server. */
    public static function offloadDurability(Durability $durability): ?string
    {
        $checked = self::serverOrBucket($durability, 'offload durability');
        return $checked === Durability::Server->value ? null : $checked;
    }

    /** A replica's write protection as sent, or null for the daemon's default. */
    public static function writeProtection(?WriteProtection $writeProtection): ?string
    {
        if ($writeProtection === WriteProtection::Unknown) {
            throw Errors::invalidArgument('write protection must be lock, detect, or none');
        }
        return $writeProtection?->value;
    }

    /**
     * Decodes an answer as a generated model, then as the public result.
     *
     * @template W of object
     * @template R
     * @param Closure(mixed): W $wire
     * @param Closure(W): R $result
     * @return Closure(mixed): R
     */
    private static function decoded(Closure $wire, Closure $result): Closure
    {
        return static fn(mixed $value): mixed => $result($wire($value));
    }

    /** @return Call<StatusSummary> */
    public static function summary(): Call
    {
        return Call::get(
            '/v1/status/get-summary',
            [],
            self::decoded(Generated\StatusSummary::fromWire(...), Decode::statusSummary(...)),
        );
    }

    /** @return Call<Status> */
    public static function status(?string $cursor, int $limit): Call
    {
        return Call::get(
            '/v1/status/get',
            self::pageQuery($cursor, $limit),
            self::decoded(Generated\Status::fromWire(...), Decode::status(...)),
        );
    }

    /** @return Call<Generated\DatabaseStatusList> */
    public static function databasesPage(?string $cursor, int $limit): Call
    {
        return Call::get('/v1/databases/list', self::pageQuery($cursor, $limit), Generated\DatabaseStatusList::fromWire(...));
    }

    /** @return Call<DatabaseStatus> */
    public static function database(string $name): Call
    {
        return Call::get(
            '/v1/databases/get',
            ['name' => $name],
            self::decoded(Generated\DatabaseStatus::fromWire(...), Decode::databaseStatus(...)),
        );
    }

    /** @return Call<DatabaseStatus> */
    public static function sync(string $name, ?float $deadlineSeconds): Call
    {
        $call = Call::post(
            '/v1/databases/sync',
            ['name' => $name],
            self::decoded(Generated\DatabaseStatus::fromWire(...), Decode::databaseStatus(...)),
        );
        return $deadlineSeconds === null ? $call : $call->withAnswerDeadline($deadlineSeconds);
    }

    /** @return Call<DatabaseStatus> */
    public static function offload(string $name, ?Durability $durability): Call
    {
        $body = ['name' => $name] + self::compactBody([
            'durability' => $durability === null ? null : self::serverOrBucket($durability, 'offload durability'),
        ]);
        return Call::post(
            '/v1/databases/offload',
            $body,
            self::decoded(Generated\DatabaseStatus::fromWire(...), Decode::databaseStatus(...)),
        );
    }

    /** @return Call<Writer> */
    public static function writer(string $name): Call
    {
        return Call::get(
            '/v1/databases/get-writer',
            ['name' => $name],
            self::decoded(Generated\Writer::fromWire(...), Decode::writer(...)),
        );
    }

    /**
     * The daemon's writer readiness, with the minimum lease sent only when
     * it is not the daemon's default.
     *
     * @return Call<WriterReadiness>
     */
    public static function writerReady(string $name, int $minimumLeaseMillis, float $timeoutSeconds): Call
    {
        $query = ['name' => $name];
        if ($minimumLeaseMillis !== self::DEFAULT_MINIMUM_LEASE_MILLIS) {
            $query['minimum_lease_millis'] = (string) $minimumLeaseMillis;
        }
        return Call::get(
            '/v1/databases/check-writer-readiness',
            $query,
            self::decoded(Generated\WriterReadiness::fromWire(...), Decode::writerReadiness(...)),
        )->withAnswerDeadline($timeoutSeconds);
    }

    /** @return Call<Generated\VersionList> */
    public static function versionsPage(string $name, ?string $cursor, ?int $limit): Call
    {
        $query = ['name' => $name];
        if ($cursor !== null && $cursor !== '') {
            $query['cursor'] = $cursor;
        }
        if ($limit !== null) {
            $query['limit'] = (string) $limit;
        }
        return Call::get('/v1/databases/list-versions', $query, Generated\VersionList::fromWire(...));
    }

    /** @return Call<RestoreResult> */
    public static function restore(
        string $name,
        string|Stringable $path,
        ?int $version,
        ?DateTimeInterface $time,
        ?int $umask,
    ): Call {
        if (!self::supplied(self::pathText($path))) {
            throw Errors::invalidArgument('restore needs a path to write to');
        }
        if ($version !== null && $time !== null) {
            throw Errors::invalidArgument('restore takes a version or a time, not both');
        }
        $body = ['name' => $name, 'path' => self::absolutePath($path)];
        if ($version !== null) {
            $body['version'] = $version;
        }
        if ($time !== null) {
            $body['time'] = self::wireTime($time);
        }
        $body['umask'] = Umask::requestUmask($umask);
        return Call::post(
            '/v1/databases/restore',
            $body,
            self::decoded(Generated\RestoreResult::fromWire(...), Decode::restoreResult(...)),
        );
    }

    /** @return Call<RevertResult> */
    public static function revert(string $name, ?int $version, ?DateTimeInterface $time): Call
    {
        if (($version === null) === ($time === null)) {
            throw Errors::invalidArgument('revert takes a version or a time, one of them');
        }
        $body = ['name' => $name];
        if ($version !== null) {
            if ($version < 1) {
                throw Errors::invalidArgument('revert needs a positive whole version');
            }
            $body['version'] = $version;
        }
        if ($time !== null) {
            $body['time'] = self::wireTime($time);
        }
        return Call::post(
            '/v1/databases/revert',
            $body,
            self::decoded(Generated\RevertResult::fromWire(...), Decode::revertResult(...)),
        );
    }

    /** @return Call<AcquireResult> */
    public static function acquire(
        string $name,
        string|Stringable|null $path,
        bool $requireExisting,
        bool $discardLocal,
        bool $offloadOnRelease,
        Durability $offloadDurability,
        bool $maintenance,
        int|float|null $timeout,
        ?int $umask,
        int|float|null $lockTimeout,
        ?string $machineLabel,
    ): Call {
        $timeoutSeconds = self::seconds($timeout, 'the acquire timeout');
        $lockTimeoutSeconds = self::seconds($lockTimeout, 'the lock timeout');
        // name is required, so it is sent even when empty and the daemon answers for it.
        $body = ['name' => $name] + self::compactBody([
            'path' => $path !== null && self::supplied(self::pathText($path)) ? self::absolutePath($path) : null,
            'maintenance' => $maintenance,
            'existing' => $requireExisting,
            'discard_local' => $discardLocal,
            'offload_on_release' => $offloadOnRelease,
            'offload_durability' => self::offloadDurability($offloadDurability),
            'machine_label' => $machineLabel,
            'timeout_millis' => self::millis($timeoutSeconds),
            'lock_timeout_millis' => self::millis($lockTimeoutSeconds),
        ]);
        $body['umask'] = Umask::requestUmask($umask);
        // No timeout leaves the call without a deadline, as the daemon applies its own.
        $callSeconds = $timeoutSeconds === null ? null : $timeoutSeconds + ($lockTimeoutSeconds ?? 0.0);
        return Call::post(
            '/v1/databases/acquire',
            $body,
            self::decoded(Generated\AcquireResult::fromWire(...), Decode::acquireResult(...)),
            $callSeconds,
        );
    }

    /** @return Call<ReleaseResult> */
    public static function release(string $name, ?Durability $durability, bool $offload, int|float|null $timeout): Call
    {
        $timeoutSeconds = self::seconds($timeout, 'the release timeout');
        $body = ['name' => $name] + self::compactBody([
            'durability' => $durability === null ? null : self::serverOrBucket($durability, 'durability'),
            'offload' => $offload,
            'timeout_millis' => self::millis($timeoutSeconds),
        ]);
        return Call::post(
            '/v1/databases/release',
            $body,
            self::decoded(Generated\ReleaseResult::fromWire(...), Decode::releaseResult(...)),
            $timeoutSeconds,
        );
    }

    /**
     * @param list<string>|null $exclude
     * @return Call<BackupRule>
     */
    public static function startBackup(
        string|Stringable $source,
        ?string $name,
        ?string $prefix,
        ?array $exclude,
        int|float|null $latency,
        Durability $offloadDurability,
        ?WatchMethod $watch,
        ?int $maximumLocalDatabases,
        bool $offloadRollbackJournal,
    ): Call {
        if (!self::supplied(self::pathText($source))) {
            throw Errors::invalidArgument('backup needs a path');
        }
        if (self::supplied($name) && self::supplied($prefix)) {
            throw Errors::invalidArgument('choose a name or a prefix');
        }
        if ($watch === WatchMethod::Unknown) {
            throw Errors::invalidArgument('watch must be inotify or poll');
        }
        $latencySeconds = self::seconds($latency, 'the backup latency');
        if ($latencySeconds !== null && $latencySeconds > self::MAXIMUM_LATENCY_SECONDS) {
            throw Errors::invalidArgument('a backup latency must be at most 24 hours');
        }
        $body = self::compactBody([
            'path' => self::absolutePath($source),
            'name' => $name,
            'name_prefix' => $prefix,
            'exclude' => $exclude === [] ? null : $exclude,
            'watch' => $watch?->value,
            'maximum_local_databases' => $maximumLocalDatabases === 0 ? null : $maximumLocalDatabases,
            'offload_durability' => self::offloadDurability($offloadDurability),
            'offload_rollback_journal' => $offloadRollbackJournal,
            'latency_millis' => self::millis($latencySeconds),
        ]);
        return Call::post(
            '/v1/backup-rules/start',
            $body,
            self::decoded(Generated\BackupRule::fromWire(...), Decode::backupRule(...)),
        );
    }

    /** @return Call<StopBackupResult> */
    public static function stopBackup(string $name): Call
    {
        if ($name === '') {
            throw Errors::invalidArgument('stopping a backup needs a name');
        }
        return Call::post(
            '/v1/backup-rules/stop',
            ['name' => $name],
            self::decoded(Generated\StopBackupResult::fromWire(...), Decode::stopBackupResult(...)),
        );
    }

    /** @return Call<StopBackupResult> */
    public static function stopRule(string $ruleId): Call
    {
        if ($ruleId === '') {
            throw Errors::invalidArgument('stopping a rule needs its ID');
        }
        return Call::post(
            '/v1/backup-rules/stop',
            ['rule_id' => $ruleId],
            self::decoded(Generated\StopBackupResult::fromWire(...), Decode::stopBackupResult(...)),
        );
    }

    /** @return Call<Generated\BackupList> */
    public static function rulesPage(?string $cursor, int $limit): Call
    {
        return Call::get('/v1/backup-rules/list', self::pageQuery($cursor, $limit), Generated\BackupList::fromWire(...));
    }

    /** @return Call<DatabaseStatus> */
    public static function startReplica(
        string $name,
        string|Stringable|null $path,
        ?WriteProtection $writeProtection,
        int|float|null $timeout,
    ): Call {
        $timeoutSeconds = self::seconds($timeout, 'the replica timeout');
        $body = self::compactBody([
            'name' => $name,
            'path' => $path !== null && self::supplied(self::pathText($path)) ? self::absolutePath($path) : null,
            'write_protection' => self::writeProtection($writeProtection),
            'timeout_millis' => self::millis($timeoutSeconds),
        ]);
        $decoder = static function (mixed $value): DatabaseStatus {
            $started = Generated\ReplicaResult::fromWire($value);
            if ($started->database === null) {
                throw new UnexpectedValueException('the daemon did not return the replica');
            }
            return Decode::databaseStatus($started->database);
        };
        return Call::post('/v1/replicas/start', $body, $decoder, $timeoutSeconds);
    }

    /** @return Call<PrefixReplica> */
    public static function startPrefixReplica(
        string $prefix,
        string|Stringable $directory,
        ?WriteProtection $writeProtection,
    ): Call {
        if (!self::supplied(self::pathText($directory))) {
            throw Errors::invalidArgument('replicating a prefix needs a directory');
        }
        $body = ['name_prefix' => $prefix] + self::compactBody([
            'directory' => self::absolutePath($directory),
            'write_protection' => self::writeProtection($writeProtection),
        ]);
        $decoder = static function (mixed $value): PrefixReplica {
            $started = Generated\ReplicaResult::fromWire($value);
            if ($started->prefixReplica === null) {
                throw new UnexpectedValueException('the daemon did not return the prefix replica');
            }
            return Decode::prefixReplica($started->prefixReplica);
        };
        return Call::post('/v1/replicas/start', $body, $decoder);
    }

    /** @return Call<Generated\ReplicaList> */
    public static function replicasPage(?string $cursor): Call
    {
        return Call::get(
            '/v1/replicas/list',
            self::pageQuery($cursor, self::LIST_PAGE_LIMIT),
            Generated\ReplicaList::fromWire(...),
        );
    }

    /** @return Call<null> */
    public static function stopReplica(string $name): Call
    {
        return Call::post('/v1/replicas/stop', ['name' => $name], self::nothing());
    }

    /** @return Call<null> */
    public static function stopPrefixReplica(string $prefix, string|Stringable $directory): Call
    {
        if (!self::supplied(self::pathText($directory))) {
            throw Errors::invalidArgument('stopping a prefix replica needs a directory');
        }
        return Call::post(
            '/v1/replicas/stop',
            ['name_prefix' => $prefix, 'directory' => self::absolutePath($directory)],
            self::nothing(),
        );
    }

    /**
     * One page of events after an event ID, or after a page's cursor, with
     * the daemon waiting up to waitSeconds for one. The wire follows events
     * by ID only, so a cursor is the decimal event ID a previous page ended
     * at, sent exactly as given as after_event_id, "0" included. An after of
     * 0 is the daemon's default and is left out.
     *
     * @return Call<Generated\EventList>
     */
    public static function eventsPage(int $after = 0, ?float $waitSeconds = null, ?int $limit = null, ?string $cursor = null): Call
    {
        $query = [];
        if ($cursor !== null && $cursor !== '') {
            $query['after_event_id'] = (string) self::eventCursor($cursor);
        } elseif ($after !== 0) {
            $query['after_event_id'] = (string) $after;
        }
        // A wait that comes to 0 ms is no wait: wait_millis=0 is never sent.
        $waitMillis = self::millis($waitSeconds);
        if ($waitMillis !== null && $waitMillis !== 0) {
            $query['wait_millis'] = (string) $waitMillis;
        }
        if ($limit !== null && $limit !== 0) {
            $query['limit'] = (string) $limit;
        }
        return Call::get('/v1/events/list', $query, self::eventList(...), $waitSeconds);
    }

    /**
     * An event page answer, which must have next_event_id: read as 0, a
     * missing one would follow the log again from its oldest event.
     */
    private static function eventList(mixed $value): Generated\EventList
    {
        if (is_array($value) && ($value['next_event_id'] ?? null) === null) {
            throw new UnexpectedValueException('the daemon answered an event page without next_event_id');
        }
        return Generated\EventList::fromWire($value);
    }

    /**
     * The event ID an event page's cursor names: the decimal digits of an
     * integer from 0 to PHP_INT_MAX, with no sign or leading zero. Anything
     * else is invalid_argument, checked before the text becomes an int, so
     * nothing larger is cut down to PHP_INT_MAX.
     */
    public static function eventCursor(string $cursor): int
    {
        $largest = (string) PHP_INT_MAX;
        $decimal = preg_match('/\A(?:0|[1-9][0-9]*)\z/', $cursor) === 1;
        $withinRange = strlen($cursor) < strlen($largest)
            || (strlen($cursor) === strlen($largest) && strcmp($cursor, $largest) <= 0);
        if (!$decimal || !$withinRange) {
            throw Errors::invalidArgument('the cursor is not one an event page returned');
        }
        return (int) $cursor;
    }

    /** @return Call<ShutdownResult> */
    public static function shutdown(?Durability $durability, int|float|null $timeout): Call
    {
        if ($durability === Durability::Unknown) {
            throw Errors::invalidArgument('durability must be none, server, or bucket');
        }
        $timeoutSeconds = self::seconds($timeout, 'the shutdown timeout');
        $body = self::compactBody([
            'durability' => $durability?->value,
            'timeout_millis' => self::millis($timeoutSeconds),
        ]);
        return Call::post(
            '/v1/sessions/shutdown',
            $body,
            self::decoded(Generated\ShutdownResult::fromWire(...), Decode::shutdownResult(...)),
            $timeoutSeconds,
        );
    }

    /** @return Call<FailoverStatus> */
    public static function startFailover(
        string|Stringable $path,
        ?string $name,
        int|float|null $timeout,
        bool $discardLocal,
    ): Call {
        if (!self::supplied(self::pathText($path))) {
            throw Errors::invalidArgument('failover needs a path');
        }
        $timeoutSeconds = self::seconds($timeout, 'the failover timeout');
        $body = self::compactBody([
            'path' => self::absolutePath($path),
            'name' => $name,
            'timeout_millis' => self::millis($timeoutSeconds),
            'discard_local' => $discardLocal,
        ]);
        return Call::post(
            '/v1/failovers/start',
            $body,
            self::decoded(Generated\Failover::fromWire(...), Decode::failoverStatus(...)),
            $timeoutSeconds,
        );
    }

    public static function terminalWatchError(LitebackupException $error): bool
    {
        return in_array($error->errorCode, self::TERMINAL_WATCH_CODES, true);
    }
}
