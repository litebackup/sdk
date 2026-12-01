<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\LitebackupError;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use PHPUnit\Framework\Attributes\DataProvider;

/** A daemon's non-200 answer becomes the error its fixture names. */
final class ErrorsContractTest extends DaemonTestCase
{
    /** @return array<string, array{string}> */
    public static function fixtures(): array
    {
        return ContractFixtures::provide('errors');
    }

    #[DataProvider('fixtures')]
    public function testError(string $name): void
    {
        $fixture = ContractFixtures::read('errors', $name);
        /** @var array{status: int, content_type: string, body: string, headers?: array<string, string>} $response */
        $response = $fixture['response'];
        $headerLines = [];
        foreach ($response['headers'] ?? [] as $headerName => $headerValue) {
            $headerLines[] = $headerName . ': ' . $headerValue;
        }
        $daemon = $this->startDaemon([[
            'status' => $response['status'],
            'content_type' => $response['content_type'],
            'body' => $response['body'],
            'headers' => $headerLines,
        ]]);
        $client = $this->clientTo($daemon);
        try {
            $client->rules->list();
            self::fail('the call did not fail');
        } catch (LitebackupError $error) {
            /** @var array{code: string, message: string, status: int, request_id: ?string, field: ?string, attributes: array<string, mixed>} $expected */
            $expected = $fixture['expect'];
            self::assertSame(
                [
                    $expected['code'],
                    $expected['message'],
                    $expected['status'],
                    $expected['request_id'],
                    $expected['field'],
                    $expected['attributes'],
                ],
                [
                    $error->errorCode,
                    $error->getMessage(),
                    $error->status,
                    $error->requestId,
                    $error->field,
                    $error->attributes,
                ],
            );
            self::assertSame($expected['code'] . ': ' . $expected['message'], $error->describe());
        }
    }
}
