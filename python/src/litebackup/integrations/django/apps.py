"""The AppConfig of ``litebackup.integrations.django``."""

from __future__ import annotations

import atexit
import contextlib
import os
import signal
import threading
from types import FrameType
from typing import Any

from django.apps import AppConfig
from django.conf import settings
from django.core import exceptions
from django.db import connections
from django.db.backends.sqlite3.creation import DatabaseCreation

from ...client import Litebackup
from ...errors import LitebackupError
from .._sqlite_uri import file_from_uri, plain_file
from .._startup import acquire_databases, acquire_pairs, drain

_CLIENT_KEYS = ("api_key", "session", "socket_path", "binary_path")
_START_KEYS = ("name", "prefix", "exclude", "maximum_local_databases", "offload_durability", "offload_rollback_journal")


def sqlite_file(alias: str) -> str:
    """The file a configured SQLite database opens, refusing in-memory and test databases."""
    connection = connections[alias]
    if connection.vendor != "sqlite":
        raise exceptions.ImproperlyConfigured(
            f"LITEBACKUP databases: {alias!r} uses the {connection.vendor} backend; only SQLite files are backed up"
        )
    name = connection.settings_dict["NAME"]
    filename = os.fspath(name) if name is not None else ""
    test_name = (connection.settings_dict.get("TEST") or {}).get("NAME")
    if DatabaseCreation.is_in_memory_db(filename) or (test_name and os.fspath(test_name) == filename):
        raise exceptions.ImproperlyConfigured(
            f"LITEBACKUP databases: {alias!r} is an in-memory or test database, which has no file to back up"
        )
    try:
        # Django's SQLite backend opens NAME with uri=True.
        path = file_from_uri(filename) if filename.startswith("file:") else plain_file(filename)
    except LitebackupError as error:
        raise exceptions.ImproperlyConfigured(f"LITEBACKUP databases: {alias!r}: {error.message}") from error
    if not os.path.isdir(os.path.dirname(path)):
        raise exceptions.ImproperlyConfigured(f"LITEBACKUP databases: {alias!r}: the directory of {path} does not exist")
    # Before the first migrate there is no file yet. An empty file is the empty
    # database SQLite would create on first connect, and the daemon backs it up
    # from its first write.
    with contextlib.suppress(FileExistsError):
        os.close(os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o644))
    return path


class LitebackupConfig(AppConfig):
    name = "litebackup.integrations.django"
    label = "litebackup"
    verbose_name = "Litebackup"

    def ready(self) -> None:
        configuration: dict[str, Any] = getattr(settings, "LITEBACKUP", {})
        if not configuration.get("enabled", True):
            return
        unknown = set(configuration) - {"databases", "enabled", "acquire", "drain_on_shutdown", *_CLIENT_KEYS}
        if unknown:
            raise exceptions.ImproperlyConfigured(f"LITEBACKUP has unknown keys: {', '.join(sorted(unknown))}")
        try:
            acquire = acquire_pairs(configuration.get("acquire"))
        except LitebackupError as error:
            raise exceptions.ImproperlyConfigured(f"LITEBACKUP {error.message}") from error
        drain_on_shutdown = bool(configuration.get("drain_on_shutdown", False))
        databases: dict[str, dict[str, Any]] = configuration.get("databases") or {}
        if not databases and not acquire and not drain_on_shutdown:
            return
        registrations = []
        for alias, options in databases.items():
            if alias not in settings.DATABASES:
                raise exceptions.ImproperlyConfigured(f"LITEBACKUP databases: {alias!r} is not in DATABASES")
            extra = set(options) - set(_START_KEYS)
            if extra:
                raise exceptions.ImproperlyConfigured(f"LITEBACKUP databases: {alias!r} has unknown keys: {', '.join(sorted(extra))}")
            registrations.append((sqlite_file(alias), options))
        client_args = {key: configuration[key] for key in _CLIENT_KEYS if key in configuration}
        if drain_on_shutdown:
            # Before acquiring, so the databases a failed startup did acquire are drained at exit too.
            drain_on_exit(client_args)
        with Litebackup(**client_args) as litebackup:
            # Django opens its databases on first use, after ready().
            acquire_databases(litebackup, acquire)
            for path, options in registrations:
                try:
                    litebackup.backups.start(path, **options)
                except LitebackupError as error:
                    raise exceptions.ImproperlyConfigured(f"registering the backup of {path} failed: {error}") from error


def drain_on_exit(client_args: dict[str, Any]) -> None:
    """Drains the session when this process exits normally, and makes SIGTERM such an exit.

    The drain runs from atexit, after the server returned, closing Django's
    connections first, and only in the process that registered it, not in
    a child forked from it. A SIGTERM handler already installed, such as a server's
    graceful shutdown, is left in place: the process exits once that server has
    stopped serving, and atexit drains then. Under the default disposition,
    which would kill the process without atexit, SIGTERM raises ``SystemExit(143)``
    in the main thread instead; an ignored SIGTERM stays ignored. A server that
    installs its own handler after ready() replaces this one, and its exit still
    runs atexit. A drain that names failures raises ``unavailable`` from atexit,
    which Python prints; the process still exits.
    """
    registering_pid = os.getpid()

    def drain_once() -> None:
        if os.getpid() != registering_pid:
            return
        # A connection still open would make the drain fail with still_open.
        connections.close_all()
        with Litebackup(**client_args) as litebackup:
            drain(litebackup)

    atexit.register(drain_once)
    if threading.current_thread() is not threading.main_thread():
        return
    previous = signal.getsignal(signal.SIGTERM)
    if previous is not signal.SIG_DFL:
        return

    def exit_on_sigterm(signum: int, frame: FrameType | None) -> None:
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, exit_on_sigterm)
