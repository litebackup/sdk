<?php

declare(strict_types=1);

namespace Litebackup;

use Generator;
use Litebackup\Internal\ChildCommand;
use Litebackup\Internal\Daemon;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Errors;
use Litebackup\Internal\Foreground;
use Litebackup\Internal\Generated;
use Litebackup\Internal\Wire;
use Stringable;

/** Continuous backup rules and one-shot backup jobs: $litebackup->backups. */
final class Backups
{
    /** @internal Use $litebackup->backups. */
    public function __construct(private readonly Daemon $daemon) {}

    /**
     * Saves a continuous backup rule for a file, directory, or glob; returns
     * once the daemon saved it. Starting the same path again with the same
     * settings returns the saved rule, so call it on every start. Different
     * settings for a saved path throw rule_exists, whose
     * rule() is the saved rule.
     *
     * $latency is how long a change may wait before the daemon sends it to
     * the server, in seconds, up to a day; the daemon sends at most one
     * version per database per latency period. Null or 0 uses the server's
     * backup latency. $offloadDurability is what $maximumLocalDatabases
     * waits for before it removes a copy: Server or Bucket.
     *
     * @param list<string>|null $exclude file or directory patterns to skip
     */
    public function start(
        string|Stringable $source,
        ?string $name = null,
        ?string $prefix = null,
        ?array $exclude = null,
        int|float|null $latency = null,
        Durability $offloadDurability = Durability::Server,
        ?WatchMethod $watch = null,
        ?int $maximumLocalDatabases = null,
        bool $offloadRollbackJournal = false,
    ): BackupRule {
        return $this->daemon->call(Wire::startBackup(
            $source,
            $name,
            $prefix,
            $exclude,
            $latency,
            $offloadDurability,
            $watch,
            $maximumLocalDatabases,
            $offloadRollbackJournal,
        ));
    }

    /**
     * Runs one foreground backup job and returns once it exits, after the
     * chosen destination, Server or Bucket, acknowledged it. With a timeout,
     * in seconds, a job still running 30 seconds after it ran out is killed
     * and throws timeout.
     */
    public function once(
        string|Stringable $source,
        ?string $name = null,
        ?string $prefix = null,
        int|float|null $timeout = null,
        Durability $durability = Durability::Server,
    ): void {
        $this->daemon->ensureOpen();
        $settings = $this->daemon->settings;
        $command = $settings->foregroundCommand($source, $name, $prefix, $durability, $timeout);
        $deadline = Foreground::jobDeadline($timeout);
        $job = Foreground::startJob($command, $settings->foregroundEnvironment());
        $this->daemon->addJob($job);
        $finished = false;
        try {
            $timedOut = !$job->awaitExit($deadline);
            if ($timedOut) {
                $job->signal(ChildCommand::SIGNAL_KILL);
                $job->awaitExit(null);
            }
            $job->drain(Foreground::DRAIN_SECONDS);
            $finished = true;
        } finally {
            // An exception from inside the wait, such as one a signal
            // handler threw, never leaves the job running.
            if (!$finished) {
                $job->signal(ChildCommand::SIGNAL_KILL);
                $job->awaitExit(null);
            }
            $this->daemon->removeJob($job);
            $job->close();
        }
        if ($timedOut) {
            throw Foreground::timedOutBackup();
        }
        $status = $job->exitStatus();
        if ($status === 0) {
            return;
        }
        if ($this->daemon->closed()) {
            throw Errors::closed();
        }
        if ($job->execFailed()) {
            throw Foreground::startFailure($command[0], 'it could not be started');
        }
        $exit = $status === null ? 'signal ' . $job->terminationSignal() : 'exit status ' . $status;
        throw Foreground::backupFailure($job->errorOutput(), $exit);
    }

    /** Stops the single-file backup with this exact remote name on this machine. */
    public function stop(string $name): StopBackupResult
    {
        return $this->daemon->call(Wire::stopBackup($name));
    }

    /** Stops a whole rule by its ID, including its future matches. */
    public function stopRule(string $ruleId): StopBackupResult
    {
        return $this->daemon->call(Wire::stopRule($ruleId));
    }

    /**
     * Every backup and failover rule on this machine, reading a page at a time.
     *
     * @return Generator<int, BackupRule, mixed, void>
     */
    public function list(): Generator
    {
        $cursor = null;
        do {
            $read = $cursor;
            $page = $this->page($cursor, Wire::LIST_PAGE_LIMIT);
            foreach ($page->items as $item) {
                yield $item;
            }
            $cursor = $page->nextCursor;
            // A daemon that repeats a cursor cannot make the list loop.
        } while ($cursor !== null && $cursor !== $read);
    }

    /**
     * One page of rules; pass its nextCursor as cursor to continue.
     *
     * @return Page<BackupRule>
     */
    public function page(?string $cursor = null, int $limit = Wire::DEFAULT_PAGE_LIMIT): Page
    {
        $listing = $this->daemon->call(Wire::rulesPage($cursor, $limit));
        return new Page(
            array_map(static fn(Generated\BackupRule $rule): BackupRule => Decode::backupRule($rule), $listing->rules),
            Decode::text($listing->nextCursor),
        );
    }
}
