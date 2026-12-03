<?php

declare(strict_types=1);

namespace Litebackup\Integrations;

use Litebackup\Client;
use Litebackup\Generated\ErrorCodes;
use Litebackup\LitebackupError;
use SplFileInfo;
use Stringable;

/**
 * The acquire and drain_on_shutdown settings the Laravel provider and the
 * Symfony bundle share. start() acquires each database in order, waiting up
 * to five minutes for a lock a stopped predecessor still holds; the first
 * refusal throws the daemon's error and acquires nothing after it, and a
 * backup rule's database, which the daemon answers without the write
 * lock, throws invalid_argument.
 * shutdown() drains the session with session->shutdown()'s defaults when
 * drain_on_shutdown is set: it syncs and releases every database the
 * session holds and stops its daemon. A drain that names failures throws
 * unavailable, "drain incomplete: <name>: <code>: <message>; ...".
 *
 * @internal
 */
final class SessionLifecycle
{
    /** Seconds an acquire at startup waits for the write lock another machine holds. */
    public const LOCK_TIMEOUT = 300;

    /**
     * @param array<string, mixed> $clientArgs named arguments of Client::__construct()
     * @param array<string, string|Stringable|SplFileInfo> $acquire each database name and its path, in order
     */
    public function __construct(
        private readonly array $clientArgs,
        public readonly array $acquire,
        public readonly bool $drainOnShutdown,
    ) {}

    /**
     * The acquire setting as database names and paths, in order.
     *
     * @return array<string, string|Stringable|SplFileInfo>
     */
    public static function acquireSetting(mixed $acquire): array
    {
        if ($acquire === null) {
            return [];
        }
        if (!is_array($acquire) || ($acquire !== [] && array_is_list($acquire))) {
            throw new ConfigurationError('litebackup.acquire must map database names to paths');
        }
        $databases = [];
        foreach ($acquire as $name => $path) {
            $name = (string) $name;
            if ($name === '') {
                throw new ConfigurationError('litebackup.acquire has an empty database name');
            }
            // An SplFileInfo is Stringable too.
            if (!(is_string($path) || $path instanceof Stringable) || (string) $path === '') {
                throw new ConfigurationError('litebackup.acquire.' . $name . ' needs a path');
            }
            $databases[$name] = $path;
        }
        return $databases;
    }

    /** The drain_on_shutdown setting: false unless it is true. */
    public static function drainSetting(mixed $drainOnShutdown): bool
    {
        if ($drainOnShutdown !== null && !is_bool($drainOnShutdown)) {
            throw new ConfigurationError('litebackup.drain_on_shutdown must be true or false');
        }
        return $drainOnShutdown === true;
    }

    /** Acquires each database in order, before the app opens it. */
    public function start(): void
    {
        if ($this->acquire === []) {
            return;
        }
        $client = $this->client();
        try {
            foreach ($this->acquire as $name => $path) {
                $acquired = $client->databases->acquire((string) $name, path: $path, lockTimeout: self::LOCK_TIMEOUT);
                if (!$acquired->database->acquired) {
                    throw LitebackupError::invalidArgument(
                        $name . " is a backup rule's database on this machine, which takes no write lock; "
                        . 'remove it from litebackup.acquire',
                    );
                }
            }
        } finally {
            $client->close();
        }
    }

    /** Drains the session when drain_on_shutdown is set; call it after the app closed its databases. */
    public function shutdown(): void
    {
        if (!$this->drainOnShutdown) {
            return;
        }
        $client = $this->client();
        try {
            $result = $client->session->shutdown();
        } finally {
            $client->close();
        }
        if ($result->failures === []) {
            return;
        }
        $failures = [];
        foreach ($result->failures as $failure) {
            $failures[] = $failure->name . ': ' . $failure->code . ': ' . $failure->message;
        }
        throw new LitebackupError(ErrorCodes::UNAVAILABLE, 'drain incomplete: ' . implode('; ', $failures));
    }

    private function client(): Client
    {
        // Configuration values are checked by the client, which throws invalid_argument.
        return new Client(...$this->clientArgs); // @phpstan-ignore argument.type
    }
}
