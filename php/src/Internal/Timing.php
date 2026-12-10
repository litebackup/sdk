<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Closure;

/**
 * The SDK's waits that its own tests shorten, and the clock its failover
 * role ages on, which they move by hand. They are not public: a caller sets
 * none of them.
 *
 * @internal
 */
final class Timing
{
    /**
     * How long one failover long-poll waits. It is shorter than
     * confirmationLimitSeconds, so a daemon that answers confirms the role in
     * time.
     */
    public static float $failoverEventWaitSeconds = 10.0;
    /**
     * The longest a failover reports a role the daemon has not confirmed.
     * 15 s is the default client heartbeat interval and a quarter of the
     * default 60 s session lease another machine waits out before it takes
     * over.
     */
    public static float $confirmationLimitSeconds = 15.0;
    /**
     * The clock, in seconds, a failover started next reads its role's age
     * on: how long since the daemon confirmed it. Null is the monotonic
     * Clock::now(). The waits a failover makes stay on Clock.
     *
     * @var (Closure(): float)|null
     */
    public static ?Closure $confirmationClock = null;
    /**
     * Seconds a database whose backup rule offloads (maximum_local_databases)
     * stays open in a pool unused before the pool closes it, so the rule
     * offloads it, unless idleClose says otherwise. It is well inside the
     * client's 10-minute idle window.
     */
    public static float $offloadIdleCloseSeconds = 120.0;
    /** How often a sync with bucket durability asks whether the bucket has its version yet. */
    public static float $bucketPollSeconds = 1.0;
}
