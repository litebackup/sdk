<?php

declare(strict_types=1);

namespace Litebackup\Tests\Contract;

use Litebackup\ErrorCode;
use Litebackup\Internal\Generated\ErrorCodes;
use Litebackup\LitebackupException;
use Litebackup\Tests\Support\ContractFixtures;
use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\WatchMethod;
use PHPUnit\Framework\Attributes\DataProvider;
use ReflectionClass;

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
            iterator_to_array($client->backups->list());
            self::fail('the call did not fail');
        } catch (LitebackupException $error) {
            /** @var array{code: string, message: string, status: int, request_id: ?string, field: ?string, attributes: array<string, mixed>, code_known?: bool, code_checks?: list<array{code: string, matches: bool}>} $expected */
            $expected = $fixture['expect'];
            self::assertSame(
                [
                    ErrorCode::tryFrom($expected['code']) ?? ErrorCode::Unknown,
                    $expected['message'],
                    $expected['status'],
                    $expected['request_id'],
                    $expected['field'],
                ],
                [
                    $error->errorCode,
                    $error->getMessage(),
                    $error->status,
                    $error->requestId,
                    $error->field,
                ],
            );
            self::assertSame($expected['code'] . ': ' . $expected['message'], $error->describe());
            $this->assertTypedError($expected, $error);
        }
    }

    /** Every error code in the socket API spec is an ErrorCode case, so none of them reads as Unknown. */
    public function testEverySpecCodeIsACase(): void
    {
        $codes = (new ReflectionClass(ErrorCodes::class))->getConstants();
        self::assertNotSame([], $codes);
        foreach ($codes as $constant => $code) {
            self::assertIsString($code);
            self::assertNotNull(ErrorCode::tryFrom($code), $constant);
        }
    }

    /**
     * The code as sent, whether this SDK knows it, what isCode() matches,
     * and the saved rule a rule_exists answer carries, which rule() returns
     * as a BackupRule.
     *
     * @param array{code: string, attributes: array<string, mixed>, code_known?: bool, code_checks?: list<array{code: string, matches: bool}>} $expected
     */
    private function assertTypedError(array $expected, LitebackupException $error): void
    {
        self::assertSame($expected['code'], $error->reportedCode);
        self::assertNull($error->leaseCleanup);
        if (isset($expected['code_known'])) {
            self::assertSame($expected['code_known'], $error->errorCode !== ErrorCode::Unknown);
        }
        foreach ($expected['code_checks'] ?? [['code' => $expected['code'], 'matches' => true]] as $check) {
            self::assertSame($check['matches'], $error->isCode($check['code']), $check['code']);
            $constant = ErrorCode::tryFrom($check['code']);
            if ($constant !== null) {
                // ErrorCode::Unknown matches no error, whatever its code.
                self::assertSame($check['matches'] && $constant !== ErrorCode::Unknown, $error->isCode($constant), $check['code']);
            }
        }
        self::assertFalse($error->isCode(ErrorCode::Unknown));
        $rule = $expected['attributes']['rule'] ?? null;
        if (!is_array($rule)) {
            self::assertNull($error->rule());
            return;
        }
        $saved = $error->rule();
        self::assertNotNull($saved);
        self::assertSame(
            [$rule['id'], $rule['path'], $rule['name'], null, WatchMethod::Inotify, false],
            [$saved->id, $saved->path, $saved->name, $saved->prefix, $saved->watch, $saved->failover],
        );
    }
}
