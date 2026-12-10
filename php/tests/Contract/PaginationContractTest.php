<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use DateTimeInterface;
use DateTimeZone;
use Generator;
use Litebackup\Client;
use Litebackup\EventType;
use Litebackup\LitebackupException;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use PHPUnit\Framework\Attributes\DataProvider;
use RuntimeException;

/** Iterators send each page's request in order and yield the items their fixtures name. */
final class PaginationContractTest extends DaemonTestCase
{
    /** @return array<string, array{string, string}> */
    public static function fixtures(): array
    {
        $paginationCases = [];
        foreach (['pagination', 'events'] as $fixtureDirectory) {
            foreach (ContractFixtures::names($fixtureDirectory) as $name) {
                $paginationCases[$fixtureDirectory . '/' . $name] = [$fixtureDirectory, $name];
            }
        }
        return $paginationCases;
    }

    #[DataProvider('fixtures')]
    public function testIteration(string $fixtureDirectory, string $name): void
    {
        $fixture = ContractFixtures::read($fixtureDirectory, $name);
        $skipReason = ContractFixtures::skipReason($fixture);
        if ($skipReason !== null) {
            self::markTestSkipped($skipReason);
        }
        /** @var list<array{request: array<string, mixed>, response: array{status: int, body: mixed, client_version?: string|null}}> $exchanges */
        $exchanges = $fixture['exchanges'];
        $answers = array_map(static function (array $exchange): array {
            $answer = [
                'match' => $exchange['request'],
                'status' => $exchange['response']['status'],
                'json' => $exchange['response']['body'],
            ];
            // An answer from a daemon other than the SDK's own version.
            if (array_key_exists('client_version', $exchange['response'])) {
                $answer['client_version'] = $exchange['response']['client_version'];
            }
            return $answer;
        }, $exchanges);
        $daemon = $this->startDaemon($answers, ['ordered' => true]);
        $client = $this->clientTo($daemon);
        $itemLimit = is_int($fixture['item_limit'] ?? null) ? $fixture['item_limit'] : null;
        $key = ContractFixtures::camelCase(ContractFixtures::text($fixture, 'item_key'));
        $items = [];
        $ended = null;
        try {
            foreach ($this->iteration($client, $fixture) as $item) {
                $items[] = self::fixtureValue($item->{$key});
                if ($itemLimit !== null && count($items) >= $itemLimit) {
                    break;
                }
            }
        } catch (LitebackupException $error) {
            $ended = $error;
        }
        /** @var array{items: list<mixed>, error?: array{code: string}} $expected */
        $expected = $fixture['expect'];
        self::assertSame($expected['items'], $items);
        if (isset($expected['error'])) {
            self::assertNotNull($ended);
            self::assertSame($expected['error']['code'], $ended->errorCode->value);
        } elseif ($ended !== null) {
            throw $ended;
        }
        self::assertCount(count($exchanges), $daemon->requests());
    }

    /**
     * @param array<string, mixed> $fixture
     * @return Generator<int, object, mixed, void>
     */
    private function iteration(Client $client, array $fixture): Generator
    {
        /** @var array{cursor?: string, after?: int, limit?: int, wait?: string, types?: list<string>, name?: string} $args */
        $args = $fixture['args'];
        return match ($fixture['operation']) {
            'databases.list' => $client->databases->list(),
            'databases.versions' => $client->databases->versions($args['name'] ?? '', $args['cursor'] ?? null, $args['limit'] ?? null),
            'events.watch' => $client->events->watch(
                $args['after'] ?? 0,
                types: isset($args['types']) ? array_map(EventType::from(...), $args['types']) : null,
                name: $args['name'] ?? null,
                wait: ContractFixtures::duration($args['wait'] ?? null),
            ),
            'backups.list' => $client->backups->list(),
            'replicas.list' => self::listed(static function () use ($client): array {
                $listing = $client->replicas->list();
                $names = array_merge(
                    array_map(static fn(object $prefix): string => $prefix->prefix, $listing->prefixes),
                    array_map(static fn(object $replica): string => $replica->name, $listing->replicas),
                );
                return array_map(static fn(string $name): object => (object) ['name' => $name], $names);
            }),
            default => throw new RuntimeException('no PHP mapping for ' . json_encode($fixture['operation'])),
        };
    }

    /**
     * Yields what a list call that reads every page returned.
     *
     * @param callable(): list<object> $read
     * @return Generator<int, object, mixed, void>
     */
    private static function listed(callable $read): Generator
    {
        yield from $read();
    }

    /** An iterated field as a fixture writes it: times as RFC 3339 in UTC. */
    private static function fixtureValue(mixed $value): mixed
    {
        if ($value instanceof DateTimeInterface) {
            return \DateTimeImmutable::createFromInterface($value)->setTimezone(new DateTimeZone('UTC'))->format('Y-m-d\TH:i:s\Z');
        }
        return $value;
    }
}
