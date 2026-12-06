# Litebackup for Ruby

Use SQLite in production with Ruby and Rails. Litebackup adds continuous backups,
live read replicas, and automatic failover while your app keeps its SQLite driver.

Ruby 3.2 or later on Linux or macOS. The gem
has no runtime dependencies; the sqlite3 adapter and the Rails integration
load those gems when you require them.

Install the gem from RubyGems, or add it to your `Gemfile`:

```sh
gem install litebackup
export LITEBACKUP_API_KEY='JOIN_TOKEN@your-instance.litebackup.cloud'
```

`LITEBACKUP_API_KEY` is the value from **Machines → Add machine**, or an API
key followed by @ and your server address. RubyGems and Bundler install the
platform gem for Linux (glibc and musl) or macOS, on x64 or arm64, which
carries the `litebackup` command without putting it on `PATH`. Elsewhere the
plain gem uses an installed `litebackup` command: install it with
`curl -fsSL https://litebackup.com/cli.sh | bash`, or set `LITEBACKUP_PATH`.

## Back up an app's database

```ruby
require "fileutils"
require "litebackup"
require "litebackup/integrations/sqlite3"

FileUtils.mkdir_p("data")
database = SQLite3::Database.new("data/app.sqlite")
Litebackup::Client.open do |litebackup|
  rule = litebackup.backups.start(Litebackup::Integrations::SQLite3.database_path(database))
  puts "#{rule.id} #{rule.name}"
end
```

`backups.start` returns the saved rule when the same path was registered
with the same settings, so call it on every start. Different settings for a
saved path raise `rule_exists`, with the saved rule in `error.attributes["rule"]`.

A change waits at most the rule's backup latency before the daemon sends it
to your server. Pass `latency:` in seconds, from 0.001 up to a day, to set it
for the rule; the server's, 10 s unless it sets another, applies otherwise.
`databases.sync(name)` skips that wait: it backs the database up right away
and returns once your server has it.

## Rails

Name the databases to back up in `config/application.rb`. Each is a database
of the environment's `config/database.yml`, the Solid Queue, Cache, and Cable
databases included:

```ruby
require "litebackup/integrations/rails"

module App
  class Application < Rails::Application
    config.litebackup.databases = { primary: {}, queue: {}, cache: {}, cable: {} }
  end
end
```

The backups are registered after the app initializes, in every process that
starts it, with the same settings each time. Registration is off in the test
environment and in Rake tasks such as `assets:precompile` and `db:migrate`;
set `config.litebackup.enabled` to choose.

`config.litebackup.acquire = { "app.sqlite" => "storage/production.sqlite3" }`
acquires each database at startup, before Active Record opens it, waiting up to
five minutes for a predecessor's lock. `config.litebackup.drain_on_shutdown =
true` drains the session from an `at_exit` hook once Puma stopped serving;
an incomplete drain is logged to `Rails.logger`. Under `litebackup run` the
second drain is harmless; with `litebackup run --drain-durability cloud`, leave
`drain_on_shutdown` off, as the app's drain would release with server
durability first. A database is in `acquire` or in `databases`, not both: the
daemon refuses a backup of an acquired file. The [Ruby guide](../docs/sqlite-ruby.md) has the
options.

## Move a database between machines

A pool keeps a database open between calls. A lease locks the database for
this machine, so no other machine writes it, and keeps the lock until the
pool releases it:

```ruby
require "litebackup"
require "litebackup/integrations/sqlite3"

Litebackup::Client.open do |litebackup|
  litebackup.databases.pool(Litebackup::Integrations::SQLite3.adapter) do |pool|
    pool.lease("agents/42.sqlite", path: "data/agents/42.sqlite", durability: "server") do |db|
      db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
      db.execute("INSERT INTO steps (body) VALUES (?)", ["tests passed"])
    end
  end
end
```

The adapter never commits: SQLite commits each statement outside a
transaction, and a transaction the block leaves open is rolled back when the
pool closes the database. A block that raises, or that it leaves with
`break` or `return`, keeps the lease and never offloads.

An acquire creates a database neither the server nor this machine has, an
empty file at its path. `databases.acquire(name, path:, existing: true)` and
`pool.lease(name, path:, require_existing: true)` refuse it with `not_found`.

## Errors

Every failure is a `Litebackup::Error` with `code`, `message`, `status`,
`request_id`, `field`, and `attributes`. `request_id` is the ID to quote when
reporting a problem, and `field` is the request field at fault; each is `nil`
when there is none. `Litebackup::ErrorCode` names the codes worth matching:

```ruby
require "litebackup"

Litebackup::Client.open do |litebackup|
  litebackup.databases.acquire("agents/42.sqlite", path: "data/agents/42.sqlite")
rescue Litebackup::Error => e
  raise unless e.code == Litebackup::ErrorCode::LOCK_UNAVAILABLE

  warn("another machine writes agents/42.sqlite; try again later")
end
```

## Development

`scripts/test` runs the tests and rubocop in `ruby:3.2.11-slim`,
`ruby:3.3.14-slim`, and `ruby:3.4.13-slim` as the calling user;
`scripts/test generate` regenerates `lib/litebackup/generated/models.rb` from
`../client-openapi.yaml`. The [SDK reference](../docs/sdk-reference.md) lists
every method, and [the contract](../docs/sdk-contract.md) the behavior the
Go, TypeScript, Python, and Ruby SDKs share.
