# frozen_string_literal: true

# Back up, replicate, and restore SQLite databases with Litebackup.
#
# The client talks to the litebackup daemon of a session over its unix socket
# and starts it when it is not running, with the credential in
# LITEBACKUP_API_KEY:
#
#   require "litebackup"
#
#   Litebackup::Client.open do |litebackup|
#     litebackup.backups.start("/var/lib/app/main.sqlite")
#   end
#
# The sqlite3 gem's pool adapter is in litebackup/integrations/sqlite3, and
# the Rails integration in litebackup/integrations/rails. Everything under
# Litebackup::Internal is the SDK's plumbing, not public API.

require "fileutils"
require_relative "litebackup/version"
require_relative "litebackup/generated/error_codes"
require_relative "litebackup/closed_sets"
require_relative "litebackup/errors"
require_relative "litebackup/wire_model"
require_relative "litebackup/generated/models"
require_relative "litebackup/results"
require_relative "litebackup/umask"
require_relative "litebackup/wire"
require_relative "litebackup/credential"
require_relative "litebackup/paths"
require_relative "litebackup/binary"
require_relative "litebackup/launch"
require_relative "litebackup/transport"
require_relative "litebackup/foreground"
require_relative "litebackup/release"
require_relative "litebackup/connection"
require_relative "litebackup/readiness"
require_relative "litebackup/pool"
require_relative "litebackup/failover"
require_relative "litebackup/client"

module Litebackup
  # The spec's error codes as generated; ErrorCode lists them with the SDK's own.
  private_constant :SpecErrorCodes
end
