<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\LitebackupException;
use Litebackup\Page;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use PHPUnit\Framework\Attributes\DataProvider;

/** Each operation sends the one request its fixture names, or fails locally without sending. */
final class RequestsContractTest extends DaemonTestCase
{
    /** @return array<string, array{string}> */
    public static function fixtures(): array
    {
        return ContractFixtures::provide('requests');
    }

    #[DataProvider('fixtures')]
    public function testRequest(string $name): void
    {
        $fixture = ContractFixtures::read('requests', $name, $this->workingDirectory);
        $daemon = $this->startDaemon([FakeDaemon::json([], $fixture['response'] ?? (object) [], 200, ['uses' => 0])]);
        $client = $this->clientTo($daemon);
        // A fixture refused before anything is sent runs on a client that has
        // not connected, so a connect probe sent first would be counted too.
        if (isset($fixture['request'])) {
            $client->connect();
        }
        /** @var array<string, mixed> $args */
        $args = $fixture['args'];
        $operation = ContractFixtures::text($fixture, 'operation');
        if (isset($fixture['error'])) {
            /** @var array{code: string} $expected */
            $expected = $fixture['error'];
            try {
                ContractFixtures::invoke($client, $operation, $args);
                self::fail($operation . ' did not fail');
            } catch (LitebackupException $error) {
                self::assertSame($expected['code'], $error->errorCode->value, $error->getMessage());
            }
            // An error with a request is the answer's: the request went out as given.
            if (!isset($fixture['request'])) {
                self::assertSame(0, $daemon->requestCount());
                return;
            }
        } else {
            $result = ContractFixtures::invoke($client, $operation, $args);
            if (isset($fixture['result'])) {
                /** @var array{next_cursor: string|null} $expectedResult */
                $expectedResult = $fixture['result'];
                self::assertInstanceOf(Page::class, $result);
                self::assertSame($expectedResult['next_cursor'], $result->nextCursor);
            }
        }
        $requests = $daemon->requests();
        self::assertCount(1, $requests);
        /** @var array{method: string, path: string, query: array<string, string>, body?: mixed} $expected */
        $expected = $fixture['request'];
        $sent = $requests[0];
        self::assertSame($expected['method'], $sent['method']);
        self::assertSame($expected['path'], $sent['path']);
        $expectedQuery = $expected['query'];
        ksort($expectedQuery);
        $sentQuery = $sent['query'];
        ksort($sentQuery);
        self::assertSame($expectedQuery, $sentQuery);
        $sentBody = $sent['body'] === '' ? null : json_decode($sent['body'], true);
        $expectedBody = $expected['body'] ?? null;
        if (is_array($expectedBody) && is_array($sentBody)) {
            ksort($expectedBody);
            ksort($sentBody);
        }
        self::assertSame($expectedBody, $sentBody);
    }
}
