<?php

declare(strict_types=1);

namespace Litebackup;

use Litebackup\Internal\ClientSettings;
use Litebackup\Internal\Daemon;
use Stringable;

/**
 * Talks to the Litebackup daemon of one session over its unix socket,
 * starting it like the CLI does. It connects on first use. close() never
 * shuts the daemon down:
 *
 *     $litebackup = new Litebackup\Client();
 *     try {
 *         $litebackup->backups->start('/var/lib/app/main.sqlite');
 *     } finally {
 *         $litebackup->close();
 *     }
 *
 * A client belongs to the PHP process that made it. One made before a fork
 * is refused in the child with invalid_argument, and closing it there only
 * closes the child's descriptors; make a new client in the child.
 */
final class Client
{
    /** Continuous backup rules and one-shot backup jobs. */
    public readonly Backups $backups;
    /** Databases on this machine and on the server. */
    public readonly Databases $databases;
    /** Databases run on several machines, one writer at a time. */
    public readonly Failovers $failovers;
    /** Readonly copies kept on this machine. */
    public readonly Replicas $replicas;
    /** The daemon's event log. */
    public readonly Events $events;
    /** The session and its daemon. */
    public readonly Session $session;

    private readonly Daemon $daemon;

    /**
     * @param string|null $apiKey the credential the daemon uses when it
     *     starts: an API key, or a join token it exchanges once for a key of
     *     this machine, then @ and the server's address; LITEBACKUP_API_KEY
     *     by default, and '' for none. The daemon keeps the key it saved
     *     unless this holds a different credential, which the launch refuses
     *     with drain_required while the client has write locks; a daemon
     *     already running keeps its key until it restarts. Foreground
     *     backups use it too.
     * @param string|null $session the session name; LITEBACKUP_SESSION, then default.
     * @param string|Stringable|null $socketPath connect to this socket and never start a daemon.
     * @param string|Stringable|null $binaryPath the litebackup binary that starts the daemon;
     *     LITEBACKUP_PATH, then litebackup on PATH, then ~/.local/bin/litebackup.
     * @param bool $launch start the session daemon when it is not running.
     * @param array<string, string>|null $environment the environment for resolving paths and
     *     starting the daemon; this process's by default.
     */
    public function __construct(
        ?string $apiKey = null,
        ?string $session = null,
        string|Stringable|null $socketPath = null,
        string|Stringable|null $binaryPath = null,
        bool $launch = true,
        ?array $environment = null,
    ) {
        $this->daemon = new Daemon(new ClientSettings($apiKey, $session, $socketPath, $binaryPath, $launch, $environment));
        $this->backups = new Backups($this->daemon);
        $this->databases = new Databases($this->daemon);
        $this->failovers = new Failovers($this->daemon, $this->databases);
        $this->replicas = new Replicas($this->daemon);
        $this->events = new Events($this->daemon);
        $this->session = new Session($this->daemon);
    }

    /** The version of the daemon this client last heard from, or '' before it connected. */
    public function daemonVersion(): string
    {
        return $this->daemon->daemonVersion();
    }

    public function socketPath(): string
    {
        return $this->daemon->settings->socketPath;
    }

    /** The session name, or null for a client of an explicit socket path. */
    public function sessionName(): ?string
    {
        return $this->daemon->settings->session;
    }

    public function closed(): bool
    {
        return $this->daemon->closed();
    }

    /**
     * Connects, starting the daemon when needed; fails with
     * daemon_unsupported for a daemon older than Version::MINIMUM_DAEMON_VERSION.
     */
    public function connect(): void
    {
        $this->daemon->connect(null);
    }

    /**
     * Ends running foreground backups, makes the failovers it started
     * unknown, and closes connections. The daemon keeps running, and so do
     * its failovers and acquired databases. A second close does nothing.
     */
    public function close(): void
    {
        $this->daemon->close();
    }
}
