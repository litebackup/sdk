# SQLite backups from Ruby and Rails

The Ruby SDK talks to the litebackup client on the same machine, as the
Python and TypeScript SDKs do. It needs Ruby 3.2 or later on Linux or macOS
and has no runtime dependencies. Install it with `gem install litebackup`, or
`gem "litebackup"` in your `Gemfile`; see [`ruby/`](../ruby/README.md).

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Plain Ruby](#plain-ruby)
- [Leases with the sqlite3 gem](#leases-with-the-sqlite3-gem)
- [Rails](#rails)

<!-- mdformat-toc end -->

## Plain Ruby

```ruby
require "litebackup"

Litebackup::Client.open do |litebackup|
  litebackup.backups.start("/var/lib/app/main.sqlite")
  litebackup.databases.versions("main.sqlite").each { |version| puts version.version }
end
```

`Litebackup::Client.new` takes `api_key:`, `session:`, `socket_path:`,
`binary_path:`, `launch:`, and `environment:`, which the
[SDK reference](sdk-reference.md) describes. A client is safe to share
between threads. A client made before a fork, as in a Puma app that preloads,
raises `invalid_argument` in the forked process: make one there.

Durations are seconds, so `timeout: 90` and `timeout: 1.5` are both
accepted, and so is an `ActiveSupport::Duration` such as `5.minutes`. Times
are `Time`, and paths are a `String` or a `Pathname`. `databases.acquire`
creates a database neither the server nor this machine has, an empty file at
its path; `require_existing: true` refuses it with a `Litebackup::Error`
whose `error.code?(Litebackup::ErrorCode::NOT_FOUND)` is true. Listings and
watches without a block return an `Enumerator`:

```ruby
require "litebackup"

litebackup = Litebackup::Client.new
litebackup.events.watch(after: -1, types: [Litebackup::EventType::RELEASED]).first(3)
litebackup.close
```

## Leases with the sqlite3 gem

`Litebackup::Integrations::SQLite3.adapter` opens an existing file with the
`sqlite3` gem and never creates one; a missing file raises `not_found`. Its
options go to `SQLite3::Database.new`, such as `results_as_hash: true`.

```ruby
require "litebackup"
require "litebackup/integrations/sqlite3"

Litebackup::Client.open do |litebackup|
  litebackup.databases.pool(Litebackup::Integrations::SQLite3.adapter, idle_release: 300) do |pool|
    durability = Litebackup::Durability::BUCKET
    pool.lease("agents/42.sqlite", path: "data/agents/42.sqlite", durability: durability, offload: true) do |db|
      db.transaction do
        db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
        db.execute("INSERT INTO steps (body) VALUES (?)", ["tests passed"])
      end
    end
  end
end
```

The first lease of a name locks the database for this machine and opens it,
creating an empty file when none is there unless `require_existing: true`,
which leaves a missing file missing and refuses a database neither the
server nor this machine has.
Later leases reuse the lock and the open database. The pool releases it after
`idle_release` seconds unused (a minute by default), on `pool.release(name)`,
or when the pool closes. With `durability`, a block that finishes returns once
the server, or with `Litebackup::Durability::BUCKET` the bucket, has what it
committed.

A block that raises, or that the code leaves with `break` or `return`, counts
as unfinished: the lease stays, and its release never offloads the file.
`next` finishes the block. `pool.use(name)` is for a database a backup rule on
this machine covers; uses of one database share its handle across threads.

A close that fails never releases, because a connection could still be open:
the pool raises a `Litebackup::Error` with code `lease_cleanup_failed`,
whose `error.lease_cleanup.step` is `Litebackup::LeaseCleanupStep::CLOSE`,
and the database stays locked for this machine until every connection is closed and
`pool.release(name)` succeeds. Several failures at once are a
`Litebackup::ErrorGroup`.

## Rails

```ruby
# config/application.rb
require "litebackup/integrations/rails"

module App
  class Application < Rails::Application
    config.litebackup.databases = {
      primary: {},
      queue: { name: "app/queue.sqlite" },
      cache: {},
      cable: {}
    }
  end
end
```

Each key of `databases` is a database name of the environment's
`config/database.yml`, replicas and hidden databases included. Its options
are those of `backups.start`: `name`, `prefix`, `exclude`, `latency`,
`offload_durability`, `watch`, `maximum_local_databases`, and
`offload_rollback_journal`. `config.litebackup`
also takes the client's `api_key`, `session`, `socket_path`, and
`binary_path`.

| Setting             | Default                                                         | What happens                                                                                              |
| ------------------- | --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| `databases`         | none                                                            | Nothing is registered until a database is named                                                           |
| `enabled`           | false in the test environment and in Rake tasks, true otherwise | The server, the console, and `bin/jobs` register the backups; `assets:precompile` and `db:migrate` do not |
| `acquire`           | none                                                            | Each name and path is acquired at startup, in order                                                       |
| `drain_on_shutdown` | false                                                           | The process that started the app drains the session at exit                                               |

After the app initializes, each named database's backup is started with a
client that closes once the rules are saved. Startup stops with
`Litebackup::Integrations::Railtie::ConfigurationError` for a name the
environment lacks, an adapter other than `sqlite3`, an in-memory or test
database, a file whose directory does not exist, an unknown key, or a backup
the daemon refuses. A database file that does not exist yet is created empty,
the database SQLite would create on first connect.

Registration runs once each time the app initializes: in Puma's master when
it preloads the app before forking workers (`preload_app!`), in each worker
when it does not, and in `bin/jobs`. The daemon returns the saved rule for the
same settings, so registering again is safe; changed settings raise
`rule_exists` at startup until the old rule is
stopped with `litebackup.backups.stop_rule(id)`.

### Acquire at startup, drain at shutdown

```ruby
# config/environments/production.rb
config.litebackup.acquire = { "app/production.sqlite" => "storage/production.sqlite3" } # or [[name, path], ...]
config.litebackup.drain_on_shutdown = true
```

`acquire` acquires each database in order in an initializer that runs before
`active_record.initialize_database`, waiting up to five minutes for the lock
of a predecessor that stopped without a drain. A relative path resolves
against `Rails.root`. A database neither the server nor this machine has is
created, an empty file at its path; a denied acquire raises the daemon's
`Litebackup::Error` and startup fails. A path a backup rule on this machine
tracks answers without the lock, which raises `invalid_argument`.

Name a database in `acquire` or in `databases`, not both: the daemon refuses
a backup of an acquired file, so the Railtie raises `ConfigurationError`
before registering when a path is in both. The Railtie registers only the
databases named in `databases`.

`drain_on_shutdown` installs an `at_exit` hook, never a signal trap: on
SIGTERM Puma stops serving and returns, then the hook disconnects Active
Record and calls `session.shutdown`. A drain with failures is logged to
`Rails.logger` as
`unavailable: drain incomplete: <name>: <code>: <message>; ...`, and the
process still exits. A startup whose acquire failed drains too.
Only the process that started the app drains: with Puma workers, use
`preload_app!` so the master drains once its workers stopped. A drain stops
the session's daemon, which other processes may share, so it is off by
default. Both settings follow `enabled`. Under `litebackup run`, which drains
after the app exits, the second drain is harmless. With
`litebackup run --drain-durability bucket`, leave `drain_on_shutdown` off: the
app's drain
uses server durability and releases first, so run's drain would find nothing
left to wait for in the bucket.

`Litebackup::Integrations::Lifecycle`
(`require "litebackup/integrations/lifecycle"`) does the same outside Rails:
`Lifecycle.new(acquire:, drain_on_shutdown:)`, then `start(client)` before the
app opens its databases and `shutdown(client)` after it closed them, which
raises the `unavailable` error.
