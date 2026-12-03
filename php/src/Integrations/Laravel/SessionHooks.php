<?php

declare(strict_types=1);

namespace Litebackup\Integrations\Laravel;

use Illuminate\Contracts\Config\Repository;
use Illuminate\Contracts\Foundation\Application;
use Illuminate\Database\DatabaseManager; // vocabulary:allow Laravel's name
use Litebackup\Integrations\BackupRegistration;
use Litebackup\Integrations\ConfigurationError;
use Litebackup\Integrations\SessionLifecycle;
use SplFileInfo;
use Stringable;

/**
 * config/litebackup.php's acquire and drain_on_shutdown. The databases are
 * acquired before the app opens them: for an HTTP request before the
 * service providers start, when an Octane worker starts, and when the
 * outermost console command starts. PHP-FPM forgets every static between
 * requests, so it acquires in every request; the daemon answers an acquire
 * the session holds already without other work, and litebackup run
 * --acquire avoids the call. A console command starts after the service
 * providers do, so a provider must not open a database as it starts. The drain
 * runs when the outermost console command, such as a queue:work worker,
 * finishes, after the app's database connections are closed, never after
 * an HTTP request; the next command then acquires again. A relative path
 * resolves against the app's base path. Commands that build caches or
 * install the app, in BUILD_COMMANDS, neither acquire nor drain, nor does
 * the testing environment unless enabled is true.
 */
final class SessionHooks
{
    /** Commands that run while building or deploying the app and open no database. */
    public const BUILD_COMMANDS = [
        'litebackup:start', 'package:discover', 'vendor:publish', 'list', 'help', 'about', 'completion', '_complete',
        'config:cache', 'config:clear', 'route:cache', 'route:clear', 'view:cache', 'view:clear',
        'event:cache', 'event:clear', 'optimize', 'optimize:clear',
    ];

    /** Whether this PHP process holds the databases: acquired, and not drained since. */
    private static bool $acquired = false;
    /** How many console commands are running, one inside another through Artisan::call(). */
    private static int $commandDepth = 0;

    public function __construct(private readonly Application $app) {}

    /** Acquires the configured databases unless this PHP process holds them already. */
    public function acquireOnce(): void
    {
        if (self::$acquired || !$this->active()) {
            return;
        }
        $this->lifecycle()->start();
        self::$acquired = true;
    }

    /**
     * acquireOnce() before a console command, unless it is one of
     * BUILD_COMMANDS. Laravel reports every command's end through
     * Symfony's console.terminate, a failed start included, so each start
     * counts toward the depth before it acquires.
     */
    public function commandStarting(?string $command): void
    {
        self::$commandDepth++;
        if (!self::buildCommand($command)) {
            $this->acquireOnce();
        }
    }

    /**
     * With drain_on_shutdown, closes the app's database connections and
     * drains the session once the outermost console command finishes.
     */
    public function commandFinished(?string $command): void
    {
        self::$commandDepth = max(0, self::$commandDepth - 1);
        if (self::$commandDepth > 0 || self::buildCommand($command) || !$this->active()) {
            return;
        }
        $lifecycle = $this->lifecycle();
        if (!$lifecycle->drainOnShutdown) {
            return;
        }
        if ($this->app->bound('db')) {
            $databases = $this->app->make('db');
            if ($databases instanceof DatabaseManager) { // vocabulary:allow Laravel's name
                foreach (array_keys($databases->getConnections()) as $connection) {
                    $databases->disconnect((string) $connection);
                }
            }
        }
        try {
            $lifecycle->shutdown();
        } finally {
            self::$acquired = false;
        }
    }

    private static function buildCommand(?string $command): bool
    {
        return $command === null || $command === '' || in_array($command, self::BUILD_COMMANDS, true);
    }

    /** Whether the hooks run: the enabled setting, or yes outside the testing environment. */
    private function active(): bool
    {
        $enabled = $this->configuration()->get('litebackup.enabled');
        if ($enabled !== null) {
            return $enabled === true;
        }
        return !$this->app->environment('testing');
    }

    private function lifecycle(): SessionLifecycle
    {
        $settings = $this->configuration()->get('litebackup', []);
        $settings = is_array($settings) ? $settings : [];
        $acquire = [];
        foreach (SessionLifecycle::acquireSetting($settings['acquire'] ?? null) as $name => $path) {
            $acquire[$name] = $this->resolve($path);
        }
        return new SessionLifecycle(
            BackupRegistration::clientOptions($settings),
            $acquire,
            SessionLifecycle::drainSetting($settings['drain_on_shutdown'] ?? null),
        );
    }

    /** A relative path against the app's base path, as the connections resolve. */
    private function resolve(string|Stringable|SplFileInfo $path): string
    {
        $path = $path instanceof SplFileInfo ? $path->getPathname() : (string) $path;
        return str_starts_with($path, '/') ? $path : $this->app->basePath($path);
    }

    private function configuration(): Repository
    {
        $configuration = $this->app->make('config');
        if (!$configuration instanceof Repository) {
            throw new ConfigurationError('litebackup: the app has no configuration repository');
        }
        return $configuration;
    }
}
