<?php

declare(strict_types=1);

namespace Litebackup\Integrations\Laravel;

use Illuminate\Console\Events\CommandFinished;
use Illuminate\Console\Events\CommandStarting;
use Illuminate\Contracts\Events\Dispatcher;
use Illuminate\Foundation\Application;
use Illuminate\Foundation\Bootstrap\BootProviders; // vocabulary:allow Laravel's name
use Illuminate\Support\ServiceProvider;

/**
 * Registers continuous backups of a Laravel app's SQLite databases, found
 * through package discovery. Name the connections in config/litebackup.php
 * and run php artisan litebackup:start at deploy. queue:work, horizon:work
 * (each Horizon child), and schedule:work register once when they start,
 * and Octane once per worker start; queue:listen runs queue:work for each
 * job, so it registers in each job's process. HTTP requests, migrations,
 * and other commands never register.
 *
 * The acquire setting's databases are acquired before the app opens them,
 * an HTTP request's before the service providers start, and drain_on_shutdown
 * drains the session when the outermost console command finishes; see
 * SessionHooks. PHP-FPM and other servers
 * stopped with a signal run no PHP at shutdown, so run them under
 * litebackup run instead of draining.
 */
final class LitebackupServiceProvider extends ServiceProvider
{
    /** Octane's event, named as a string because Octane is optional. */
    public const OCTANE_WORKER_STARTING = 'Laravel\Octane\Events\WorkerStarting';

    public function register(): void
    {
        $this->mergeConfigFrom(dirname(__DIR__, 3) . '/config/litebackup.php', 'litebackup');
        $this->app->singleton(DatabaseBackups::class);
        $this->app->singleton(SessionHooks::class);
        if ($this->app->runningInConsole()) {
            return;
        }
        // An HTTP request acquires before any service provider starts and could open a database.
        $acquire = function (): void {
            $this->app->make(SessionHooks::class)->acquireOnce();
        };
        if ($this->app instanceof Application && !$this->app->isBooted()) { // vocabulary:allow Laravel's name
            $this->app->beforeBootstrapping(BootProviders::class, $acquire); // vocabulary:allow Laravel's name
        } else {
            $this->app->booted($acquire); // vocabulary:allow Laravel's name
        }
    }

    public function boot(): void // vocabulary:allow Laravel's name
    {
        $events = $this->app->make(Dispatcher::class);
        $events->listen(self::OCTANE_WORKER_STARTING, function (): void {
            $this->app->make(SessionHooks::class)->acquireOnce();
            $this->app->make(DatabaseBackups::class)->registerOnce();
        });
        if (!$this->app->runningInConsole()) {
            return;
        }
        $this->publishes([dirname(__DIR__, 3) . '/config/litebackup.php' => $this->app->configPath('litebackup.php')], 'litebackup-config');
        $this->commands([StartCommand::class]);
        $events->listen(CommandStarting::class, function (CommandStarting $event): void {
            $this->app->make(SessionHooks::class)->commandStarting($event->command);
            if (in_array($event->command, DatabaseBackups::WORKER_COMMANDS, true)) {
                $this->app->make(DatabaseBackups::class)->registerOnce();
            }
        });
        $events->listen(CommandFinished::class, function (CommandFinished $event): void {
            $this->app->make(SessionHooks::class)->commandFinished($event->command);
        });
    }
}
