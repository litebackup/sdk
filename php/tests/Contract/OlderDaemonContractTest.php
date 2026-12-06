<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;

/** A 1.21 daemon leaves out the fields 1.22 added; both read as null. */
final class OlderDaemonContractTest extends DaemonTestCase
{
    public function testOlderDaemonFillsAbsentFields(): void
    {
        /** @var array{status: array<string, mixed>, database_status: array<string, mixed>, expected: array{paused: null, full_scans: null}} $fixture */
        $fixture = ContractFixtures::read('responses', 'older-daemon');
        $daemon = $this->startDaemon([
            FakeDaemon::json(['path' => '/v1/status/show'], $fixture['status']),
            FakeDaemon::json(['path' => '/v1/databases/status'], $fixture['database_status']),
        ], ['client_version' => '1.21.3']);
        $client = $this->clientTo($daemon);
        $status = $client->session->status();
        self::assertSame($fixture['expected']['paused'], $status->paused);
        self::assertSame($fixture['expected']['full_scans'], $status->databases[0]->fullScans);
        self::assertSame($fixture['expected']['full_scans'], $client->databases->get('app.sqlite')->fullScans);
    }
}
