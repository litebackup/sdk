<?php

declare(strict_types=1);

namespace Litebackup\Tests\Frameworks\Symfony;

use Litebackup\Integrations\Symfony\SessionHooks;
use Litebackup\Tests\Support\FakeDaemon;
use ReflectionProperty;
use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\ConsoleEvents;
use Symfony\Component\Console\Event\ConsoleCommandEvent;
use Symfony\Component\Console\Event\ConsoleTerminateEvent;
use Symfony\Component\Console\Input\ArrayInput;
use Symfony\Component\Console\Output\NullOutput;
use Symfony\Component\EventDispatcher\EventDispatcherInterface;
use Symfony\Component\HttpFoundation\Request;

/**
 * litebackup.acquire is acquired once per process, before the first main
 * request or console command; drain_on_shutdown drains when a console
 * command terminates, never after a request.
 */
final class SessionHooksTest extends BundleTestCase
{
    private const WORKER = ['command' => 'messenger:consume', 'receivers' => ['memory'], '--limit' => '1', '--time-limit' => '1'];

    protected function setUp(): void
    {
        parent::setUp();
        (new ReflectionProperty(SessionHooks::class, 'acquired'))->setValue(null, false);
        (new ReflectionProperty(SessionHooks::class, 'commandDepth'))->setValue(null, 0);
    }

    /** @param list<array{name: string, code: string, message: string}> $drainFailures */
    private function sessionDaemon(array $drainFailures = []): FakeDaemon
    {
        return $this->startDaemon([
            FakeDaemon::json(['path' => '/v1/databases/acquire'], [
                'database' => [
                    'name' => 'app/main.sqlite', 'path' => $this->databasePath(), 'role' => 'origin',
                    'state' => 'syncing', 'acquired' => true, 'failover' => false, 'local_changed' => false,
                    'synced_server' => ['version' => 0, 'state_digest' => '0000000000000000'], 'synced_bucket' => ['version' => 0],
                    'journal_mode' => 'wal', 'page_count' => 0, 'sync_count' => 1, 'hint_misses' => 0,
                ],
                'decision' => 'created',
            ], 200, ['uses' => 0]),
            FakeDaemon::json(['path' => '/v1/sessions/shutdown'], ['released_count' => 1, 'failures' => $drainFailures], 200, ['uses' => 0]),
        ]);
    }

    public function testEachWorkerAcquiresAndDrainsOnTerminating(): void
    {
        $daemon = $this->sessionDaemon();
        $kernel = $this->startApp([
            'socket_path' => $daemon->socketPath,
            'acquire' => ['app/main.sqlite' => $this->databasePath(), 'app/jobs.sqlite' => 'var/jobs.sqlite'],
            'drain_on_shutdown' => true,
        ]);

        $first = self::console($kernel, self::WORKER);
        $second = self::console($kernel, self::WORKER);

        self::assertSame(Command::SUCCESS, $first->getStatusCode(), $first->getDisplay());
        self::assertSame(Command::SUCCESS, $second->getStatusCode(), $second->getDisplay());
        self::assertSame(
            [
                '/v1/databases/acquire', '/v1/databases/acquire', '/v1/sessions/shutdown',
                '/v1/databases/acquire', '/v1/databases/acquire', '/v1/sessions/shutdown',
            ],
            array_column($daemon->requests(), 'path'),
        );
        $bodies = $daemon->bodies();
        self::assertIsArray($bodies[0]);
        self::assertSame(['app/main.sqlite', $this->databasePath(), 300000], [$bodies[0]['name'], $bodies[0]['path'], $bodies[0]['lock_timeout_millis']]);
        self::assertIsArray($bodies[1]);
        self::assertSame(['app/jobs.sqlite', $this->workingDirectory . '/var/jobs.sqlite'], [$bodies[1]['name'], $bodies[1]['path']]);
    }

    public function testInnerCommandDrainsNothing(): void
    {
        $daemon = $this->sessionDaemon();
        $kernel = $this->startApp(['socket_path' => $daemon->socketPath, 'acquire' => ['app/main.sqlite' => $this->databasePath()], 'drain_on_shutdown' => true]);
        $events = $kernel->getContainer()->get('event_dispatcher');
        self::assertInstanceOf(EventDispatcherInterface::class, $events);
        $input = new ArrayInput([]);
        $output = new NullOutput();
        $outer = new Command('app:outer');
        $inner = new Command('app:inner');

        $events->dispatch(new ConsoleCommandEvent($outer, $input, $output), ConsoleEvents::COMMAND);
        $events->dispatch(new ConsoleCommandEvent($inner, $input, $output), ConsoleEvents::COMMAND);
        $events->dispatch(new ConsoleTerminateEvent($inner, $input, $output, 0), ConsoleEvents::TERMINATE);
        $afterInner = array_column($daemon->requests(), 'path');
        $events->dispatch(new ConsoleTerminateEvent($outer, $input, $output, 0), ConsoleEvents::TERMINATE);

        self::assertSame(['/v1/databases/acquire'], $afterInner);
        self::assertSame(['/v1/databases/acquire', '/v1/sessions/shutdown'], array_column($daemon->requests(), 'path'));
    }

    public function testRequestsAcquireOnceAndNeverDrain(): void
    {
        $daemon = $this->sessionDaemon();
        $kernel = $this->startApp(['socket_path' => $daemon->socketPath, 'acquire' => ['app/main.sqlite' => $this->databasePath()], 'drain_on_shutdown' => true]);

        foreach ([1, 2] as $_) {
            $request = Request::create('/ping');
            $response = $kernel->handle($request);
            $kernel->terminate($request, $response);
            self::assertSame('pong', $response->getContent());
        }

        self::assertSame(['/v1/databases/acquire'], array_column($daemon->requests(), 'path'));
    }

    public function testBuildCommandsAndADisabledAppNeitherAcquireNorDrain(): void
    {
        $daemon = $this->sessionDaemon();
        $settings = ['socket_path' => $daemon->socketPath, 'acquire' => ['app/main.sqlite' => $this->databasePath()], 'drain_on_shutdown' => true];

        $about = self::console($this->startApp($settings), ['command' => 'about']);
        $disabled = self::console($this->startApp(['enabled' => false] + $settings, null, 'dev'), self::WORKER);

        self::assertSame(Command::SUCCESS, $about->getStatusCode(), $about->getDisplay());
        self::assertSame(Command::SUCCESS, $disabled->getStatusCode(), $disabled->getDisplay());
        self::assertSame([], $daemon->requests());
    }

    public function testIncompleteDrainFailsTheCommand(): void
    {
        $daemon = $this->sessionDaemon([['name' => 'app/main.sqlite', 'code' => 'unavailable', 'message' => 'the server did not answer']]);
        $kernel = $this->startApp(['socket_path' => $daemon->socketPath, 'drain_on_shutdown' => true]);

        $tester = self::console($kernel, self::WORKER);

        self::assertNotSame(Command::SUCCESS, $tester->getStatusCode());
        self::assertStringContainsString('drain incomplete: app/main.sqlite: unavailable: the server did not answer', $tester->getDisplay());
        self::assertSame(['/v1/sessions/shutdown'], array_column($daemon->requests(), 'path'));
    }
}
