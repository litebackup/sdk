<?php

declare(strict_types=1);

namespace Litebackup\Tests\Unit;

use Closure;
use Litebackup\Client;
use Litebackup\ErrorCode;
use Litebackup\Failover;
use Litebackup\Internal\Timing;
use Litebackup\LitebackupException;
use Litebackup\Role;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\Attributes\RequiresPhpExtension;
use RuntimeException;
use Throwable;

/**
 * A failover reports roles only inside follow(), and only as long as the
 * daemon confirmed them within the confirmation limit.
 */
final class FailoverTest extends DaemonTestCase
{
    private const NAME = 'main.sqlite';

    private float $previousLimit = 15.0;
    private float $previousWait = 10.0;
    /** @var (Closure(): float)|null */
    private ?Closure $previousClock = null;
    /** Now on the confirmation clock useTestConfirmationClock() installs. */
    private float $confirmationClockSeconds = 0.0;

    protected function setUp(): void
    {
        parent::setUp();
        $this->previousLimit = Timing::$confirmationLimitSeconds;
        $this->previousWait = Timing::$failoverEventWaitSeconds;
        $this->previousClock = Timing::$confirmationClock;
        Timing::$confirmationLimitSeconds = 1.0;
        Timing::$failoverEventWaitSeconds = 0.5;
    }

    protected function tearDown(): void
    {
        Timing::$confirmationLimitSeconds = $this->previousLimit;
        Timing::$failoverEventWaitSeconds = $this->previousWait;
        Timing::$confirmationClock = $this->previousClock;
        parent::tearDown();
    }

    /**
     * The answers a start needs: the log's end, read before and during
     * role reads, and the start itself.
     *
     * @return list<array<string, mixed>>
     */
    private static function startAnswers(string $role, int $logEnd = 5): array
    {
        return [
            FakeDaemon::json(['path' => '/v1/events/list', 'query' => ['after_event_id' => '-1']], ['events' => [], 'next_event_id' => $logEnd], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/failovers/start'], ['name' => self::NAME, 'path' => '/var/lib/app/main.sqlite', 'role' => $role]),
        ];
    }

    /** @return array<string, mixed> */
    private static function event(int $id, string $type, string $message = '', ?string $role = null): array
    {
        $event = ['id' => $id, 'time' => '2026-11-15T09:30:00Z', 'name' => self::NAME, 'type' => $type, 'message' => $message];
        return $role === null ? $event : $event + ['role' => $role];
    }

    /**
     * A long-poll answer: events and the next cursor.
     *
     * @param list<array<string, mixed>> $events
     * @param array<string, mixed> $extra
     * @return array<string, mixed>
     */
    private static function longPoll(array $events, int $next, array $extra = []): array
    {
        return FakeDaemon::json(['path' => '/v1/events/list'], ['events' => $events, 'next_event_id' => $next], 200, $extra);
    }

    /**
     * A long-poll that keeps answering with no events, as an idle daemon does after its wait.
     *
     * @return array<string, mixed>
     */
    private static function quietLongPolls(int $next): array
    {
        return self::longPoll([], $next, ['uses' => 0, 'delay_seconds' => 0.1]);
    }

    /**
     * @param array<string, mixed> $extra
     * @return array<string, mixed>
     */
    private static function roleAnswer(string $role, array $extra = []): array
    {
        return FakeDaemon::json(['path' => '/v1/databases/get'], array_merge(['name' => self::NAME, 'path' => '/x', 'role' => $role, 'state' => 'synced', 'failover' => true], $extra), 200, ['uses' => 0]);
    }

    /**
     * Puts the failovers started next on a confirmation clock that moves only
     * when the test moves it, so a role's age does not depend on how fast the
     * host runs. Follow time and the daemon's waits stay real.
     */
    private function useTestConfirmationClock(): void
    {
        Timing::$confirmationClock = fn(): float => $this->confirmationClockSeconds;
    }

    /**
     * Starts the failover, saving each role and refusal its callbacks hear.
     *
     * @param list<string> $heard
     */
    private function startFailover(Client $client, array &$heard): Failover
    {
        return $client->failovers->start(
            '/var/lib/app/main.sqlite',
            onRoleChange: static function (Role $role) use (&$heard): void {
                $heard[] = $role->value;
            },
            onDenied: static function (string $message) use (&$heard): void {
                $heard[] = 'refused: ' . $message;
            },
            onError: static function (Throwable $error) use (&$heard): void {
                $heard[] = 'error: ' . ($error instanceof LitebackupException ? $error->reportedCode : $error->getMessage());
            },
        );
    }

    public function testFollowReportsTheStartRoleThenEachChange(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('replica'),
            self::longPoll([self::event(6, 'role_changed', 'origin', 'origin')], 6),
            self::quietLongPolls(6),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        self::assertSame([], $heard);
        self::assertSame(Role::Replica, $failover->role());
        $failover->follow(1.2);
        self::assertSame(['replica', 'origin'], $heard);
        self::assertTrue($failover->isOrigin());
        $paths = array_column($daemon->requests(), 'path');
        self::assertSame(['/v1/events/list', '/v1/failovers/start', '/v1/events/list'], array_slice($paths, 0, 3));
        self::assertSame(['after_event_id' => '5', 'wait_millis' => '500', 'limit' => '1000'], $daemon->requests()[2]['query']);
    }

    /** @return array<string, array{string}> */
    public static function startFixtures(): array
    {
        return ContractFixtures::provide('failover');
    }

    /**
     * The fixtures in testdata/contract/failover: the start reports the status
     * role of the database it answered, unknown while it drains, and the first
     * role callback hears that role. The events a fixture serves next change
     * the role only through their role field, a callback that throws goes to
     * onError without ending follow() or changing the role, what onError
     * throws is dropped, and stop() still succeeds.
     */
    #[DataProvider('startFixtures')]
    public function testFailoverFixture(string $name): void
    {
        $fixture = ContractFixtures::read('failover', $name);
        $start = $fixture['start'];
        self::assertIsArray($start);
        /** @var list<array<string, mixed>> $events */
        $events = $fixture['events'] ?? [];
        /** @var list<string> $raising */
        $raising = $fixture['callback_raises'] ?? [];
        $answers = [
            FakeDaemon::json(['path' => '/v1/events/list', 'query' => ['after_event_id' => '-1']], ['events' => [], 'next_event_id' => 5], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/failovers/start'], $start),
            FakeDaemon::json(['path' => '/v1/databases/get'], $fixture['role_read'], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/backup-rules/stop'], ['stopped' => 1]),
        ];
        $next = 5;
        if ($events !== []) {
            $next = max(5, ...array_map(static fn(mixed $id): int => is_int($id) ? $id : 0, array_column($events, 'id')));
            $answers[] = self::longPoll($events, $next);
        }
        $answers[] = self::quietLongPolls($next);
        $daemon = $this->startDaemon($answers);

        $roles = [];
        $errors = 0;
        $failover = $this->clientTo($daemon)->failovers->start(
            '/var/lib/app/main.sqlite',
            onRoleChange: static function (Role $role) use (&$roles, $raising): void {
                $roles[] = $role->value;
                if (in_array('on_role_change', $raising, true)) {
                    throw new RuntimeException('the role callback failed');
                }
            },
            onDenied: static function (string $message) use ($raising): void {
                if (in_array('on_denied', $raising, true)) {
                    throw new RuntimeException('the denied callback failed');
                }
            },
            onError: static function (Throwable $error) use (&$errors, $raising): void {
                $errors++;
                if (in_array('on_error', $raising, true)) {
                    throw new RuntimeException('the error callback failed');
                }
            },
        );
        self::assertSame($fixture['role'], $failover->role()->value);
        $failover->follow(1.2);
        /** @var list<string> $roleChanges */
        $roleChanges = $fixture['role_changes'] ?? [];
        self::assertSame([$fixture['role'], ...$roleChanges], $roles);
        self::assertSame($fixture['final_role'] ?? $fixture['role'], $failover->role()->value);
        self::assertSame($fixture['errors_reported'] ?? 0, $errors);
        self::assertFalse($failover->stopped());
        $failover->stop();
        self::assertTrue($failover->stopped());
    }

    /** A follow() of one second, as an app calls between its own work, still long-polls. */
    public function testShortFollowStillLongPolls(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('replica'),
            self::longPoll([self::event(6, 'role_changed', 'origin', 'origin')], 6),
            self::quietLongPolls(6),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $failover->follow(1.0);
        self::assertSame(['replica', 'origin'], $heard);
    }

    public function testRoleIsUnknownOnceUnconfirmedOutsideFollow(): void
    {
        $this->useTestConfirmationClock();
        $daemon = $this->startDaemon(self::startAnswers('origin'));
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        // Just short of the one-second limit setUp sets, the role holds; at the limit it is unknown.
        $this->confirmationClockSeconds += 0.75;
        self::assertTrue($failover->isOrigin());
        $this->confirmationClockSeconds += 0.25;
        self::assertSame(Role::Unknown, $failover->role());
        self::assertFalse($failover->isOrigin());
        self::assertSame([], $heard);
    }

    public function testFollowAfterAGapReadsTheRoleBeforeTrustingOrigin(): void
    {
        $this->useTestConfirmationClock();
        $daemon = $this->startDaemon([
            ...self::startAnswers('origin'),
            self::roleAnswer('origin'),
            self::quietLongPolls(5),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $this->confirmationClockSeconds += 1.0;
        $failover->follow(1.2);
        // The start role expired, so the first callback hears unknown, never a stale origin.
        self::assertSame(['unknown', 'origin'], $heard);
        $requests = array_map(
            static fn(array $request): string => $request['path'] . '?' . http_build_query($request['query']),
            $daemon->requests(),
        );
        self::assertSame(
            ['/v1/events/list?after_event_id=-1', '/v1/databases/get?name=main.sqlite', '/v1/events/list?after_event_id=-1'],
            array_slice($requests, 2, 3),
        );
    }

    public function testDeniedEventMakesTheRoleUnknown(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('origin'),
            self::longPoll([self::event(6, 'denied', 'the file holds writes the server lacks')], 6),
            self::roleAnswer('origin', ['state' => 'conflicted']),
            self::quietLongPolls(6),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $failover->follow(1.2);
        self::assertSame(['origin', 'unknown', 'refused: the file holds writes the server lacks'], $heard);
        self::assertSame(Role::Unknown, $failover->role());
    }

    public function testStopFromACallbackEndsFollow(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('replica'),
            self::longPoll([self::event(6, 'role_changed', 'origin', 'origin')], 6),
            FakeDaemon::json(['path' => '/v1/backup-rules/stop'], ['stopped' => 1]),
            self::quietLongPolls(6),
        ]);
        $failover = null;
        $heard = [];
        $failover = $this->clientTo($daemon)->failovers->start(
            '/var/lib/app/main.sqlite',
            onRoleChange: static function (Role $role) use (&$heard, &$failover): void {
                $heard[] = $role->value;
                if ($role === Role::Origin) {
                    $failover?->stop();
                }
            },
        );
        $started = hrtime(true);
        $failover->follow(5.0);
        self::assertLessThan(2.0, (hrtime(true) - $started) / 1e9);
        self::assertSame(['replica', 'origin'], $heard);
        self::assertTrue($failover->stopped());
        self::assertSame(Role::Unknown, $failover->role());
        self::assertContains('/v1/backup-rules/stop', array_column($daemon->requests(), 'path'));
    }

    public function testDaemonThatStopsAnsweringMakesTheRoleUnknownImmediately(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('origin'),
            self::longPoll([], 5, ['stop' => true, 'serve_after_seconds' => 0.4]),
            self::roleAnswer('origin'),
            self::quietLongPolls(5),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $failover->follow(2.0);
        self::assertSame(['origin', 'unknown', 'error: ' . ErrorCode::ConnectionFailed->value], array_slice($heard, 0, 3));
        self::assertSame('origin', $heard[count($heard) - 1]);
        self::assertTrue($failover->isOrigin());
    }

    public function testExpiredCursorResumesFromTheLogEnd(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('replica', 5),
            FakeDaemon::json(['path' => '/v1/events/list', 'query' => ['after_event_id' => '5', 'wait_millis' => '500', 'limit' => '1000']], ['code' => 'cursor_expired', 'message' => 'the cursor expired'], 410),
            self::roleAnswer('origin'),
            self::quietLongPolls(5),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $failover->follow(1.2);
        self::assertSame(['replica', 'error: cursor_expired', 'origin'], $heard);
    }

    public function testSdkUnsupportedEndsFollowing(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('origin'),
            FakeDaemon::json(['path' => '/v1/events/list'], ['code' => 'sdk_unsupported', 'message' => 'upgrade'], 426),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $started = hrtime(true);
        $failover->follow(5.0);
        self::assertLessThan(2.0, (hrtime(true) - $started) / 1e9);
        self::assertSame(['origin', 'unknown', 'error: sdk_unsupported'], $heard);
        // Following ended for good: a later follow() sends nothing.
        self::assertTrue($failover->stopped());
        $sent = count($daemon->requests());
        $failover->follow(1.0);
        self::assertCount($sent, $daemon->requests());
        self::assertSame(['origin', 'unknown', 'error: sdk_unsupported'], $heard);
    }

    /** A 1.x daemon put at the socket after the start ends following, as sdk_unsupported does. */
    public function testDaemonUnsupportedEndsFollowing(): void
    {
        $daemon = $this->startDaemon([
            ...self::startAnswers('origin'),
            FakeDaemon::json(
                ['path' => '/v1/events/list'],
                ['events' => [], 'next_event_id' => 9],
                200,
                ['client_version' => '1.22.0'],
            ),
        ]);
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $started = hrtime(true);
        $failover->follow(5.0);
        self::assertLessThan(2.0, (hrtime(true) - $started) / 1e9);
        self::assertSame(['origin', 'unknown', 'error: daemon_unsupported'], $heard);
        self::assertTrue($failover->stopped());
        $sent = count($daemon->requests());
        $failover->follow(1.0);
        self::assertCount($sent, $daemon->requests());
    }

    public function testClosingTheClientMakesTheRoleUnknownWithoutACallback(): void
    {
        $daemon = $this->startDaemon(self::startAnswers('origin'));
        $client = $this->clientTo($daemon);
        $heard = [];
        $failover = $this->startFailover($client, $heard);
        $client->close();
        self::assertSame(Role::Unknown, $failover->role());
        $failover->follow(0.5);
        self::assertSame([], $heard);
    }

    #[RequiresPhpExtension('pcntl')]
    public function testRoleIsUnknownInAForkedChild(): void
    {
        $daemon = $this->startDaemon(self::startAnswers('origin'));
        $heard = [];
        $failover = $this->startFailover($this->clientTo($daemon), $heard);
        $reportPath = $this->workingDirectory . '/child.txt';
        $pid = pcntl_fork();
        if ($pid === 0) {
            file_put_contents($reportPath, $failover->role()->value);
            posix_kill(posix_getpid(), SIGKILL);
        }
        pcntl_waitpid($pid, $status);
        self::assertSame(Role::Unknown->value, file_get_contents($reportPath));
        self::assertSame(Role::Origin, $failover->role());
    }
}
