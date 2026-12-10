"""A Django app that registers continuous backups of SQLite databases on startup, and can acquire and drain.

Add it to INSTALLED_APPS and name the databases to back up::

    INSTALLED_APPS = [..., "litebackup.integrations.django"]
    LITEBACKUP = {
        "databases": {"default": {}},              # or {"default": {"name": "app/main.sqlite"}}
    }

Each database is registered in AppConfig.ready() with ``backups.start()``. Before
the first migrate, when NAME does not exist yet, the app creates the empty file
SQLite would create on first connect. ``backups.start()``
returns the saved rule when the same settings were registered before, so every
process start may call it. Keys of each entry are backups.start's: ``name``,
``prefix``, ``exclude``, ``maximum_local_databases``, ``offload_durability``, and ``offload_rollback_journal``.
Other top-level keys: ``api_key``,
``session``, ``socket_path``, and ``binary_path`` for the client, ``enabled``
(true unless set; turn it off for tests and image builds), and:

- ``acquire``: databases to acquire in ready(), before Django opens a connection,
  in order: a dict of name to path, or ``(name, path)`` pairs. Each waits up to five
  minutes for a lock a stopped predecessor holds; a refused acquire raises the
  daemon's LitebackupError, failing startup. A database in ``acquire`` must not
  also be in ``databases``: an acquire answered without the write lock, as for
  a file a backup rule tracks, raises ``invalid_argument``.
- ``drain_on_shutdown`` (false unless set): closes Django's connections, then calls
  ``session.shutdown()``, from atexit when the process exits after the server stopped. A
  SIGTERM with the default disposition becomes ``SystemExit(143)`` so atexit runs; a
  server's own SIGTERM handler is left in place. Every process that sets Django up
  drains at exit, management commands included, and a drain stops the session's
  daemon, which other processes may share; set it only for the serving process.
  Under ``litebackup run``, run's own drain after it is harmless; with
  ``--drain-durability bucket`` leave it off, as this drain waits only for the server.

Without ``drain_on_shutdown`` the app never shuts down the daemon. Needs the
``litebackup[django]`` extra.
"""
