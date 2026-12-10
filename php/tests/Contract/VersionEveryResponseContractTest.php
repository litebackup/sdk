<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\LitebackupException;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use PHPUnit\Framework\Attributes\DataProvider;

/** A call whose answer carries an older daemon version, or none, fails as daemon_unsupported before it is decoded. */
final class VersionEveryResponseContractTest extends DaemonTestCase
{
    /** @return array<string, array{string, int}> */
    public static function fixtures(): array
    {
        $fixtureCases = [];
        foreach (ContractFixtures::names('version-every-response') as $name) {
            $fixture = ContractFixtures::read('version-every-response', $name);
            /** @var list<array{name: string}> $cases */
            $cases = $fixture['cases'];
            foreach ($cases as $index => $laterCase) {
                $fixtureCases[$name . '/' . $laterCase['name']] = [$name, $index];
            }
        }
        return $fixtureCases;
    }

    #[DataProvider('fixtures')]
    public function testVersionEveryResponse(string $name, int $index): void
    {
        $fixture = ContractFixtures::read('version-every-response', $name);
        /** @var list<array{client_version: ?string, response: array{status: int, body: mixed}, expect: array{code: string, status: int, message_contains?: list<string>, message_excludes?: list<string>}}> $cases */
        $cases = $fixture['cases'];
        $laterCase = $cases[$index];
        /** @var array{method: string, path: string, query: array<string, string>} $request */
        $request = $fixture['request'];
        $daemon = $this->startDaemon(
            [FakeDaemon::json(
                ['method' => $request['method'], 'path' => $request['path']],
                $laterCase['response']['body'],
                $laterCase['response']['status'],
                ['client_version' => $laterCase['client_version']],
            )],
            ['client_version' => $fixture['connect_version']],
        );
        $client = $this->clientTo($daemon);
        $client->connect();
        /** @var array<string, mixed> $args */
        $args = $fixture['args'];
        try {
            ContractFixtures::invoke($client, ContractFixtures::text($fixture, 'operation'), $args);
            self::fail('the call did not fail');
        } catch (LitebackupException $error) {
            self::assertSame($laterCase['expect']['code'], $error->errorCode->value);
            self::assertSame($laterCase['expect']['status'], $error->status);
            foreach ($laterCase['expect']['message_contains'] ?? [] as $phrase) {
                self::assertStringContainsString($phrase, $error->getMessage());
            }
            foreach ($laterCase['expect']['message_excludes'] ?? [] as $phrase) {
                self::assertStringNotContainsString($phrase, $error->getMessage());
            }
        }
        $sent = $daemon->requests();
        self::assertCount(1, $sent);
        self::assertSame($request['path'], $sent[0]['path']);
        self::assertSame($request['query'], $sent[0]['query']);
    }
}
