<?php

declare(strict_types=1);

// Litebackup's Laravel settings. Publish this file with
// php artisan vendor:publish --tag=litebackup-config.
return [
    // Whether queue:work, horizon:work, schedule:work, and Octane workers
    // register the backups when they start, and whether acquire and
    // drain_on_shutdown run. Null means yes, except in the testing
    // environment, which is never backed up.
    'enabled' => null,

    // Databases to acquire, in order, before the app opens them: in each
    // HTTP request before the service providers start (PHP-FPM keeps
    // nothing between requests; litebackup run --acquire saves the call),
    // in each Octane worker, and in each outermost console command. Each
    // waits up to five minutes for a lock a stopped predecessor still
    // holds; a database neither the server nor this machine has is
    // created. A relative path resolves against the app's base path.
    //
    //     'acquire' => ['app/main.sqlite' => 'database/database.sqlite'],
    'acquire' => [],

    // Drain the session when the outermost console command, such as
    // queue:work, finishes: sync and release every database it holds and
    // stop its daemon, which other processes may share. Never after an HTTP
    // request: run PHP-FPM under litebackup run, which drains when it stops.
    // Leave it off under litebackup run --drain-durability bucket, whose
    // drain then waits for the bucket.
    'drain_on_shutdown' => false,

    // The database connections to back up, each with backups->start()
    // options: name, prefix, maximum_local_databases, offload_durability,
    // and offload_rollback_journal. php artisan litebackup:start registers
    // them; run it at every deploy.
    //
    //     'connections' => ['sqlite' => ['name' => 'app/main.sqlite']],
    'connections' => [],

    // The client's settings; null leaves each to LITEBACKUP_API_KEY,
    // LITEBACKUP_SESSION, the session's socket, and LITEBACKUP_PATH.
    'api_key' => null,
    'session' => null,
    'socket_path' => null,
    'binary_path' => null,
];
