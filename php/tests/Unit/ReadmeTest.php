<?php

declare(strict_types=1);

namespace Litebackup\Tests\Unit;

use Litebackup\Tests\Support\DaemonTestCase;
use Litebackup\Tests\Support\FakeDaemon;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\Attributes\RequiresPhpExtension;
use RuntimeException;

/** Every complete PHP example in README.md, the blocks that start with <?php, runs against the fake daemon. */
final class ReadmeTest extends DaemonTestCase
{
    /**
     * The complete examples, keyed by their position.
     *
     * @return array<string, array{string}>
     */
    public static function examples(): array
    {
        $text = (string) file_get_contents(__DIR__ . '/../../README.md');
        preg_match_all('/^```php\n(<\?php\n.*?)^```$/ms', $text, $matches);
        $examples = [];
        foreach ($matches[1] as $index => $code) {
            $examples['example ' . ($index + 1)] = [$code];
        }
        return $examples;
    }

    /** The example's code to run: its autoload line dropped and its client pointed at the fake daemon. */
    private static function runnable(string $code, string $socketPath): string
    {
        $code = (string) preg_replace('/^<\?php\n/', '', $code);
        $code = (string) preg_replace('/^require __DIR__ \. \'\/vendor\/autoload\.php\';\n/m', '', $code);
        $client = 'new Client()';
        if (!str_contains($code, $client)) {
            throw new RuntimeException('the example does not create a client with ' . $client);
        }
        return str_replace($client, 'new Client(socketPath: ' . var_export($socketPath, true) . ')', $code);
    }

    /** @return list<array<string, mixed>> */
    private function answers(): array
    {
        $name = 'agents/42.sqlite';
        $path = $this->workingDirectory . '/data/' . $name;
        $database = ['name' => $name, 'path' => $path, 'role' => 'origin', 'state' => 'synced'];
        return [
            FakeDaemon::json(['path' => '/v1/backup-rules/start'], [
                'id' => 'rule-1', 'path' => $this->workingDirectory . '/data/app.sqlite', 'name' => 'app.sqlite',
                'name_prefix' => '', 'watch' => 'inotify', 'maximum_local_databases' => 0,
                'offload_durability' => 'server', 'offload_rollback_journal' => false, 'failover' => false,
            ], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/databases/acquire'], [
                'database' => $database + ['acquired' => true], 'decision' => 'created',
            ], 200, ['uses' => 0, 'create_file' => $path]),
            FakeDaemon::json(['path' => '/v1/databases/get'], $database + ['acquired' => true], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/databases/sync'], $database + [
                'synced_server' => ['version' => 1], 'synced_bucket' => ['version' => 1],
            ], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/databases/release'], ['database' => $database], 200, ['uses' => 0]),
        ];
    }

    #[DataProvider('examples')]
    #[RequiresPhpExtension('pdo_sqlite')]
    #[RequiresPhpExtension('sqlite3')]
    public function testExampleRuns(string $code): void
    {
        // From an empty directory, as a reader would run it: the example
        // creates what it needs, and an acquire creates its database file,
        // as the daemon does.
        self::assertSame(['.', '..'], scandir($this->workingDirectory));
        $daemon = $this->startDaemon($this->answers());
        ob_start();
        try {
            eval(self::runnable($code, $daemon->socketPath));
        } finally {
            ob_end_clean();
        }
        self::assertNotSame([], $daemon->requests(), 'the example made no requests');
    }

    public function testReadmeHasCompleteExamples(): void
    {
        self::assertGreaterThanOrEqual(2, count(self::examples()));
    }
}
