<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Client;
use Litebackup\LitebackupException;
use Litebackup\ReadinessReason;
use Litebackup\Role;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use Litebackup\WriterReadiness;
use PHPUnit\Framework\Attributes\DataProvider;

/**
 * writerReady() answers each readiness fixture: the reason, the lease left
 * after the round trip, the error attached to unavailable, the errors that
 * raise, and a failover handle's answers from its own role.
 */
final class ReadinessContractTest extends DaemonTestCase
{
    private const FAILOVER_PATH = '/var/lib/app/main.sqlite';

    /** How many requests the daemon had once a closed fixture closed the client, or null before it does. */
    private ?int $sentBeforeClose = null;

    /** @return array<string, array{string}> */
    public static function fixtures(): array
    {
        return ContractFixtures::provide('readiness');
    }

    #[DataProvider('fixtures')]
    public function testWriterReady(string $name): void
    {
        $fixture = ContractFixtures::read('readiness', $name, $this->workingDirectory);
        $operation = ContractFixtures::text($fixture, 'operation');
        /** @var array<string, mixed> $args */
        $args = $fixture['args'];
        /** @var array{method: string, path: string, query: array<string, string>}|null $expectedRequest */
        $expectedRequest = $fixture['request'];
        /** @var array<string, mixed> $expect */
        $expect = $fixture['expect'];

        $answers = [];
        $role = null;
        if ($operation === 'failover.writer_ready') {
            $role = ContractFixtures::text($fixture, 'role');
            $answers[] = FakeDaemon::json(['path' => '/v1/events/list'], ['events' => [], 'next_event_id' => 0], 200, ['uses' => 0]);
            $answers[] = FakeDaemon::json(['path' => '/v1/failovers/start'], [
                'name' => 'main.sqlite',
                'path' => self::FAILOVER_PATH,
                'role' => $role,
                'database' => ['name' => 'main.sqlite', 'path' => self::FAILOVER_PATH, 'role' => $role, 'state' => 'synced', 'failover' => true],
            ]);
        }
        if ($expectedRequest !== null) {
            /** @var array{status: int, body: mixed, delay?: string} $response */
            $response = $fixture['response'];
            $extra = isset($response['delay']) ? ['delay_seconds' => ContractFixtures::duration($response['delay'])] : [];
            $answers[] = FakeDaemon::json(['path' => $expectedRequest['path']], $response['body'], $response['status'], $extra);
        }
        $setup = $fixture['client'] ?? null;
        $launched = $this->workingDirectory . '/launched';
        if ($setup === 'no_daemon') {
            // A client that could launch litebackup asks with no daemon running, and must launch nothing.
            $daemon = null;
            $binary = $this->workingDirectory . '/litebackup';
            file_put_contents($binary, "#!/bin/sh\ntouch '{$launched}'\nexit 1\n");
            chmod($binary, 0o755);
            // A session of its own keeps a daemon installed on this machine out of reach.
            $client = new Client(session: 'readiness-' . getmypid() . '-' . hrtime(true), binaryPath: $binary, environment: [
                'PATH' => (string) getenv('PATH'),
                'HOME' => $this->workingDirectory,
                'XDG_RUNTIME_DIR' => $this->workingDirectory . '/run',
            ]);
        } else {
            $daemon = $this->startDaemon($answers);
            $client = $this->clientTo($daemon);
        }

        try {
            $readiness = $this->ask($client, $daemon, $operation, $args, $role, $setup === 'closed');
        } catch (LitebackupException $error) {
            $raises = $expect['raises'] ?? null;
            self::assertIsArray($raises, $error->describe());
            self::assertSame($raises['code'] ?? null, $error->errorCode->value);
            $this->assertRequests($daemon, $expectedRequest);
            if ($setup === 'closed') {
                self::assertNotNull($this->sentBeforeClose, 'the call failed before it closed the client');
                usleep(100_000); // lets a request the socket took reach the count
                self::assertSame($this->sentBeforeClose, $daemon->requestCount(), 'a closed client sent a request');
            }
            return;
        }
        self::assertArrayNotHasKey('raises', $expect, $operation . ' did not raise');
        $this->assertRequests($daemon, $expectedRequest);
        self::assertFileDoesNotExist($launched, 'writerReady started the daemon');

        self::assertSame($expect['ready'], $readiness->ready);
        self::assertSame('main.sqlite', $readiness->name);
        $reason = $expect['reason'] ?? null;
        if (($expect['reason_unknown'] ?? false) === true) {
            self::assertSame(ReadinessReason::Unknown, $readiness->reason);
        } else {
            self::assertSame($reason === null ? null : ReadinessReason::from(is_string($reason) ? $reason : ''), $readiness->reason);
        }
        if (array_key_exists('lease_remaining', $expect)) {
            self::assertNull($expect['lease_remaining']);
            self::assertNull($readiness->leaseRemainingSeconds);
        }
        if (isset($expect['lease_remaining_maximum'])) {
            self::assertNotNull($readiness->leaseRemainingSeconds);
            self::assertLessThanOrEqual(ContractFixtures::duration($expect['lease_remaining_maximum']), $readiness->leaseRemainingSeconds);
        }
        if (isset($expect['lease_remaining_minimum'])) {
            self::assertNotNull($readiness->leaseRemainingSeconds);
            self::assertGreaterThanOrEqual(ContractFixtures::duration($expect['lease_remaining_minimum']), $readiness->leaseRemainingSeconds);
        }
        self::assertSame($expect['error'], $readiness->error !== null);
        if (isset($expect['error_code'])) {
            self::assertSame($expect['error_code'], $readiness->error?->errorCode->value);
        }
    }

    /** @param array<string, mixed> $args */
    private function ask(Client $client, ?FakeDaemon $daemon, string $operation, array $args, ?string $role, bool $closed): WriterReadiness
    {
        if ($role === null) {
            if ($closed) {
                $this->closeExpectingSilence($client, $daemon);
            }
            $readiness = ContractFixtures::invoke($client, $operation, $args);
            self::assertInstanceOf(WriterReadiness::class, $readiness);
            return $readiness;
        }
        $failover = $client->failovers->start(self::FAILOVER_PATH);
        self::assertSame(Role::tryFrom($role) ?? Role::Unknown, $failover->role());
        if ($closed) {
            $this->closeExpectingSilence($client, $daemon);
        }
        $named = [];
        foreach ($args as $key => $value) {
            $named[ContractFixtures::camelCase($key)] = ContractFixtures::argument($key, $value);
        }
        return $failover->writerReady(...$named); // @phpstan-ignore argument.type
    }

    /** Closes the client, then remembers how many requests the daemon had, since a closed client sends none. */
    private function closeExpectingSilence(Client $client, ?FakeDaemon $daemon): void
    {
        $client->close();
        $this->sentBeforeClose = $daemon === null ? 0 : $daemon->requestCount();
    }

    /** @param array{method: string, path: string, query: array<string, string>}|null $expected */
    private function assertRequests(?FakeDaemon $daemon, ?array $expected): void
    {
        if ($daemon === null) {
            self::assertNull($expected);
            return;
        }
        $sent = array_values(array_filter(
            $daemon->requests(),
            static fn(array $request): bool => $request['path'] === '/v1/databases/check-writer-readiness',
        ));
        if ($expected === null) {
            self::assertSame([], $sent);
            return;
        }
        self::assertCount(1, $sent);
        self::assertSame($expected['method'], $sent[0]['method']);
        $expectedQuery = $expected['query'];
        ksort($expectedQuery);
        $sentQuery = $sent[0]['query'];
        ksort($sentQuery);
        self::assertSame($expectedQuery, $sentQuery);
    }
}
