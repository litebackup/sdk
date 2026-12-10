<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Internal\SessionLifecycle;
use Litebackup\LitebackupException;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use PHPUnit\Framework\Attributes\DataProvider;

/**
 * The startup and shutdown of the Laravel and Symfony integrations, through
 * the SessionLifecycle both share: the requests each phase sends, and the
 * error it throws. The shutdown phase runs after a startup that threw, as a
 * framework still shuts down then.
 */
final class IntegrationsContractTest extends DaemonTestCase
{
    /** @return array<string, array{string}> */
    public static function fixtures(): array
    {
        return ContractFixtures::provide('integrations');
    }

    #[DataProvider('fixtures')]
    public function testIntegration(string $name): void
    {
        $fixture = ContractFixtures::read('integrations', $name, $this->workingDirectory);
        $skipReason = ContractFixtures::skipReason($fixture);
        if ($skipReason !== null) {
            self::markTestSkipped($skipReason);
        }
        /** @var array{acquire?: list<array{name: string, path: mixed}>, drain_on_shutdown?: bool} $options */
        $options = $fixture['options'];
        /** @var array{start: list<array<string, mixed>>, shutdown: list<array<string, mixed>>} $phases */
        $phases = ['start' => $fixture['start'], 'shutdown' => $fixture['shutdown']];
        $answers = [];
        foreach ([...$phases['start'], ...$phases['shutdown']] as $exchange) {
            /** @var array{request: array{method: string, path: string}, response: array{status: int, body: mixed}} $exchange */
            $answers[] = FakeDaemon::json(
                ['method' => $exchange['request']['method'], 'path' => $exchange['request']['path']],
                $exchange['response']['body'],
                $exchange['response']['status'],
            );
        }
        $daemon = $this->startDaemon($answers, ['ordered' => true]);
        $acquire = [];
        foreach ($options['acquire'] ?? [] as $database) {
            $acquire[$database['name']] = ContractFixtures::pathArgument($database['path']);
        }
        $lifecycle = new SessionLifecycle(
            ['socketPath' => $daemon->socketPath],
            SessionLifecycle::acquireSetting($acquire),
            SessionLifecycle::drainSetting($options['drain_on_shutdown'] ?? null),
        );

        $raised = [];
        $sentBefore = 0;
        foreach ($phases as $phase => $exchanges) {
            try {
                $phase === 'start' ? $lifecycle->start() : $lifecycle->shutdown();
            } catch (LitebackupException $error) {
                $raised[] = ['phase' => $phase, 'code' => $error->errorCode->value, 'message' => $error->getMessage()];
            }
            $sent = array_slice($daemon->requests(), $sentBefore);
            $sentBefore += count($sent);
            self::assertCount(count($exchanges), $sent, $phase . ' sent ' . json_encode(array_column($sent, 'path')));
            foreach ($exchanges as $index => $exchange) {
                /** @var array{method: string, path: string, query: array<string, string>, body?: mixed} $expected */
                $expected = $exchange['request'];
                self::assertSame($expected['method'], $sent[$index]['method']);
                self::assertSame($expected['path'], $sent[$index]['path']);
                $expectedQuery = $expected['query'];
                $sentQuery = $sent[$index]['query'];
                ksort($expectedQuery);
                ksort($sentQuery);
                self::assertSame($expectedQuery, $sentQuery);
                $expectedBody = $expected['body'] ?? null;
                $sentBody = $sent[$index]['body'] === '' ? null : json_decode($sent[$index]['body'], true);
                if (is_array($expectedBody) && is_array($sentBody)) {
                    ksort($expectedBody);
                    ksort($sentBody);
                }
                self::assertSame($expectedBody, $sentBody, $phase . ' request ' . $index);
            }
        }

        /** @var array{phase: string, code: string}|null $expectedRaised */
        $expectedRaised = $fixture['raised'];
        self::assertSame(
            $expectedRaised === null ? [] : [[$expectedRaised['phase'], $expectedRaised['code']]],
            array_map(static fn(array $error): array => [$error['phase'], $error['code']], $raised),
            json_encode($raised) ?: '',
        );
        foreach ($raised as $error) {
            if ($error['phase'] === 'shutdown') {
                self::assertStringStartsWith('drain incomplete: ', $error['message']);
            }
        }
    }

    public function testBackupRuleDatabaseIsDenied(): void
    {
        $daemon = $this->startDaemon([FakeDaemon::json(['path' => '/v1/databases/acquire'], [
            'database' => [
                'name' => 'app.sqlite', 'path' => $this->workingDirectory . '/app.sqlite', 'role' => 'origin',
                'state' => 'syncing', 'acquired' => false, 'failover' => false, 'local_changed' => false,
                'synced_server' => ['version' => 1, 'state_digest' => '0000000000000000'], 'synced_bucket' => ['version' => 0],
                'journal_mode' => 'wal', 'page_count' => 1, 'sync_count' => 1, 'hint_misses' => 0,
            ],
            'decision' => 'matched',
        ])], ['ordered' => true]);
        $lifecycle = new SessionLifecycle(['socketPath' => $daemon->socketPath], ['app.sqlite' => 'app.sqlite', 'jobs.sqlite' => 'jobs.sqlite'], false);
        try {
            $lifecycle->start();
            self::fail('a backup rule database was acquired');
        } catch (LitebackupException $error) {
            self::assertSame('invalid_argument', $error->errorCode->value);
            self::assertStringStartsWith("app.sqlite is a backup rule's database", $error->getMessage());
        }
        self::assertCount(1, $daemon->requests());
    }

    public function testDrainFailuresAreListedAsTheCliListsThem(): void
    {
        $daemon = $this->startDaemon([FakeDaemon::json(['path' => '/v1/sessions/shutdown'], [
            'released_count' => 0,
            'failures' => [
                ['name' => 'app.sqlite', 'code' => 'unavailable', 'message' => 'the server did not answer'],
                ['name' => 'jobs.sqlite', 'code' => 'still_open', 'message' => 'a process has it open'],
                ['name' => 'logs.sqlite', 'code' => 'bucket_unreachable', 'message' => 'the bucket did not answer'],
            ],
        ])]);
        $lifecycle = new SessionLifecycle(['socketPath' => $daemon->socketPath], [], true);
        try {
            $lifecycle->shutdown();
            self::fail('the drain did not fail');
        } catch (LitebackupException $error) {
            self::assertSame('unavailable', $error->errorCode->value);
            self::assertSame(
                'drain incomplete: app.sqlite: unavailable: the server did not answer; jobs.sqlite: still_open: a process has it open; '
                . 'logs.sqlite: bucket_unreachable: the bucket did not answer',
                $error->getMessage(),
            );
        }
    }
}
