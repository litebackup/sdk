"""The SDK version and the oldest daemon it talks to."""

SDK_VERSION = "2.1.0-beta.1"
"""Sent with every call. Daemons refuse SDKs older than their minimum with sdk_unsupported."""

MINIMUM_DAEMON_VERSION = "2.0.0"
"""Connecting to an older daemon fails with daemon_unsupported."""
