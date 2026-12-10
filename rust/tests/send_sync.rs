//! What crosses threads: the error, the readiness result, and the failover
//! handle are `Send + Sync`, and the futures a multi-threaded server awaits in
//! a spawned task are `Send`. Each check fails to compile when it breaks.

use litebackup::{Client, Error, Failover, FailoverOptions, SyncOptions, WriterReadiness, WriterReadyOptions};

const fn shared_across_threads<T: Send + Sync>() {}

fn sent_to_a_task<T: Send>(_: T) {}

const _: () = {
    shared_across_threads::<Error>();
    shared_across_threads::<WriterReadiness>();
    shared_across_threads::<Failover>();
};

/// Builds each future without running it.
#[allow(dead_code, reason = "the futures are built to check their bounds, never run")]
fn futures_are_send(client: &Client, failover: &Failover) {
    sent_to_a_task(client.databases().writer_ready("main.sqlite", WriterReadyOptions::default()));
    sent_to_a_task(failover.writer_ready(WriterReadyOptions::default()));
    sent_to_a_task(client.databases().sync("main.sqlite", SyncOptions::default()));
    sent_to_a_task(client.failovers().start("/var/lib/app/main.sqlite", FailoverOptions::default()));
}
