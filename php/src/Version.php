<?php

declare(strict_types=1);

namespace Litebackup;

/** The SDK's version and the oldest daemon it talks to. */
final class Version
{
    /** Sent with every call. Daemons refuse SDKs older than their minimum with sdk_unsupported. */
    public const VERSION = '2.1.0-beta.1';

    /** Connecting to an older daemon fails with daemon_unsupported. */
    public const MINIMUM_DAEMON_VERSION = '2.0.0';
}
