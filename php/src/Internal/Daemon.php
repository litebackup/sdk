<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Closure;
use JsonException;
use Litebackup\ErrorCode;
use Litebackup\LitebackupException;

/**
 * A client's connection to its session's daemon: launching it, the connect
 * probe, sending calls, and what closing the client stops. The groups and
 * handles share one.
 *
 * @internal
 */
final class Daemon
{
    private readonly Transport $transport;
    private readonly int $ownerPID;
    private bool $connected = false;
    private bool $closed = false;
    private string $daemonVersion = '';
    /** @var array<int, ChildCommand> the foreground jobs running, by object ID */
    private array $jobs = [];
    /** @var array<int, Closure(): void> what closing stops, such as a failover's following, by object ID */
    private array $closeHooks = [];

    public function __construct(public readonly ClientSettings $settings)
    {
        $this->transport = new Transport($settings->socketPath);
        $this->ownerPID = getmypid() ?: 0;
    }

    /** The daemon's version, from its last answer. */
    public function daemonVersion(): string
    {
        return $this->daemonVersion;
    }

    public function closed(): bool
    {
        return $this->closed;
    }

    /**
     * Connects unless connected, with the connect probe bounded by the
     * deadline, a monotonic time, of the call that connects. Without launch,
     * a daemon that is not running is not started.
     */
    public function connect(?float $deadline, bool $launch = true): void
    {
        $this->ensureOpen();
        if ($this->connected) {
            return;
        }
        $settings = $this->settings;
        if ($launch && !$settings->explicitSocket && $settings->launch && $settings->session !== null) {
            Launch::launchDaemon(
                $settings->session,
                $settings->socketPath,
                $settings->environment,
                $settings->apiKey,
                $settings->binaryPath,
            );
        }
        $this->send(Wire::connectProbe(), null, self::secondsLeft($deadline), probe: true);
        $this->connected = true;
    }

    /**
     * Connects, then sends a call. Without launch, a daemon that is not
     * running is not started, and the call fails with connection_failed.
     *
     * @template T
     * @param Call<T> $call
     * @return T
     */
    public function call(Call $call, bool $launch = true): mixed
    {
        // Encoded first, so an argument JSON cannot carry fails before
        // anything is launched or sent.
        $body = self::encodedBody($call);
        $deadlineSeconds = $call->deadlineSeconds();
        $deadline = $deadlineSeconds === null ? null : Clock::now() + $deadlineSeconds;
        $this->connect($deadline, $launch);
        return $this->send($call, $body, self::secondsLeft($deadline));
    }

    /**
     * Ends running foreground backups, runs the close hooks, and closes
     * connections. A second close does nothing.
     */
    public function close(): void
    {
        $this->closed = true;
        $this->transport->close();
        // A forked child has no jobs or failovers of its own.
        if ($this->ownerPID !== getmypid()) {
            return;
        }
        $closeHooks = $this->closeHooks;
        $this->closeHooks = [];
        foreach ($closeHooks as $closeHook) {
            $closeHook();
        }
        foreach ($this->jobs as $job) {
            Foreground::stopJob($job);
        }
    }

    /** Throws closed after close, and invalid_argument in a forked child. */
    public function ensureOpen(): void
    {
        if ($this->closed) {
            throw Errors::closed();
        }
        if ($this->ownerPID === getmypid()) {
            return;
        }
        throw Errors::invalidArgument(
            'this client was made in process ' . $this->ownerPID . ' and cannot be used after a fork; '
            . 'make a new client in this process',
        );
    }

    /** Registers a running job so close stops it. */
    public function addJob(ChildCommand $job): void
    {
        $this->jobs[spl_object_id($job)] = $job;
    }

    public function removeJob(ChildCommand $job): void
    {
        unset($this->jobs[spl_object_id($job)]);
    }

    /**
     * Runs closeHook once when the client closes, unless removed first.
     *
     * @param Closure(): void $closeHook
     */
    public function addCloseHook(object $owner, Closure $closeHook): void
    {
        $this->closeHooks[spl_object_id($owner)] = $closeHook;
    }

    public function removeCloseHook(object $owner): void
    {
        unset($this->closeHooks[spl_object_id($owner)]);
    }

    /**
     * @template T
     * @param Call<T> $call
     * @return T
     */
    private function send(Call $call, ?string $body, ?float $deadlineSeconds, bool $probe = false): mixed
    {
        $this->ensureOpen();
        $answer = $this->transport->request($call->method, $call->target(), $body, $deadlineSeconds);
        $this->daemonVersion = $answer->daemonVersion;
        // Every answer is checked before it is decoded or reported as a success, so a daemon replaced
        // by an older one after connecting is refused; the request was already sent, so it may have acted.
        Wire::checkDaemonVersion($this->daemonVersion, $this->settings->session, sent: !$probe);
        return Wire::decodeAnswer($call, $answer->status, $answer->body, $answer->requestId);
    }

    /** @param Call<mixed> $call */
    private static function encodedBody(Call $call): ?string
    {
        try {
            return $call->encodedBody();
        } catch (JsonException $error) {
            throw Errors::fromCode(
                ErrorCode::InvalidArgument,
                'the request to ' . $call->path . ' cannot be sent as JSON: ' . $error->getMessage(),
                0,
                $error,
            );
        }
    }

    /**
     * What is left of a call's deadline, a monotonic time: null without a
     * deadline, and timeout once nothing is left.
     */
    private static function secondsLeft(?float $deadline): ?float
    {
        if ($deadline === null) {
            return null;
        }
        $left = $deadline - Clock::now();
        if ($left <= 0) {
            throw Errors::fromCode(
                ErrorCode::Timeout,
                "the daemon did not answer within the call's timeout; it may still finish the operation",
            );
        }
        return $left;
    }

    /** Whether an error says the daemon gave no answer: a timeout of the client's own, or a broken connection. */
    public static function unanswered(LitebackupException $error): bool
    {
        return $error->status === 0
            && ($error->errorCode === ErrorCode::Timeout || $error->errorCode === ErrorCode::ConnectionFailed);
    }
}
