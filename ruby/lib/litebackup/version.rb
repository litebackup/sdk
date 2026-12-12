# frozen_string_literal: true

module Litebackup
  # Sent with every call. Daemons refuse SDKs older than their minimum with sdk_unsupported.
  VERSION = "2.1.0-beta.1"
  # Connecting to an older daemon fails with daemon_unsupported.
  MINIMUM_DAEMON_VERSION = "2.0.0"
end
