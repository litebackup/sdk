# SQLite backup guides for Litebackup

Start with the [README](../README.md) to install Litebackup and back up your first
database. The [product overview](https://litebackup.com/overview) shows how to
check backup status and browse database versions in the console.

## Backup use cases

- [Back up SQLite while your app writes][live-backup].
- [Back up an AI agent's local SQLite state][agent-backups].
- [Back up SQLite files on IoT devices][iot-backups].
- [Back up one SQLite database per SaaS tenant][saas-backups].

## Setup and integration guides

| Task                                            | Guide                                                                                                                         |
| ----------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Install a server and connect machines           | [Server](litebackup-server.md), [behind your firewall](litebackup-behind-firewall.md), [client runtime](litebackup-client.md) |
| Connect a bucket                                | [Storage providers](sqlite-cloud-backup.md)                                                                                   |
| Monitor the server with Prometheus and Grafana  | [Metrics](litebackup-metrics.md)                                                                                              |
| Back up SQLite continuously                     | [SQLite backup](sqlite-backup.md)                                                                                             |
| Add backups to an app's driver or framework     | [Integrations](sqlite-integrations.md)                                                                                        |
| Back up while the app keeps writing             | [Live SQLite backup and WAL](sqlite-live-backup.md)                                                                           |
| Keep SQLite data across container replacements  | [SQLite in Docker](sqlite-docker.md)                                                                                          |
| Back up tenant databases and offload idle files | [Multitenancy](sqlite-multitenancy.md)                                                                                        |
| Query a local readonly copy on another machine  | [Readonly replicas](https://litebackup.com/sdk-sqlite-replication)                                                            |
| Back up from machines that come and go          | [Autoscaling](https://litebackup.com/sqlite-autoscaling)                                                                      |
| Restore SQLite to an earlier time               | [Point-in-time restore](sqlite-restore.md)                                                                                    |
| Recover records after a delete                  | [Recover deleted SQLite rows](sqlite-deleted-rows.md)                                                                         |
| Back up a list and exit                         | [One-shot jobs](sqlite-backup-script.md)                                                                                      |
| Schedule backups                                | [Cron and Kubernetes CronJob](sqlite-cron-backup.md)                                                                          |
| Run backups as retried activities               | [Temporal](sqlite-temporal.md)                                                                                                |
| Integrate from Go                               | [Go examples](sqlite-go.md)                                                                                                   |
| Integrate from Python                           | [Python guide](../python/README.md)                                                                                           |
| Integrate from Ruby or Rails                    | [Ruby guide](sqlite-ruby.md)                                                                                                  |
| Integrate from PHP, Laravel, or Symfony         | [PHP guide](sqlite-php.md)                                                                                                    |
| Integrate from Rust                             | [Rust guide](sqlite-rust.md)                                                                                                  |
| Look up a method or error                       | [API](sdk-reference.md), [troubleshooting](sqlite-backup-errors.md)                                                           |
| See every SDK's names and types                 | [SDK API](sdk-api.md)                                                                                                         |
| Check the cross-language contract               | [SDK contract](sdk-contract.md)                                                                                               |

TypeScript examples use ESM. Examples importing `node:sqlite` require Node.js
22.13+ (Node 24 is used for the runnable examples); the SDK itself supports
Node 22+. Install your preferred SQLite driver separately if using another.
All database directories must exist and be accessible to the local client.

Use the [API reference](sdk-reference.md) for method names and options, and the
[client guide](litebackup-client.md) for sessions, permissions, and shutdown.

[Direct HTTP API](http-api.md)

[agent-backups]: https://litebackup.com/sqlite-backups-for-ai-agents
[iot-backups]: https://litebackup.com/sqlite-backups-for-iot-devices
[live-backup]: https://litebackup.com/back-up-sqlite-while-your-app-writes
[saas-backups]: https://litebackup.com/sqlite-backups-for-saas
