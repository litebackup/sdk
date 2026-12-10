<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Client;
use Litebackup\Failover;
use Litebackup\Tests\Support\ContractFixtures;
use PHPUnit\Framework\TestCase;

/**
 * Checks the PHP SDK against testdata/contract/names/sdk-names.json, the
 * names every SDK shares. PHP spells operations as TypeScript does, in
 * camelCase, and exports every shared type under Litebackup\.
 */
final class SdkNamesTest extends TestCase
{
    /** @return array{operations: list<array{operation: string}>, types: list<string>, spellings: list<array{concept: string, php?: ?string}>, removed: array<string, list<string>>} */
    private static function sdkNames(): array
    {
        $text = (string) file_get_contents(ContractFixtures::ROOT . '/names/sdk-names.json');
        /** @var array{operations: list<array{operation: string}>, types: list<string>, spellings: list<array{concept: string, php?: ?string}>, removed: array<string, list<string>>} */
        return json_decode($text, true, 512, JSON_THROW_ON_ERROR);
    }

    public function testSharedOperationMethods(): void
    {
        $client = new Client(socketPath: '/nonexistent/client.sock');
        try {
            foreach (self::sdkNames()['operations'] as $entry) {
                [$group, $method] = explode('.', $entry['operation'], 2);
                if ($group === 'failover') {
                    self::assertTrue(method_exists(Failover::class, ContractFixtures::camelCase($method)), $entry['operation']);
                    continue;
                }
                self::assertTrue(property_exists($client, $group), $entry['operation']);
                $groupObject = $client->{$group};
                self::assertIsObject($groupObject);
                self::assertTrue(method_exists($groupObject, ContractFixtures::camelCase($method)), $entry['operation']);
            }
        } finally {
            $client->close();
        }
    }

    public function testSharedTypeExports(): void
    {
        foreach (self::sdkNames()['types'] as $typeName) {
            self::assertTrue(self::exists($typeName), $typeName);
        }
    }

    /** PHP's own spelling of each concept that has one exists. */
    public function testSpellings(): void
    {
        $checked = 0;
        foreach (self::sdkNames()['spellings'] as $entry) {
            $name = $entry['php'] ?? null;
            if ($name === null) {
                continue;
            }
            self::assertTrue(self::exists($name), $entry['concept'] . ': ' . $name);
            $checked++;
        }
        self::assertGreaterThan(0, $checked);
    }

    /** No 1.x name the contract removed is left. */
    public function testRemovedNames(): void
    {
        $removed = self::sdkNames()['removed']['php'] ?? [];
        self::assertNotSame([], $removed);
        foreach ($removed as $name) {
            self::assertFalse(self::exists($name), $name . ' still exists');
        }
    }

    /**
     * Whether a name in sdk-names.json notation exists: a bare name is a
     * class, interface, or enum under Litebackup\, and Type.name a property
     * or method of one.
     */
    private static function exists(string $name): bool
    {
        $parts = explode('.', $name, 2);
        $type = 'Litebackup\\' . $parts[0];
        $typeExists = class_exists($type) || interface_exists($type) || enum_exists($type);
        if (!$typeExists || count($parts) === 1) {
            return $typeExists;
        }
        return property_exists($type, $parts[1]) || method_exists($type, $parts[1]);
    }
}
