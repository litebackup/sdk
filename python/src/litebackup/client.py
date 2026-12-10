"""Litebackup and AsyncLitebackup: the daemon of one session, over its unix socket."""

from __future__ import annotations

import asyncio
import builtins
import subprocess
import threading
import time
from collections.abc import AsyncGenerator, Callable, Generator, Iterable, Mapping
from datetime import datetime
from types import TracebackType
from typing import TypeVar

from . import _foreground, _pool, _wire, models
from ._async_transport import AsyncTransport
from ._binary import litebackup_binary
from ._credential import API_KEY_ENVIRONMENT, credential_type
from ._failover import AsyncFailover, Failover
from ._launch import launch_daemon, launch_daemon_async, process_environment
from ._paths import session_socket
from ._transport import Answer, SyncTransport
from ._wire import Call, Duration, PathSource
from .enums import Durability, ErrorCode, EventType, Role, WatchMethod, WriteProtection
from .errors import LitebackupError, invalid_argument

Result = TypeVar("Result")
DB = TypeVar("DB")


def _closed_error() -> LitebackupError:
    return LitebackupError(ErrorCode.CLOSED, "the client is closed")


def _connect_timed_out() -> LitebackupError:
    return LitebackupError(ErrorCode.TIMEOUT, "another call was still connecting to the daemon when the call's timeout ran out")


def _pages_end(page_cursor: str | None, read_cursor: str | None) -> bool:
    """Whether a list read its last page: no next cursor, or the cursor it just read again."""
    return not page_cursor or page_cursor == read_cursor


class _Settings:
    """What a client was created with, resolved once."""

    def __init__(
        self,
        *,
        api_key: str | None,
        session: str | None,
        socket_path: str | None,
        binary_path: str | None,
        launch: bool,
        environment: Mapping[str, str] | None,
    ) -> None:
        self.environment = process_environment(environment)
        self.api_key = api_key if api_key is not None else self.environment.get(API_KEY_ENVIRONMENT)
        credential_type(self.api_key)
        if socket_path is not None and not socket_path:
            raise invalid_argument("socket_path needs a path")
        self.explicit_socket = socket_path is not None
        self.binary_path = binary_path
        self.launch = launch
        if socket_path is not None:
            self.session: str | None = session
            self.socket_path = socket_path
        else:
            self.session, self.socket_path = session_socket(session, self.environment)

    def foreground_command(
        self, source: PathSource, *, name: str | None, prefix: str | None, durability: Durability | str, timeout: Duration | None
    ) -> builtins.list[str]:
        choice = _wire.durability_choice(durability, "a backup's durability") or Durability.SERVER
        if self.explicit_socket:
            raise invalid_argument("foreground backup needs a named session and cannot target socket_path")
        binary = litebackup_binary(self.environment, self.binary_path)
        return _foreground.backup_command(
            binary, source, session=self.session, name=name, name_prefix=prefix, durability=str(choice), timeout=timeout
        )

    def foreground_environment(self) -> dict[str, str]:
        environment = dict(self.environment)
        if self.api_key is not None:
            environment[API_KEY_ENVIRONMENT] = self.api_key
        return environment


# The synchronous client.


class Litebackup:
    """Talks to the Litebackup daemon of one session, starting it like the CLI does.

    Calls connect on first use. Use it as a context manager, or call close(), which
    never shuts down the daemon::

        with Litebackup() as litebackup:
            litebackup.backups.start("/var/lib/app/main.sqlite")

    The groups are ``backups``, ``databases``, ``failovers``, ``replicas``, ``events``, and ``session``.
    """

    backups: Backups
    databases: Databases
    failovers: Failovers
    replicas: Replicas
    events: Events
    session: Session

    def __init__(
        self,
        *,
        api_key: str | None = None,
        session: str | None = None,
        socket_path: str | None = None,
        binary_path: str | None = None,
        launch: bool = True,
        environment: Mapping[str, str] | None = None,
    ) -> None:
        """Arguments:

        api_key: the credential the daemon uses when it starts: an API key, or a join token it exchanges once for a
            key of this machine, then @ and the server's address; LITEBACKUP_API_KEY by default. The daemon keeps the
            key it saved unless this holds a different credential, which the launch refuses with
            ErrorCode.DRAIN_REQUIRED while the client holds write locks; a daemon already running keeps its key
            until it restarts. Foreground backups use it too.
        session: the session name; LITEBACKUP_SESSION, then "default".
        socket_path: connect to this socket and never start a daemon.
        binary_path: the litebackup binary that starts the daemon; LITEBACKUP_PATH by default, then the binary
            the wheel bundles, then litebackup on PATH, then ~/.local/bin/litebackup.
        launch: start the session daemon when it is not running.
        environment: the environment for resolving paths and starting the daemon; os.environ by default.
        """
        self._settings = _Settings(
            api_key=api_key, session=session, socket_path=socket_path, binary_path=binary_path, launch=launch, environment=environment
        )
        self._transport = SyncTransport(self._settings.socket_path)
        self._connect_lock = threading.Lock()
        self._connected = False
        self._closed = False
        self._failovers: set[Failover] = set()
        self._jobs_lock = threading.Lock()
        self._jobs: set[subprocess.Popen[str]] = set()
        self._daemon_version = ""
        self.backups = Backups(self)
        self.databases = Databases(self)
        self.failovers = Failovers(self)
        self.replicas = Replicas(self)
        self.events = Events(self)
        self.session = Session(self)

    @property
    def socket_path(self) -> str:
        """The socket of the session's daemon."""
        return self._settings.socket_path

    @property
    def daemon_version(self) -> str:
        """The version of the daemon this client last heard from; empty before the first answer."""
        return self._daemon_version

    def _ensure_open(self) -> None:
        if self._closed:
            raise _closed_error()

    def connect(self) -> None:
        """Connects, starting the daemon when needed; fails with daemon_unsupported for a daemon older than MINIMUM_DAEMON_VERSION."""
        self._connect(launch=self._settings.launch, deadline=None)

    def _connect(self, *, launch: bool, deadline: float | None) -> None:
        """Connects once, starting the daemon when launch is set.

        A deadline, in time.monotonic() seconds, bounds waiting for another thread's connect
        and the connect probe; without one the probe waits CONNECT_PROBE_SECONDS.
        """
        self._ensure_open()
        if deadline is None:
            self._connect_lock.acquire()
        elif not self._connect_lock.acquire(timeout=max(0.0, deadline - time.monotonic())):
            raise _connect_timed_out()
        try:
            if self._connected:
                return
            settings = self._settings
            if launch and not settings.explicit_socket and settings.session:
                launch_daemon(settings.session, settings.socket_path, settings.environment, settings.api_key, settings.binary_path)
            probe_seconds = None if deadline is None else max(0.0, deadline - time.monotonic())
            self._send(_wire.connect_probe(probe_seconds), probe=True)
            self._connected = True
        finally:
            self._connect_lock.release()

    def _send(self, call: Call[Result], *, probe: bool = False) -> Result:
        answer: Answer = self._transport.request(call.method, call.target, call.encoded_body(), call.deadline_seconds)
        self._daemon_version = answer.daemon_version
        # Every answer is checked before it is decoded or reported as a success, so a daemon
        # replaced by an older one after connecting is refused; the request was already sent.
        _wire.check_daemon_version(answer.daemon_version, self._settings.session, sent=not probe)
        return _wire.decode_answer(call, answer.status, answer.body, answer.request_id)

    def _call(self, call: Call[Result]) -> Result:
        self.connect()
        return self._send(call)

    def _remove_failover(self, failover: Failover) -> None:
        self._failovers.discard(failover)

    def close(self) -> None:
        """Stops following failovers, ends running foreground backups, and closes connections.

        The daemon keeps running, and so do its failovers and acquired databases.
        """
        with self._jobs_lock:
            self._closed = True
            jobs = list(self._jobs)
        failovers = list(self._failovers)
        # Closing the transport first ends calls in flight, including the following
        # threads' long-polls and any call a failover callback waits on, so
        # _stop_following() never waits on a callback that waits on this client.
        self._transport.close()
        for failover in failovers:
            failover._stop_following()
        for job in jobs:
            _foreground.stop_job(job)
        for failover in failovers:
            failover._join()

    def __enter__(self) -> Litebackup:
        return self

    def __exit__(self, error_type: type[BaseException] | None, error: BaseException | None, traceback: TracebackType | None) -> None:
        self.close()


class _Group:
    def __init__(self, client: Litebackup) -> None:
        self._client = client


class Backups(_Group):
    """Continuous backup rules and one-shot backup jobs."""

    def start(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        prefix: str | None = None,
        exclude: builtins.list[str] | None = None,
        latency: Duration | None = None,
        offload_durability: Durability = Durability.SERVER,
        watch: WatchMethod | None = None,
        maximum_local_databases: int | None = None,
        offload_rollback_journal: bool = False,
    ) -> models.BackupRule:
        """Saves a continuous backup rule for a file, directory, or glob; returns once the daemon saved it.

        Starting the same path again with the same settings returns the saved rule, so
        call it on every start. Other settings for a saved path raise ``rule_exists`` with
        the saved rule in ``error.rule``.

        ``latency`` is how long a change may wait before the daemon sends it to the server, up
        to a day; the daemon sends at most one version per database per latency period. Unset
        or zero uses the server's backup latency. ``watch`` chooses how changes are noticed.
        ``maximum_local_databases`` offloads the least recently changed idle databases past that
        count once ``offload_durability`` holds them; ``offload_rollback_journal`` lets it offload
        rollback-journal databases too.
        """
        return self._client._call(
            _wire.start_backup(
                path,
                name=name,
                prefix=prefix,
                exclude=exclude,
                latency=latency,
                offload_durability=offload_durability,
                watch=watch,
                maximum_local_databases=maximum_local_databases,
                offload_rollback_journal=offload_rollback_journal,
            )
        )

    def once(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        prefix: str | None = None,
        durability: Durability = Durability.SERVER,
        timeout: Duration | None = None,
    ) -> None:
        """Runs one foreground backup job and returns once it exits, after the chosen durability acknowledged it.

        With a ``timeout``, a job still running 30 seconds after it ran out is killed
        and raises timeout. close() ends a running job, which then raises closed.
        """
        client = self._client
        client._ensure_open()
        settings = client._settings
        command = settings.foreground_command(path, name=name, prefix=prefix, durability=durability, timeout=timeout)
        try:
            process = subprocess.Popen(
                command, env=settings.foreground_environment(), stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True
            )
        except OSError as error:
            raise _foreground.start_failure(command[0], error) from error
        with client._jobs_lock:
            client._jobs.add(process)
            closed = client._closed
        try:
            if closed:
                _foreground.stop_job(process)
            try:
                stderr, timed_out = _foreground.await_job(process, _foreground.job_deadline(timeout))
            except BaseException:
                process.kill()
                process.wait()
                raise
        finally:
            with client._jobs_lock:
                client._jobs.discard(process)
        if timed_out:
            raise _foreground.timed_out_backup()
        if process.returncode != 0:
            if client._closed:
                raise _closed_error()
            raise _foreground.backup_failure(stderr, process.returncode)

    def stop(self, name: str) -> models.StopBackupResult:
        """Stops the single-file backup with this exact remote name on this machine."""
        return self._client._call(_wire.stop_backup(name))

    def stop_rule(self, rule_id: str) -> models.StopBackupResult:
        """Stops a whole rule by its ID, including future matches."""
        return self._client._call(_wire.stop_rule(rule_id))

    def page(self, *, cursor: str | None = None, limit: int = 100) -> models.Page[models.BackupRule]:
        """One page of the rules on this machine; pass its ``next_cursor`` as ``cursor`` to continue."""
        return self._client._call(_wire.rules_page(cursor=cursor, limit=limit))

    def list(self) -> Generator[models.BackupRule, None, None]:
        """Every rule on this machine, reading pages as it goes."""
        cursor: str | None = None
        while True:
            page = self._client._call(_wire.rules_page(cursor=cursor))
            yield from page.items
            if _pages_end(page.next_cursor, cursor):
                return
            cursor = page.next_cursor


class Databases(_Group):
    """Databases on this machine and on the server."""

    def get(self, name: str) -> models.DatabaseStatus:
        """Reads a database's status on this machine."""
        return self._client._call(_wire.database(name))

    def page(self, *, cursor: str | None = None, limit: int = 100) -> models.Page[models.DatabaseStatus]:
        """One page in name order; pass its ``next_cursor`` as ``cursor`` to continue."""
        return self._client._call(_wire.databases_page(cursor=cursor, limit=limit))

    def list(self) -> Generator[models.DatabaseStatus, None, None]:
        """Every database on this machine, reading pages as it goes."""
        cursor: str | None = None
        while True:
            page = self.page(cursor=cursor)
            yield from page.items
            if _pages_end(page.next_cursor, cursor):
                return
            cursor = page.next_cursor

    def versions_page(self, name: str, *, cursor: str | None = None, limit: int | None = None) -> models.Page[models.RestorableVersion]:
        """One page of the versions the server can restore, oldest first; pass its ``next_cursor`` as ``cursor`` to continue."""
        return self._client._call(_wire.versions_page(name, cursor=cursor, limit=limit))

    def versions(
        self, name: str, *, cursor: str | None = None, limit: int | None = None
    ) -> Generator[models.RestorableVersion, None, None]:
        """The versions the server can restore, oldest first, from ``cursor`` (a page's ``next_cursor``) when set.

        At most ``limit`` in all when set.
        """
        _wire.check_versions_limit(limit)
        if limit == 0:
            return
        yielded = 0
        while True:
            page = self._client._call(_wire.versions_page(name, cursor=cursor, limit=_wire.versions_page_limit(limit, yielded)))
            for version in page.items:
                yield version
                yielded += 1
                if limit is not None and yielded >= limit:
                    return
            if _pages_end(page.next_cursor, cursor) or not page.items:
                return
            cursor = page.next_cursor

    def restore(
        self,
        name: str,
        path: PathSource,
        *,
        version: int | None = None,
        time: datetime | str | None = None,
        umask: int | None = None,
    ) -> models.RestoreResult:
        """Writes a version to a new file at ``path`` and checks it. An existing file is never overwritten (file_exists).

        The head unless ``version`` or ``time`` picks another. The file gets 0666 less ``umask``,
        this process's umask when None.
        """
        return self._client._call(_wire.restore(name, path=path, version=version, time=time, umask=umask))

    def revert(self, name: str, *, version: int | None = None, time: datetime | str | None = None) -> models.RevertResult:
        """Rolls a database back under its own name: a past version's content becomes a new head, one past the current head.

        Pass ``version`` or ``time``, one of them; every later version stays restorable. The database must be one
        this machine acquired or backs up, and its file closed (still_open otherwise); a replica or a failover
        standby is refused (invalid_argument), and a file holding writes the server lacks is refused with conflict
        and left untouched. The daemon takes the write lock when it does not hold it and gives it back once the new
        head is synced. When that sync fails for any reason but a lost lock or a refused file, which are final, it
        keeps the lock and syncs again on its own, so release an acquired database afterwards.
        """
        return self._client._call(_wire.revert(name, version=version, time=time))

    def sync(self, name: str, *, durability: Durability = Durability.SERVER, timeout: Duration | None = None) -> models.DatabaseStatus:
        """Backs a database up now, whatever its backup latency; returns once the server acknowledged a capture taken after the call.

        With ``Durability.BUCKET`` it then reads the status until the bucket holds that version too.
        ``timeout`` bounds the whole wait, each status read getting only the time left, and raises
        timeout once it runs out; the daemon may still finish.
        """
        choice = _wire.sync_durability(durability)
        timeout_seconds = _wire.seconds(timeout, "the sync timeout")
        deadline = None if timeout_seconds is None else time.monotonic() + timeout_seconds
        status = self._client._call(_wire.sync(name, deadline_seconds=timeout_seconds))
        if choice is not Durability.BUCKET:
            return status
        target = status.synced_server.version
        while status.synced_bucket.version < target:
            wait = _wire.BUCKET_DURABILITY_POLL_SECONDS
            if deadline is not None:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise _wire.sync_timed_out()
                wait = min(wait, remaining)
            time.sleep(wait)
            status = self._client._call(_wire.database(name, deadline_seconds=_wire.time_left(deadline, time.monotonic())))
        return status

    def offload(self, name: str, *, durability: Durability | None = None) -> models.DatabaseStatus:
        """Removes the local file of a released database once the server holds its last version, or the bucket with bucket durability."""
        return self._client._call(_wire.offload(name, durability=durability))

    def writer(self, name: str) -> models.Writer:
        """Reads which machine writes the database, when its lease runs out, and whether it ran out."""
        return self._client._call(_wire.writer(name))

    def writer_ready(
        self,
        name: str,
        *,
        minimum_lease: Duration | None = None,
        timeout: Duration | None = None,
    ) -> models.WriterReadiness:
        """Whether this machine may take a write to the database now, as the daemon decides; truthy when it may.

        The call's round trip is taken from the daemon's lease, and a ready answer with no more
        than ``minimum_lease`` (5 seconds when None or 0) left is ``lease_short``. ``timeout``
        (0.5 seconds when None or 0) bounds the whole call, connecting included. It never starts
        the daemon.

        Raises:
            LitebackupError: only invalid_argument (a negative ``minimum_lease`` or ``timeout``, or
                the daemon's 400), not_found (a name this machine does not track), and closed. Every
                other failure, such as a daemon that is not running or does not answer in time, is
                not ready with reason ``unavailable`` and the error in ``error``.
        """
        lease, timeout_seconds = _wire.writer_ready_settings(minimum_lease, timeout)
        client = self._client
        started = time.monotonic()
        deadline = started + timeout_seconds
        try:
            client._connect(launch=False, deadline=deadline)
            readiness = client._send(_wire.writer_ready(name, lease, max(0.0, deadline - time.monotonic())))
        except LitebackupError as error:
            return _wire.unavailable_readiness(name, error)
        return _wire.readiness_after_round_trip(readiness, lease, time.monotonic() - started)

    def acquire(
        self,
        name: str,
        *,
        path: PathSource | None = None,
        require_existing: bool = False,
        discard_local: bool = False,
        offload_on_release: bool = False,
        offload_durability: Durability = Durability.SERVER,
        maintenance: bool = False,
        machine_label: str | None = None,
        timeout: Duration | None = None,
        lock_timeout: Duration | None = None,
        umask: int | None = None,
    ) -> models.AcquireResult:
        """Takes the write lock and makes the local file the server's head. A ``pool()`` lease also opens, keeps, and releases it.

        A name that neither the server nor this machine has becomes a new database, an empty file at ``path``;
        ``require_existing`` refuses it with ``not_found`` instead. A local file that diverged from the head
        is refused with ``conflict`` and left untouched; ``discard_local`` replaces it with the head instead,
        discarding its writes the head lacks. While another machine holds the write lock, the daemon asks again
        for up to ``lock_timeout``; without it the acquire fails at once with ``lock_unavailable``.
        ``timeout`` bounds downloading the head. ``maintenance`` checkpoints, and VACUUMs past the freelist
        threshold, on release.
        """
        return self._client._call(
            _wire.acquire(
                name,
                path=path,
                require_existing=require_existing,
                discard_local=discard_local,
                offload_on_release=offload_on_release,
                offload_durability=offload_durability,
                maintenance=maintenance,
                machine_label=machine_label,
                timeout=timeout,
                lock_timeout=lock_timeout,
                umask=umask,
            )
        )

    def try_acquire(
        self,
        name: str,
        *,
        path: PathSource | None = None,
        require_existing: bool = False,
        discard_local: bool = False,
        offload_on_release: bool = False,
        offload_durability: Durability = Durability.SERVER,
        maintenance: bool = False,
        machine_label: str | None = None,
        timeout: Duration | None = None,
        lock_timeout: Duration | None = None,
        umask: int | None = None,
    ) -> models.AcquireResult | None:
        """Acquires as ``acquire`` does, but returns None while another machine holds the lock; every other error raises."""
        try:
            return self.acquire(
                name,
                path=path,
                require_existing=require_existing,
                discard_local=discard_local,
                offload_on_release=offload_on_release,
                offload_durability=offload_durability,
                maintenance=maintenance,
                machine_label=machine_label,
                timeout=timeout,
                lock_timeout=lock_timeout,
                umask=umask,
            )
        except LitebackupError as error:
            if error.is_code(ErrorCode.LOCK_UNAVAILABLE):
                return None
            raise

    def release(
        self, name: str, *, durability: Durability | None = None, offload: bool = False, timeout: Duration | None = None
    ) -> models.ReleaseResult:
        """Syncs a final time and releases the write lock. Close every connection first, or it fails with still_open."""
        return self._client._call(_wire.release(name, durability=durability, offload=offload, timeout=timeout))

    def pool(
        self,
        adapter: _pool.Adapter[DB],
        *,
        idle_close: Duration | None = None,
        idle_release: Duration | None = None,
        cleanup_timeout: Duration | None = None,
        machine_label: str | None = None,
        on_release_error: Callable[[LitebackupError], None] | None = None,
    ) -> _pool.Pool[DB]:
        """A pool that keeps databases open for calls, opened and closed with ``adapter``::

            with litebackup.databases.pool(adapter=sqlite3_adapter()) as pool:
                with pool.lease("agents/42.sqlite", path=path) as db:
                    db.execute("INSERT INTO steps (body) VALUES (?)", (step,))
                    db.commit()

        ``pool.use(name)`` is for a database a backup rule on this machine covers;
        ``pool.lease(name, ...)`` for one that moves between machines, whose write lock
        the pool keeps between leases until another machine asks for it.

        idle_close: closes a rule's database after this long unused, to cap open files; by default
            it stays open, except under a rule with maximum_local_databases, where it closes after
            two minutes so the rule can offload it.
        idle_release: releases a leased database after this long unused; a minute by default, and
            0 keeps the lease until another machine asks for it, ``release``, or ``close``.
        cleanup_timeout: bounds closing and releasing a leased database together; 10 minutes by default.
        machine_label: what other machines see as the writer of leased databases.
        on_release_error: called with each lease_cleanup_failed error of a release the pool started on
            its own; the database stays leased with its file intact, and the pool tries again next time.
            Logged by default.
        """
        return _pool.new_pool(self._client, adapter, idle_close, idle_release, cleanup_timeout, machine_label, on_release_error)


class Replicas(_Group):
    """Live readonly replicas on this machine."""

    def start(
        self,
        name: str,
        path: PathSource | None = None,
        *,
        write_protection: WriteProtection | None = None,
        timeout: Duration | None = None,
    ) -> models.DatabaseStatus:
        """Keeps a live readonly replica at ``path``, or the path this machine uses; returns once its first version is local."""
        return self._client._call(_wire.start_replica(name, path=path, write_protection=write_protection, timeout=timeout))

    def start_prefix(self, prefix: str, directory: PathSource, *, write_protection: WriteProtection | None = None) -> models.PrefixReplica:
        """Replicates current and future databases under a prefix into a directory; downloads run in the background."""
        return self._client._call(_wire.start_prefix_replica(prefix, directory=directory, write_protection=write_protection))

    def list(self) -> models.ReplicaList:
        """The prefix replicas and every replica on this machine, reading every page."""
        pages = [self._client._call(_wire.replicas_page())]
        cursor: str | None = None
        while not _pages_end(pages[-1].next_cursor, cursor):
            cursor = pages[-1].next_cursor
            pages.append(self._client._call(_wire.replicas_page(cursor=cursor)))
        return _wire.joined_replicas(pages)

    def stop(self, name: str) -> None:
        """Stops a replica; its file stays."""
        self._client._call(_wire.stop_replica(name))

    def stop_prefix(self, prefix: str, directory: PathSource) -> None:
        """Stops a prefix replica started with this directory; its files stay."""
        self._client._call(_wire.stop_prefix_replica(prefix, directory=directory))


class Events(_Group):
    """The daemon's event log."""

    def page(
        self, *, after: int | None = None, cursor: str | None = None, limit: int | None = None, wait: Duration | None = None
    ) -> models.Page[models.Event]:
        """One page of events, oldest first; pass its ``next_cursor`` as ``cursor`` to continue.

        ``after`` reads the events after that event ID instead of a cursor; -1 reads none, from where the log ends.
        Passing both, ``after=0`` included, is invalid_argument; an empty cursor is no cursor. Every page has a
        ``next_cursor``, even one without events. ``wait`` long-polls: the daemon answers once there is an event or
        the wait ran out.
        """
        return _wire.event_page(self._client._call(_wire.events_page(after=after, cursor=cursor, wait=wait, limit=limit)))

    def watch(
        self,
        *,
        after: int = 0,
        types: Iterable[EventType] | None = None,
        name: str | None = None,
        wait: Duration | None = None,
        on_error: Callable[[LitebackupError], None] | None = None,
    ) -> Generator[models.Event, None, None]:
        """Yields events after event ID ``after`` (-1 for new events only), oldest first, by long-polling until the caller stops.

        ``types`` and ``name`` keep only events of those types and of that database; the
        cursor still moves past the others. A failed long-poll is reported to ``on_error``
        and retried with backoff from the same cursor; sdk_unsupported, daemon_unsupported,
        closed, cancelled, invalid_argument, and cursor_expired (the cursor is older than the
        oldest event kept; choose a new one) end the watch by raising. An empty ``types`` is
        invalid_argument; leave it out to follow every type.
        """
        matches = _wire.event_filter(types, name)
        wait_seconds = _wire.seconds(wait, "the event wait") or _wire.EVENT_WAIT_SECONDS
        delay = _wire.FIRST_RETRY_SECONDS
        while True:
            try:
                page = self._client._call(_wire.events_page(after=after, wait=wait_seconds))
            except LitebackupError as error:
                if _wire.is_terminal_watch_error(error):
                    raise
                if on_error is not None:
                    on_error(error)
                time.sleep(delay)
                delay = min(delay * 2, _wire.MAXIMUM_RETRY_SECONDS)
                continue
            delay = _wire.FIRST_RETRY_SECONDS
            for event in page.events:
                after = max(after, event.id)
                if matches(event):
                    yield event
            after = max(after, page.next_event_id)


class Session(_Group):
    """The session and its daemon."""

    def summary(self) -> models.StatusSummary:
        """Counts of all tracked databases by state."""
        return self._client._call(_wire.summary())

    def status(self, *, cursor: str | None = None, limit: int = 100) -> models.Status:
        """The session, its daemon, and a page of its databases; pass ``next_cursor`` as ``cursor`` for the next page."""
        return self._client._call(_wire.status(cursor=cursor, limit=limit))

    def shutdown(self, *, durability: Durability | None = None, timeout: Duration | None = None) -> models.ShutdownResult:
        """Final-syncs every database, releases every write lock, and stops the daemon.

        A backup another machine writes holds no lock and stays waiting. Each database
        it could not sync or release is in failures, with its code, and keeps any write lock it holds;
        the session and the daemon then stay. An empty failures is the only complete
        shutdown. close() never does this.
        """
        return self._client._call(_wire.shutdown(durability=durability, timeout=timeout))


class Failovers(_Group):
    """Databases run on several machines, one writer at a time."""

    def start(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        timeout: Duration | None = None,
        discard_local: bool = False,
        on_role_change: Callable[[Role], None] | None = None,
        on_denied: Callable[[str], None] | None = None,
        on_error: Callable[[Exception], None] | None = None,
    ) -> Failover:
        """Runs the database at ``path``, the same on every machine; returns once this machine is the origin or holds a replica.

        ``on_role_change`` is called once with the role the start answered, then with every change:
        ``Role.ORIGIN``, ``Role.REPLICA``, or ``Role.UNKNOWN`` when the daemon stops answering; once it
        answers again, the role is read and reported. ``is_origin`` is False while the role is unknown.
        ``on_denied`` is called with the daemon's message when it refused this machine's file and the
        failover stays conflicted there, leaving the file as it is: a file that differs from the server head when
        this machine starts as the origin, or one holding writes the new origin never saw when this
        machine lost the origin role. The database's state is conflicted, and the role is unknown, except for a
        refusal older than the last role read after the daemon answered again, which leaves the role that read gave.
        A file at the path that differs from the server head, and is not a clean copy of the version this machine
        last synced, is refused with ``conflict`` and left untouched; ``discard_local`` replaces it with the head.
        ``on_error`` is called with each failed read of the daemon, a ``LitebackupError``, and with any exception
        another callback raises; a callback that raises never stops following, and one ``on_error`` raises is dropped.
        """
        client = self._client
        call = _wire.start_failover(path, name=name, timeout=timeout, discard_local=discard_local)
        end = client._call(_wire.events_page(after=-1))
        status = client._call(call)
        client._ensure_open()
        failover = Failover(client, status, end.next_event_id, on_role_change=on_role_change, on_denied=on_denied, on_error=on_error)
        client._failovers.add(failover)
        return failover


# The asynchronous client.


class AsyncLitebackup:
    """The asyncio client: the same groups as Litebackup, awaited.

    Cancelling a task stops its local wait; the daemon may still finish the operation.
    asyncio.CancelledError propagates unchanged::

        async with AsyncLitebackup() as litebackup:
            await litebackup.backups.start("/var/lib/app/main.sqlite")
    """

    backups: AsyncBackups
    databases: AsyncDatabases
    failovers: AsyncFailovers
    replicas: AsyncReplicas
    events: AsyncEvents
    session: AsyncSession

    def __init__(
        self,
        *,
        api_key: str | None = None,
        session: str | None = None,
        socket_path: str | None = None,
        binary_path: str | None = None,
        launch: bool = True,
        environment: Mapping[str, str] | None = None,
    ) -> None:
        """Arguments are those of Litebackup."""
        self._settings = _Settings(
            api_key=api_key, session=session, socket_path=socket_path, binary_path=binary_path, launch=launch, environment=environment
        )
        self._transport = AsyncTransport(self._settings.socket_path)
        self._connect_lock: asyncio.Lock | None = None
        self._connected = False
        self._closed = False
        self._failovers: set[AsyncFailover] = set()
        self._jobs: set[asyncio.subprocess.Process] = set()
        self._daemon_version = ""
        self.backups = AsyncBackups(self)
        self.databases = AsyncDatabases(self)
        self.failovers = AsyncFailovers(self)
        self.replicas = AsyncReplicas(self)
        self.events = AsyncEvents(self)
        self.session = AsyncSession(self)

    @property
    def socket_path(self) -> str:
        """The socket of the session's daemon."""
        return self._settings.socket_path

    @property
    def daemon_version(self) -> str:
        """The version of the daemon this client last heard from; empty before the first answer."""
        return self._daemon_version

    def _ensure_open(self) -> None:
        if self._closed:
            raise _closed_error()

    async def connect(self) -> None:
        """Connects, starting the daemon when needed; fails with daemon_unsupported for a daemon older than MINIMUM_DAEMON_VERSION."""
        await self._connect(launch=self._settings.launch)

    async def _connect(self, *, launch: bool) -> None:
        """Connects once, starting the daemon when launch is set; the probe waits CONNECT_PROBE_SECONDS."""
        self._ensure_open()
        if self._connect_lock is None:
            self._connect_lock = asyncio.Lock()
        async with self._connect_lock:
            if self._connected:
                return
            settings = self._settings
            if launch and not settings.explicit_socket and settings.session:
                await launch_daemon_async(
                    settings.session, settings.socket_path, settings.environment, settings.api_key, settings.binary_path
                )
            await self._send(_wire.connect_probe(), probe=True)
            self._connected = True

    async def _send(self, call: Call[Result], *, probe: bool = False) -> Result:
        answer = await self._transport.request(call.method, call.target, call.encoded_body(), call.deadline_seconds)
        self._daemon_version = answer.daemon_version
        # Every answer is checked before it is decoded or reported as a success, so a daemon
        # replaced by an older one after connecting is refused; the request was already sent.
        _wire.check_daemon_version(answer.daemon_version, self._settings.session, sent=not probe)
        return _wire.decode_answer(call, answer.status, answer.body, answer.request_id)

    async def _call(self, call: Call[Result]) -> Result:
        await self.connect()
        return await self._send(call)

    def _remove_failover(self, failover: AsyncFailover) -> None:
        self._failovers.discard(failover)

    async def close(self) -> None:
        """Stops following failovers, ends running foreground backups, and closes connections. The daemon keeps running."""
        self._closed = True
        # Every step runs even when the caller is cancelled meanwhile, so no
        # failover keeps following; the cancellation is raised at the end.
        cancellation: asyncio.CancelledError | None = None
        for failover in list(self._failovers):
            try:
                await failover._stop_following()
            except asyncio.CancelledError as error:
                cancellation = cancellation or error
        try:
            await asyncio.gather(*(_foreground.stop_job_async(job) for job in list(self._jobs)))
        except asyncio.CancelledError as error:
            cancellation = cancellation or error
        try:
            await self._transport.close()
        except asyncio.CancelledError as error:
            cancellation = cancellation or error
        if cancellation is not None:
            raise cancellation

    async def __aenter__(self) -> AsyncLitebackup:
        return self

    async def __aexit__(self, error_type: type[BaseException] | None, error: BaseException | None, traceback: TracebackType | None) -> None:
        await self.close()


class _AsyncGroup:
    def __init__(self, client: AsyncLitebackup) -> None:
        self._client = client


class AsyncBackups(_AsyncGroup):
    """Continuous backup rules and one-shot backup jobs."""

    async def start(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        prefix: str | None = None,
        exclude: builtins.list[str] | None = None,
        latency: Duration | None = None,
        offload_durability: Durability = Durability.SERVER,
        watch: WatchMethod | None = None,
        maximum_local_databases: int | None = None,
        offload_rollback_journal: bool = False,
    ) -> models.BackupRule:
        """Saves a continuous backup rule; see Backups.start: idempotent for the same settings, ``rule_exists`` for others."""
        return await self._client._call(
            _wire.start_backup(
                path,
                name=name,
                prefix=prefix,
                exclude=exclude,
                latency=latency,
                offload_durability=offload_durability,
                watch=watch,
                maximum_local_databases=maximum_local_databases,
                offload_rollback_journal=offload_rollback_journal,
            )
        )

    async def once(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        prefix: str | None = None,
        durability: Durability = Durability.SERVER,
        timeout: Duration | None = None,
    ) -> None:
        """Runs one foreground backup job; cancelling the task stops the job with SIGTERM, then SIGKILL after 15 seconds.

        With a ``timeout``, a job still running 30 seconds after it ran out is stopped
        the same way and raises timeout. close() ends a running job, which then raises closed.
        """
        client = self._client
        client._ensure_open()
        settings = client._settings
        command = settings.foreground_command(path, name=name, prefix=prefix, durability=durability, timeout=timeout)
        try:
            process = await asyncio.create_subprocess_exec(
                *command, env=settings.foreground_environment(), stdout=asyncio.subprocess.DEVNULL, stderr=asyncio.subprocess.PIPE
            )
        except OSError as error:
            raise _foreground.start_failure(command[0], error) from error
        client._jobs.add(process)
        try:
            if client._closed:
                # close() ran while the job started and may have missed it: stop it at once.
                await asyncio.shield(_foreground.await_job_async(process, 0))
                raise _closed_error()
            stderr, timed_out = await _foreground.await_job_async(process, _foreground.job_deadline(timeout))
        finally:
            client._jobs.discard(process)
        if timed_out:
            raise _foreground.timed_out_backup()
        if process.returncode != 0:
            if client._closed:
                raise _closed_error()
            raise _foreground.backup_failure(stderr.decode("utf-8", "replace"), process.returncode or 1)

    async def stop(self, name: str) -> models.StopBackupResult:
        """Stops the single-file backup with this exact remote name on this machine."""
        return await self._client._call(_wire.stop_backup(name))

    async def stop_rule(self, rule_id: str) -> models.StopBackupResult:
        """Stops a whole rule by its ID, including future matches."""
        return await self._client._call(_wire.stop_rule(rule_id))

    async def page(self, *, cursor: str | None = None, limit: int = 100) -> models.Page[models.BackupRule]:
        """One page of the rules on this machine; pass its ``next_cursor`` as ``cursor`` to continue."""
        return await self._client._call(_wire.rules_page(cursor=cursor, limit=limit))

    async def list(self) -> AsyncGenerator[models.BackupRule, None]:
        """Every rule on this machine, reading pages as it goes: ``async for rule in litebackup.backups.list()``."""
        cursor: str | None = None
        while True:
            page = await self._client._call(_wire.rules_page(cursor=cursor))
            for rule in page.items:
                yield rule
            if _pages_end(page.next_cursor, cursor):
                return
            cursor = page.next_cursor


class AsyncDatabases(_AsyncGroup):
    """Databases on this machine and on the server."""

    async def get(self, name: str) -> models.DatabaseStatus:
        """Reads a database's status on this machine."""
        return await self._client._call(_wire.database(name))

    async def page(self, *, cursor: str | None = None, limit: int = 100) -> models.Page[models.DatabaseStatus]:
        """One page in name order; pass its ``next_cursor`` as ``cursor`` to continue."""
        return await self._client._call(_wire.databases_page(cursor=cursor, limit=limit))

    async def list(self) -> AsyncGenerator[models.DatabaseStatus, None]:
        """Every database on this machine, reading pages as it goes: ``async for database in litebackup.databases.list()``."""
        cursor: str | None = None
        while True:
            page = await self.page(cursor=cursor)
            for database in page.items:
                yield database
            if _pages_end(page.next_cursor, cursor):
                return
            cursor = page.next_cursor

    async def versions_page(
        self, name: str, *, cursor: str | None = None, limit: int | None = None
    ) -> models.Page[models.RestorableVersion]:
        """One page of the versions the server can restore, oldest first; pass its ``next_cursor`` as ``cursor`` to continue."""
        return await self._client._call(_wire.versions_page(name, cursor=cursor, limit=limit))

    async def versions(
        self, name: str, *, cursor: str | None = None, limit: int | None = None
    ) -> AsyncGenerator[models.RestorableVersion, None]:
        """The versions the server can restore, oldest first, from ``cursor`` (a page's ``next_cursor``) when set.

        At most ``limit`` in all when set.
        """
        _wire.check_versions_limit(limit)
        if limit == 0:
            return
        yielded = 0
        while True:
            page = await self._client._call(_wire.versions_page(name, cursor=cursor, limit=_wire.versions_page_limit(limit, yielded)))
            for version in page.items:
                yield version
                yielded += 1
                if limit is not None and yielded >= limit:
                    return
            if _pages_end(page.next_cursor, cursor) or not page.items:
                return
            cursor = page.next_cursor

    async def restore(
        self,
        name: str,
        path: PathSource,
        *,
        version: int | None = None,
        time: datetime | str | None = None,
        umask: int | None = None,
    ) -> models.RestoreResult:
        """Writes a version to a new file at ``path`` and checks it; see Databases.restore."""
        return await self._client._call(_wire.restore(name, path=path, version=version, time=time, umask=umask))

    async def revert(self, name: str, *, version: int | None = None, time: datetime | str | None = None) -> models.RevertResult:
        """Rolls a database back under its own name; see Databases.revert."""
        return await self._client._call(_wire.revert(name, version=version, time=time))

    async def sync(
        self, name: str, *, durability: Durability = Durability.SERVER, timeout: Duration | None = None
    ) -> models.DatabaseStatus:
        """Backs a database up now and returns once the server, or with bucket durability the bucket too, holds it; see Databases.sync."""
        choice = _wire.sync_durability(durability)
        timeout_seconds = _wire.seconds(timeout, "the sync timeout")
        loop = asyncio.get_running_loop()
        deadline = None if timeout_seconds is None else loop.time() + timeout_seconds
        status = await self._client._call(_wire.sync(name, deadline_seconds=timeout_seconds))
        if choice is not Durability.BUCKET:
            return status
        target = status.synced_server.version
        while status.synced_bucket.version < target:
            wait = _wire.BUCKET_DURABILITY_POLL_SECONDS
            if deadline is not None:
                remaining = deadline - loop.time()
                if remaining <= 0:
                    raise _wire.sync_timed_out()
                wait = min(wait, remaining)
            await asyncio.sleep(wait)
            status = await self._client._call(_wire.database(name, deadline_seconds=_wire.time_left(deadline, loop.time())))
        return status

    async def offload(self, name: str, *, durability: Durability | None = None) -> models.DatabaseStatus:
        """Removes the local file of a released database once the server holds its last version, or the bucket with bucket durability."""
        return await self._client._call(_wire.offload(name, durability=durability))

    async def writer(self, name: str) -> models.Writer:
        """Reads which machine writes the database, when its lease runs out, and whether it ran out."""
        return await self._client._call(_wire.writer(name))

    async def writer_ready(
        self,
        name: str,
        *,
        minimum_lease: Duration | None = None,
        timeout: Duration | None = None,
    ) -> models.WriterReadiness:
        """Whether this machine may take a write to the database now; see Databases.writer_ready.

        Cancelling the task raises asyncio.CancelledError, as asyncio code expects.
        """
        lease, timeout_seconds = _wire.writer_ready_settings(minimum_lease, timeout)
        client = self._client
        started = time.monotonic()
        try:
            async with asyncio.timeout(timeout_seconds):
                await client._connect(launch=False)
                remaining = max(0.0, started + timeout_seconds - time.monotonic())
                readiness = await client._send(_wire.writer_ready(name, lease, remaining))
        except TimeoutError as error:
            timed_out = _wire.readiness_timed_out()
            timed_out.__cause__ = error
            return _wire.unavailable_readiness(name, timed_out)
        except LitebackupError as error:
            return _wire.unavailable_readiness(name, error)
        return _wire.readiness_after_round_trip(readiness, lease, time.monotonic() - started)

    async def acquire(
        self,
        name: str,
        *,
        path: PathSource | None = None,
        require_existing: bool = False,
        discard_local: bool = False,
        offload_on_release: bool = False,
        offload_durability: Durability = Durability.SERVER,
        maintenance: bool = False,
        machine_label: str | None = None,
        timeout: Duration | None = None,
        lock_timeout: Duration | None = None,
        umask: int | None = None,
    ) -> models.AcquireResult:
        """Takes the write lock and makes the local file the server's head; see Databases.acquire."""
        return await self._client._call(
            _wire.acquire(
                name,
                path=path,
                require_existing=require_existing,
                discard_local=discard_local,
                offload_on_release=offload_on_release,
                offload_durability=offload_durability,
                maintenance=maintenance,
                machine_label=machine_label,
                timeout=timeout,
                lock_timeout=lock_timeout,
                umask=umask,
            )
        )

    async def try_acquire(
        self,
        name: str,
        *,
        path: PathSource | None = None,
        require_existing: bool = False,
        discard_local: bool = False,
        offload_on_release: bool = False,
        offload_durability: Durability = Durability.SERVER,
        maintenance: bool = False,
        machine_label: str | None = None,
        timeout: Duration | None = None,
        lock_timeout: Duration | None = None,
        umask: int | None = None,
    ) -> models.AcquireResult | None:
        """Acquires as ``acquire`` does, but returns None while another machine holds the lock; every other error raises."""
        try:
            return await self.acquire(
                name,
                path=path,
                require_existing=require_existing,
                discard_local=discard_local,
                offload_on_release=offload_on_release,
                offload_durability=offload_durability,
                maintenance=maintenance,
                machine_label=machine_label,
                timeout=timeout,
                lock_timeout=lock_timeout,
                umask=umask,
            )
        except LitebackupError as error:
            if error.is_code(ErrorCode.LOCK_UNAVAILABLE):
                return None
            raise

    async def release(
        self, name: str, *, durability: Durability | None = None, offload: bool = False, timeout: Duration | None = None
    ) -> models.ReleaseResult:
        """Syncs a final time and releases the write lock; see Databases.release."""
        return await self._client._call(_wire.release(name, durability=durability, offload=offload, timeout=timeout))

    def pool(
        self,
        adapter: _pool.AsyncAdapter[DB],
        *,
        idle_close: Duration | None = None,
        idle_release: Duration | None = None,
        cleanup_timeout: Duration | None = None,
        machine_label: str | None = None,
        on_release_error: Callable[[LitebackupError], None] | None = None,
    ) -> _pool.AsyncPool[DB]:
        """A pool whose leases and uses are async context managers; see Databases.pool."""
        return _pool.new_async_pool(self._client, adapter, idle_close, idle_release, cleanup_timeout, machine_label, on_release_error)


class AsyncReplicas(_AsyncGroup):
    """Live readonly replicas on this machine."""

    async def start(
        self,
        name: str,
        path: PathSource | None = None,
        *,
        write_protection: WriteProtection | None = None,
        timeout: Duration | None = None,
    ) -> models.DatabaseStatus:
        """Keeps a live readonly replica and returns once its first version is local; see Replicas.start."""
        return await self._client._call(_wire.start_replica(name, path=path, write_protection=write_protection, timeout=timeout))

    async def start_prefix(
        self, prefix: str, directory: PathSource, *, write_protection: WriteProtection | None = None
    ) -> models.PrefixReplica:
        """Replicates current and future databases under a prefix into a directory; downloads run in the background."""
        return await self._client._call(_wire.start_prefix_replica(prefix, directory=directory, write_protection=write_protection))

    async def list(self) -> models.ReplicaList:
        """The prefix replicas and every replica on this machine, reading every page."""
        pages = [await self._client._call(_wire.replicas_page())]
        cursor: str | None = None
        while not _pages_end(pages[-1].next_cursor, cursor):
            cursor = pages[-1].next_cursor
            pages.append(await self._client._call(_wire.replicas_page(cursor=cursor)))
        return _wire.joined_replicas(pages)

    async def stop(self, name: str) -> None:
        """Stops a replica; its file stays."""
        await self._client._call(_wire.stop_replica(name))

    async def stop_prefix(self, prefix: str, directory: PathSource) -> None:
        """Stops a prefix replica started with this directory; its files stay."""
        await self._client._call(_wire.stop_prefix_replica(prefix, directory=directory))


class AsyncEvents(_AsyncGroup):
    """The daemon's event log."""

    async def page(
        self, *, after: int | None = None, cursor: str | None = None, limit: int | None = None, wait: Duration | None = None
    ) -> models.Page[models.Event]:
        """One page of events, oldest first; see Events.page."""
        return _wire.event_page(await self._client._call(_wire.events_page(after=after, cursor=cursor, wait=wait, limit=limit)))

    async def watch(
        self,
        *,
        after: int = 0,
        types: Iterable[EventType] | None = None,
        name: str | None = None,
        wait: Duration | None = None,
        on_error: Callable[[LitebackupError], None] | None = None,
    ) -> AsyncGenerator[models.Event, None]:
        """Yields events by long-polling until the caller stops iterating or cancels; see Events.watch."""
        matches = _wire.event_filter(types, name)
        wait_seconds = _wire.seconds(wait, "the event wait") or _wire.EVENT_WAIT_SECONDS
        delay = _wire.FIRST_RETRY_SECONDS
        while True:
            try:
                page = await self._client._call(_wire.events_page(after=after, wait=wait_seconds))
            except LitebackupError as error:
                if _wire.is_terminal_watch_error(error):
                    raise
                if on_error is not None:
                    on_error(error)
                await asyncio.sleep(delay)
                delay = min(delay * 2, _wire.MAXIMUM_RETRY_SECONDS)
                continue
            delay = _wire.FIRST_RETRY_SECONDS
            for event in page.events:
                after = max(after, event.id)
                if matches(event):
                    yield event
            after = max(after, page.next_event_id)


class AsyncSession(_AsyncGroup):
    """The session and its daemon."""

    async def summary(self) -> models.StatusSummary:
        """Counts of all tracked databases by state."""
        return await self._client._call(_wire.summary())

    async def status(self, *, cursor: str | None = None, limit: int = 100) -> models.Status:
        """The session, its daemon, and a page of its databases; see Session.status."""
        return await self._client._call(_wire.status(cursor=cursor, limit=limit))

    async def shutdown(self, *, durability: Durability | None = None, timeout: Duration | None = None) -> models.ShutdownResult:
        """Final-syncs every database, releases every write lock, and stops the daemon; see Session.shutdown."""
        return await self._client._call(_wire.shutdown(durability=durability, timeout=timeout))


class AsyncFailovers(_AsyncGroup):
    """Databases run on several machines, one writer at a time."""

    async def start(
        self,
        path: PathSource,
        *,
        name: str | None = None,
        timeout: Duration | None = None,
        discard_local: bool = False,
        on_role_change: Callable[[Role], None] | None = None,
        on_denied: Callable[[str], None] | None = None,
        on_error: Callable[[Exception], None] | None = None,
    ) -> AsyncFailover:
        """Runs the database at ``path`` on this machine, followed by an asyncio task; see Failovers.start."""
        client = self._client
        call = _wire.start_failover(path, name=name, timeout=timeout, discard_local=discard_local)
        end = await client._call(_wire.events_page(after=-1))
        status = await client._call(call)
        client._ensure_open()
        failover = AsyncFailover(client, status, end.next_event_id, on_role_change=on_role_change, on_denied=on_denied, on_error=on_error)
        client._failovers.add(failover)
        return failover


__all__ = [
    "AsyncBackups",
    "AsyncDatabases",
    "AsyncEvents",
    "AsyncFailovers",
    "AsyncLitebackup",
    "AsyncReplicas",
    "AsyncSession",
    "Backups",
    "Databases",
    "Events",
    "Failovers",
    "Litebackup",
    "Replicas",
    "Session",
]
