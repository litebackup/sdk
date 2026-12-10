<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use BackedEnum;
use DateTimeImmutable;
use Litebackup\AcquireDecision;
use Litebackup\DatabaseState;
use Litebackup\DatabaseStatus;
use Litebackup\DrainFailure;
use Litebackup\Durability;
use Litebackup\ErrorCode;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Generated;
use Litebackup\Tests\Support\ContractFixtures;
use PHPUnit\Framework\TestCase;

/** The fixtures' answers decode into the public results. */
final class ModelContractTest extends TestCase
{
    private static function decodedStatus(string $fixtureName): DatabaseStatus
    {
        return Decode::databaseStatus(Generated\DatabaseStatus::fromWire(ContractFixtures::read('requests', $fixtureName)['response']));
    }

    /** The databases-get answer carries the server time and the archive time. */
    public function testStatusTimes(): void
    {
        $status = self::decodedStatus('databases-get');
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:31:00Z'), $status->syncedServer->time);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:30:00Z'), $status->syncedBucket->archived);
    }

    /** A rule's latency is in seconds, and null when the rule uses the server's. */
    public function testRuleLatency(): void
    {
        $rule = Decode::backupRule(Generated\BackupRule::fromWire(ContractFixtures::read('requests', 'backup-start-latency')['response']));
        self::assertSame(0.25, $rule->latencySeconds);
        $rule = Decode::backupRule(Generated\BackupRule::fromWire(ContractFixtures::read('requests', 'backup-start-name')['response']));
        self::assertNull($rule->latencySeconds);
    }

    /** Each state's timestamp decodes: an offloaded database's, a retrying origin's, and a pending origin's. */
    public function testStateTimes(): void
    {
        $offloaded = self::decodedStatus('databases-offload');
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:32:00Z'), $offloaded->offloaded);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:31:00Z'), $offloaded->synced);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:31:30Z'), $offloaded->released);
        $retrying = self::decodedStatus('databases-sync');
        self::assertSame(DatabaseState::Retrying, $retrying->state);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:25:00Z'), $retrying->retrying);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:29:00Z'), $retrying->failed);
        self::assertSame('unavailable: the server did not answer', $retrying->error);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:20:00Z'), $retrying->syncing);
        self::assertSame('0123456789abcdeffedcba9876543210', $retrying->syncedServer->stateDigest);
        $pending = self::decodedStatus('databases-get-pending');
        self::assertSame(DatabaseState::Pending, $pending->state);
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:33:00Z'), $pending->pending);
        self::assertNull($pending->syncing);
    }

    /** A release that offloaded says when it removed the file, and one that kept it has no offloaded. */
    public function testReleaseOffloaded(): void
    {
        $offloaded = Decode::releaseResult(Generated\ReleaseResult::fromWire(ContractFixtures::read('requests', 'release-all')['response']));
        self::assertEquals(new DateTimeImmutable('2026-11-15T09:32:00Z'), $offloaded->offloaded);
        $stored = Decode::releaseResult(Generated\ReleaseResult::fromWire(ContractFixtures::read('requests', 'release-no-offload')['response']));
        self::assertNull($stored->offloaded);
    }

    /** An acquired database's answer carries offloadDurability, and one not acquired has none. */
    public function testStatusOffloadDurability(): void
    {
        $acquired = Decode::acquireResult(Generated\AcquireResult::fromWire(ContractFixtures::read('requests', 'acquire-all')['response']));
        self::assertSame(Durability::Bucket, $acquired->database->offloadDurability);
        self::assertNotSame(AcquireDecision::Unknown, $acquired->decision);
        self::assertNull(self::decodedStatus('databases-get')->offloadDurability);
    }

    /** The shutdown-all answer carries a database the drain did not drain, with its code and message. */
    public function testShutdownFailed(): void
    {
        $shutdown = Decode::shutdownResult(Generated\ShutdownResult::fromWire(ContractFixtures::read('requests', 'shutdown-all')['response']));
        self::assertSame(2, $shutdown->releasedCount);
        $failed = array_map(
            static fn(DrainFailure $failure): array => [$failure->name, $failure->code, $failure->message],
            $shutdown->failures,
        );
        self::assertSame([['orders.sqlite', ErrorCode::LockUnavailable, 'another machine writes the database (worker-3)']], $failed);
        $drained = Decode::shutdownResult(Generated\ShutdownResult::fromWire(ContractFixtures::read('requests', 'shutdown-default')['response']));
        self::assertSame([], $drained->failures);
    }

    /** Null stays distinct from zero in a lease, and an empty name, role, or path is none. */
    public function testNullableValues(): void
    {
        /** @var array<string, array<string, mixed>> $fixture */
        $fixture = ContractFixtures::read('responses', 'nullable-values');
        $absent = Decode::writer(Generated\Writer::fromWire($fixture['null']['writer']));
        $zero = Decode::writer(Generated\Writer::fromWire($fixture['zero']['writer']));
        self::assertNull($absent->leaseRemainingSeconds);
        self::assertNull($absent->lockAcquired);
        self::assertSame(0.0, $zero->leaseRemainingSeconds);
        self::assertEquals(new DateTimeImmutable('0001-01-01T00:00:00Z'), $zero->lockAcquired);
        $absentEvent = Decode::event(Generated\Event::fromWire($fixture['null']['event']));
        $zeroEvent = Decode::event(Generated\Event::fromWire($fixture['zero']['event']));
        self::assertSame([null, null, null], [$absentEvent->name, $absentEvent->role, $absentEvent->path]);
        self::assertSame([null, null, null], [$zeroEvent->name, $zeroEvent->role, $zeroEvent->path]);
    }

    /** Every generated nullable response family keeps null apart from present values on the wire. */
    public function testNullableResponseFamilies(): void
    {
        /**
         * @var array{
         *     models: array<string, string>,
         *     null: array<string, array<string, mixed>>,
         *     zero: array<string, array<string, mixed>>
         * } $fixture
         */
        $fixture = ContractFixtures::read('responses', 'nullable-values');
        foreach ($fixture['models'] as $name => $modelName) {
            $model = 'Litebackup\\Internal\\Generated\\' . $modelName;
            $absent = $model::fromWire($fixture['null'][$name]);
            $zero = $model::fromWire($fixture['zero'][$name]);
            foreach ($fixture['null'][$name] as $field => $absentValue) {
                if ($absentValue !== null) {
                    continue;
                }
                $property = ContractFixtures::camelCase($field);
                self::assertNull($absent->$property, "$name.$field");
                $actual = $zero->$property;
                $expected = $fixture['zero'][$name][$field];
                self::assertNotNull($actual, "$name.$field");
                if ($actual instanceof DateTimeImmutable) {
                    self::assertIsString($expected);
                    self::assertEquals(new DateTimeImmutable($expected), $actual, "$name.$field");
                } elseif (!is_array($expected)) {
                    self::assertSame($expected, $actual, "$name.$field");
                }
            }
        }
    }

    /**
     * typed-values.json: durations in seconds, times as DateTimeImmutable,
     * absent booleans as false, empty labels as null, and enum values this
     * SDK does not know as Unknown.
     */
    public function testTypedValues(): void
    {
        /** @var array{cases: list<array{model: string, body: array<string, mixed>, expect: array<string, mixed>}>} $fixture */
        $fixture = ContractFixtures::read('responses', 'typed-values');
        self::assertNotSame([], $fixture['cases']);
        foreach ($fixture['cases'] as $index => $case) {
            $wireModel = 'Litebackup\\Internal\\Generated\\' . $case['model'];
            $decode = [Decode::class, lcfirst($case['model'])];
            self::assertTrue(is_callable($decode), $case['model']);
            $result = $decode($wireModel::fromWire($case['body']));
            self::assertIsObject($result);
            foreach ($case['expect'] as $field => $expected) {
                $label = $index . ' ' . $case['model'] . '.' . $field;
                // A result duration is float seconds, and PHP names its unit.
                $property = ContractFixtures::camelCase($field) . (self::isDuration($field) ? 'Seconds' : '');
                $actual = $result->{$property};
                self::assertTypedValue($expected, $actual, $field, $label);
            }
        }
    }

    private static function assertTypedValue(mixed $expected, mixed $actual, string $field, string $label): void
    {
        if ($expected === null) {
            self::assertNull($actual, $label);
            return;
        }
        if (is_array($expected) && ($expected['unknown'] ?? false) === true) {
            self::assertInstanceOf(BackedEnum::class, $actual, $label);
            self::assertSame('unknown', $actual->value, $label);
            return;
        }
        if ($actual instanceof BackedEnum) {
            self::assertSame($expected, $actual->value, $label);
            return;
        }
        if ($actual instanceof DateTimeImmutable) {
            self::assertIsString($expected, $label);
            self::assertEquals(new DateTimeImmutable($expected), $actual, $label);
            return;
        }
        if (self::isDuration($field)) {
            self::assertSame(ContractFixtures::duration($expected), $actual, $label);
            return;
        }
        self::assertSame($expected, $actual, $label);
    }

    private static function isDuration(string $field): bool
    {
        return $field === 'lease_remaining' || $field === 'latency';
    }
}
