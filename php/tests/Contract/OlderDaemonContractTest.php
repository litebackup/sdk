<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;

/** Answers without the nullable fields paused and full_scans read both as null. */
final class OlderDaemonContractTest extends DaemonTestCase
{
    public function testOlderDaemonFillsAbsentFields(): void
    {
        /** @var array{status: array<string, mixed>, database_status: array<string, mixed>, expected: array{paused: null, full_scans: null}} $fixture */
        $fixture = ContractFixtures::read('responses', 'older-daemon');
        $daemon = $this->startDaemon([
            FakeDaemon::json(['path' => '/v1/status/get'], $fixture['status']),
            FakeDaemon::json(['path' => '/v1/databases/get'], $fixture['database_status']),
        ], ['client_version' => '2.0.0']);
        $client = $this->clientTo($daemon);
        $status = $client->session->status();
        self::assertSame($fixture['expected']['paused'], $status->paused);
        self::assertSame($fixture['expected']['full_scans'], $status->databases[0]->fullScans);
        self::assertSame($fixture['expected']['full_scans'], $client->databases->get('app.sqlite')->fullScans);
    }
}
