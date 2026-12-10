<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Litebackup\AcquireDecision;
use Litebackup\AcquireResult;
use Litebackup\ArchivedVersion;
use Litebackup\BackupRule;
use Litebackup\DatabaseState;
use Litebackup\DatabaseStatus;
use Litebackup\DrainFailure;
use Litebackup\Durability;
use Litebackup\ErrorCode;
use Litebackup\Event;
use Litebackup\EventType;
use Litebackup\FailoverStatus;
use Litebackup\FullScanCount;
use Litebackup\PrefixReplica;
use Litebackup\ReadinessReason;
use Litebackup\ReleaseResult;
use Litebackup\RestorableVersion;
use Litebackup\RestoreResult;
use Litebackup\RevertResult;
use Litebackup\Role;
use Litebackup\ShutdownResult;
use Litebackup\Status;
use Litebackup\StatusSummary;
use Litebackup\StopBackupResult;
use Litebackup\SyncedState;
use Litebackup\WatchMethod;
use Litebackup\WriteProtection;
use Litebackup\Writer;
use Litebackup\WriterReadiness;

/**
 * Builds the public results from the generated wire models: durations in
 * seconds, closed sets as enums (a value this SDK does not know as
 * Unknown), absent booleans as false, and one null per field, never also an
 * empty string.
 *
 * @internal
 */
final class Decode
{
    /** Milliseconds as seconds, or null. */
    public static function seconds(?int $millis): ?float
    {
        return $millis === null ? null : $millis / 1000;
    }

    /** Text, or null for null and ''. */
    public static function text(?string $value): ?string
    {
        return $value === '' ? null : $value;
    }

    public static function role(?string $value): ?Role
    {
        return self::text($value) === null ? null : (Role::tryFrom((string) $value) ?? Role::Unknown);
    }

    public static function durability(?string $value): ?Durability
    {
        return self::text($value) === null ? null : (Durability::tryFrom((string) $value) ?? Durability::Unknown);
    }

    public static function errorCode(string $value): ErrorCode
    {
        return ErrorCode::tryFrom($value) ?? ErrorCode::Unknown;
    }

    public static function syncedState(Generated\SyncedState $wire): SyncedState
    {
        return new SyncedState($wire->version, $wire->stateDigest, $wire->time);
    }

    public static function archivedVersion(Generated\ArchivedVersion $wire): ArchivedVersion
    {
        return new ArchivedVersion($wire->version, $wire->archived);
    }

    public static function databaseStatus(Generated\DatabaseStatus $wire): DatabaseStatus
    {
        return new DatabaseStatus(
            name: $wire->name,
            path: $wire->path,
            role: self::role($wire->role) ?? Role::Unknown,
            state: DatabaseState::tryFrom($wire->state) ?? DatabaseState::Unknown,
            acquired: $wire->acquired,
            failover: $wire->failover,
            backupRuleId: self::text($wire->backupRuleId),
            localChanged: $wire->localChanged,
            syncedServer: self::syncedState($wire->syncedServer),
            syncedBucket: self::archivedVersion($wire->syncedBucket),
            journalMode: $wire->journalMode,
            pageCount: $wire->pageCount,
            syncCount: $wire->syncCount,
            hintMisses: $wire->hintMisses,
            fullScanReason: self::text($wire->fullScanReason),
            writerMachineLabel: self::text($wire->writerMachineLabel),
            error: self::text($wire->error),
            failed: $wire->failed,
            syncing: $wire->syncing,
            retrying: $wire->retrying,
            synced: $wire->synced,
            pending: $wire->pending,
            released: $wire->released,
            offloaded: $wire->offloaded,
            nextRetry: $wire->nextRetry,
            draining: $wire->draining ?? false,
            machineLabel: self::text($wire->machineLabel),
            maintenance: $wire->maintenance ?? false,
            offloadOnRelease: $wire->offloadOnRelease ?? false,
            offloadDurability: self::durability($wire->offloadDurability),
            fullScans: $wire->fullScans === null ? null : array_map(
                static fn(Generated\FullScanCount $count): FullScanCount => new FullScanCount(
                    $count->reason,
                    $count->count,
                    $count->bytes,
                    $count->scanned,
                ),
                $wire->fullScans,
            ),
        );
    }

    /**
     * @param list<Generated\DatabaseStatus> $wire
     * @return list<DatabaseStatus>
     */
    public static function databaseStatuses(array $wire): array
    {
        return array_map(self::databaseStatus(...), $wire);
    }

    public static function writer(Generated\Writer $wire): Writer
    {
        return new Writer(
            name: $wire->name,
            active: $wire->active,
            thisMachine: $wire->thisMachine,
            writerMachineLabel: self::text($wire->writerMachineLabel),
            lockAcquired: $wire->lockAcquired,
            leaseExpires: $wire->leaseExpires,
            leaseRemainingSeconds: self::seconds($wire->leaseRemainingMillis),
            lapsed: $wire->lapsed,
        );
    }

    /** The daemon's answer as it came, before the SDK takes its round trip off the lease. */
    public static function writerReadiness(Generated\WriterReadiness $wire): WriterReadiness
    {
        $reason = self::text($wire->reason);
        return new WriterReadiness(
            name: $wire->name,
            ready: $wire->ready,
            reason: $reason === null ? null : (ReadinessReason::tryFrom($reason) ?? ReadinessReason::Unknown),
            leaseRemainingSeconds: self::seconds($wire->leaseRemainingMillis),
        );
    }

    public static function acquireResult(Generated\AcquireResult $wire): AcquireResult
    {
        return new AcquireResult(
            self::databaseStatus($wire->database),
            AcquireDecision::tryFrom($wire->decision) ?? AcquireDecision::Unknown,
        );
    }

    public static function backupRule(Generated\BackupRule $wire): BackupRule
    {
        return new BackupRule(
            id: $wire->id,
            path: $wire->path,
            exclude: $wire->exclude ?? [],
            name: self::text($wire->name),
            prefix: self::text($wire->namePrefix),
            watch: WatchMethod::tryFrom($wire->watch) ?? WatchMethod::Unknown,
            maximumLocalDatabases: $wire->maximumLocalDatabases,
            offloadDurability: self::durability($wire->offloadDurability) ?? Durability::Server,
            offloadRollbackJournal: $wire->offloadRollbackJournal,
            failover: $wire->failover,
            latencySeconds: self::seconds($wire->latencyMillis),
        );
    }

    public static function stopBackupResult(Generated\StopBackupResult $wire): StopBackupResult
    {
        return new StopBackupResult($wire->leasePending);
    }

    public static function prefixReplica(Generated\PrefixReplica $wire): PrefixReplica
    {
        return new PrefixReplica(
            $wire->id,
            $wire->namePrefix,
            $wire->directory,
            WriteProtection::tryFrom($wire->writeProtection) ?? WriteProtection::Unknown,
            $wire->databaseCount,
        );
    }

    public static function releaseResult(Generated\ReleaseResult $wire): ReleaseResult
    {
        return new ReleaseResult(self::databaseStatus($wire->database), $wire->checkpointed, $wire->vacuumed, $wire->offloaded);
    }

    public static function restorableVersion(Generated\RestorableVersion $wire): RestorableVersion
    {
        return new RestorableVersion($wire->version, $wire->stateDigest, $wire->time, $wire->archived);
    }

    public static function restoreResult(Generated\RestoreResult $wire): RestoreResult
    {
        return new RestoreResult($wire->name, $wire->path, $wire->version, $wire->pageCount, $wire->pageSize, $wire->stateDigest);
    }

    public static function revertResult(Generated\RevertResult $wire): RevertResult
    {
        return new RevertResult(self::databaseStatus($wire->database), $wire->sourceVersion, $wire->version, $wire->stateDigest);
    }

    public static function shutdownResult(Generated\ShutdownResult $wire): ShutdownResult
    {
        return new ShutdownResult(
            $wire->releasedCount,
            array_map(
                static fn(Generated\DrainFailure $failure): DrainFailure => new DrainFailure(
                    $failure->name,
                    self::errorCode($failure->code),
                    $failure->message,
                    $failure->code,
                ),
                $wire->failures,
            ),
        );
    }

    public static function event(Generated\Event $wire): Event
    {
        return new Event(
            id: $wire->id,
            time: $wire->time,
            name: self::text($wire->name),
            type: EventType::tryFrom($wire->type) ?? EventType::Unknown,
            message: $wire->message,
            role: self::role($wire->role),
            path: self::text($wire->path),
        );
    }

    public static function status(Generated\Status $wire): Status
    {
        return new Status(
            nextCursor: self::text($wire->nextCursor),
            session: $wire->session,
            server: $wire->server,
            daemonVersion: $wire->clientVersion,
            leaseId: $wire->leaseId,
            leaseExpires: $wire->leaseExpires,
            watch: WatchMethod::tryFrom($wire->watch) ?? WatchMethod::Unknown,
            openFileLimit: $wire->openFileLimit,
            paused: self::text($wire->paused),
            unreadablePaths: array_map(self::event(...), $wire->unreadablePaths),
            databases: self::databaseStatuses($wire->databases),
        );
    }

    public static function statusSummary(Generated\StatusSummary $wire): StatusSummary
    {
        return new StatusSummary(
            $wire->total,
            $wire->pendingCount,
            $wire->syncingCount,
            $wire->retryingCount,
            $wire->syncedCount,
            $wire->waitingCount,
            $wire->offloadingCount,
            $wire->offloadedCount,
            $wire->stoppedCount,
            $wire->conflictedCount,
            $wire->errorCount,
        );
    }

    public static function failoverStatus(Generated\Failover $wire): FailoverStatus
    {
        return new FailoverStatus(
            $wire->name,
            $wire->path,
            self::role($wire->role) ?? Role::Unknown,
            self::databaseStatus($wire->database),
            self::writer($wire->writer),
        );
    }
}
