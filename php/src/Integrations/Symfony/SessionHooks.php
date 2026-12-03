<?php

declare(strict_types=1);

namespace Litebackup\Integrations\Symfony;

use Doctrine\DBAL\Connection;
use Doctrine\Persistence\ManagerRegistry;
use Litebackup\Integrations\BackupRegistration;
use Litebackup\Integrations\SessionLifecycle;
use Symfony\Component\Console\Event\ConsoleCommandEvent;
use Symfony\Component\Console\Event\ConsoleTerminateEvent;
use Symfony\Component\HttpKernel\Event\RequestEvent;

/**
 * litebackup.acquire and litebackup.drain_on_shutdown. The databases are
 * acquired before the app opens them: before the first main request and
 * when the outermost console command starts. PHP-FPM forgets every static
 * between requests, so it acquires in every request; the daemon answers an
 * acquire the session holds already without other work, and litebackup
 * run --acquire avoids the call. The drain runs when the outermost console
 * command, such as a messenger:consume worker, terminates, after the
 * Doctrine connections are closed, never after an HTTP request; the next
 * command then acquires again. Commands that build caches or install the app,
 * in BUILD_COMMANDS, neither acquire nor drain, nor does anything while
 * enabled is false.
 */
final class SessionHooks
{
    /** Commands that run while building or deploying the app and open no database. */
    public const BUILD_COMMANDS = [
        'litebackup:start', 'cache:clear', 'cache:warmup', 'assets:install', 'list', 'help', 'about', 'completion', '_complete',
    ];

    /** Whether this PHP process holds the databases: acquired, and not drained since. */
    private static bool $acquired = false;
    /** How many console commands are running, one inside another. */
    private static int $commandDepth = 0;

    private readonly SessionLifecycle $lifecycle;

    /**
     * @param array<array-key, mixed> $acquire each database name and its path, in order
     * @param array<array-key, mixed> $clientSettings api_key, session, socket_path, and binary_path
     */
    public function __construct(
        private readonly ManagerRegistry $doctrine,
        array $acquire,
        bool $drainOnShutdown,
        array $clientSettings,
        private readonly bool $enabled,
    ) {
        $this->lifecycle = new SessionLifecycle(
            BackupRegistration::clientOptions($clientSettings),
            SessionLifecycle::acquireSetting($acquire),
            $drainOnShutdown,
        );
    }

    /** Acquires the configured databases unless this PHP process holds them already. */
    public function acquireOnce(): void
    {
        if (self::$acquired || !$this->enabled) {
            return;
        }
        $this->lifecycle->start();
        self::$acquired = true;
    }

    public function acquireBeforeRequest(RequestEvent $event): void
    {
        if ($event->isMainRequest()) {
            $this->acquireOnce();
        }
    }

    /** Every console.command is followed by a console.terminate, a failed one included. */
    public function acquireBeforeCommand(ConsoleCommandEvent $event): void
    {
        self::$commandDepth++;
        if (!$this->buildCommand($event->getCommand()?->getName())) {
            $this->acquireOnce();
        }
    }

    /** With drain_on_shutdown, closes the Doctrine connections and drains the session once the outermost command terminates. */
    public function drainAfterCommand(ConsoleTerminateEvent $event): void
    {
        self::$commandDepth = max(0, self::$commandDepth - 1);
        if (self::$commandDepth > 0 || !$this->enabled || !$this->lifecycle->drainOnShutdown || $this->buildCommand($event->getCommand()?->getName())) {
            return;
        }
        foreach ($this->doctrine->getConnections() as $connection) {
            if ($connection instanceof Connection) {
                $connection->close();
            }
        }
        try {
            $this->lifecycle->shutdown();
        } finally {
            self::$acquired = false;
        }
    }

    private function buildCommand(?string $name): bool
    {
        return $name === null || $name === '' || in_array($name, self::BUILD_COMMANDS, true);
    }
}
