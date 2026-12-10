<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\Internal\Credential;
use Litebackup\LitebackupException;
use Litebackup\Tests\Support\ContractFixtures;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\TestCase;

/** A LITEBACKUP_API_KEY value is an API key, a join token, none, or refused without being repeated. */
final class CredentialsContractTest extends TestCase
{
    /** @return array<string, array{string}> */
    public static function fixtures(): array
    {
        return ContractFixtures::provide('credentials');
    }

    #[DataProvider('fixtures')]
    public function testCredential(string $name): void
    {
        $fixture = ContractFixtures::read('credentials', $name);
        $apiKey = is_string($fixture['api_key'] ?? null) ? $fixture['api_key'] : null;
        if (isset($fixture['expect'])) {
            /** @var array{code: string, message: string} $expected */
            $expected = $fixture['expect'];
            try {
                Credential::credentialType($apiKey);
                self::fail('the credential was accepted');
            } catch (LitebackupException $error) {
                self::assertSame([$expected['code'], $expected['message']], [$error->errorCode->value, $error->getMessage()]);
                foreach (self::secretParts((string) $apiKey) as $part) {
                    self::assertStringNotContainsString($part, $error->getMessage());
                }
            }
            return;
        }
        self::assertSame($fixture['type'] ?? null, Credential::credentialType($apiKey));
    }

    /**
     * The parts of a credential a message must never repeat: the whole
     * value before the server's address, and its ID and secret parts on
     * their own, so a message repeating either alone is caught too.
     *
     * @return list<string>
     */
    private static function secretParts(string $apiKey): array
    {
        $trimmed = (string) preg_replace('/\A\s+|\s+\z/u', '', $apiKey);
        $separator = strrpos($trimmed, '@');
        $credential = $separator === false ? $trimmed : substr($trimmed, 0, $separator);
        $parts = explode('_', $credential);
        return array_values(array_filter([$credential, $parts[2] ?? '', $parts[3] ?? ''], fn(string $part) => $part !== ''));
    }
}
