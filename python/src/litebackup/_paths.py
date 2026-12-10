"""Session names and sockets, resolved exactly as the litebackup command does."""

from __future__ import annotations

import json
import os
import re
import stat
import tempfile
from collections.abc import Mapping

from .errors import invalid_argument

DEFAULT_SESSION = "default"
SYSTEM_CONFIGURATION_PATH = "/etc/litebackup/client.json"
"""Records a ``litebackup install service`` install; root and the service's user use its socket."""
_SERVICE_FORMAT = 1
"""The newest service configuration format this SDK reads; Litebackup 2.0.0 wrote the first, 1.

It is the service records' own number, not the daemon's state format, and rises only when these records change.
"""
_SESSION_PATTERN = re.compile(r"[a-z0-9][a-z0-9._-]*")


def _runtime_directory(path: str) -> tuple[str, int | None] | None:
    """The runtime directory and uid a service configuration file names, or None when there is none.

    A file of a format before Litebackup 2.0.0's or newer than this SDK reads is refused,
    so a caller never reaches another socket.
    """
    try:
        with open(path, encoding="utf-8") as file:
            configuration = json.load(file)
    except (FileNotFoundError, NotADirectoryError):
        return None
    except ValueError:
        configuration = None
    except OSError as error:
        raise invalid_argument(f"reading {path} failed: {error}") from error
    if not isinstance(configuration, dict):
        configuration = {}
    not_service = f"{path} is not a Litebackup 2.0.0 service configuration; start a fresh installation of Litebackup 2.0.0"
    # The format is checked first: a newer one may change every other field.
    service_format = configuration.get("format")
    if type(service_format) is not int or service_format < 1:
        raise invalid_argument(not_service)
    if service_format > _SERVICE_FORMAT:
        raise invalid_argument(
            f"{path} has service format {service_format}, newer than this SDK reads ({_SERVICE_FORMAT}); upgrade the SDK"
        )
    directory = configuration.get("runtime_directory")
    if not isinstance(directory, str) or not directory:
        raise invalid_argument(not_service)
    uid = configuration.get("uid")
    return directory, uid if isinstance(uid, int) else None


def session_socket(
    session: str | None, environment: Mapping[str, str], system_configuration: str = SYSTEM_CONFIGURATION_PATH
) -> tuple[str, str]:
    """Returns the session name and its socket path.

    Where ``litebackup install service`` ran as root, root and the service's user use
    the service's socket; where a user installed a service of their own, that user
    uses the directory it recorded. Everyone else uses
    $XDG_RUNTIME_DIR/litebackup/<session>/client.sock, or a per-user directory under
    the temporary directory, which must be this user's alone.
    """
    name = session or environment.get("LITEBACKUP_SESSION") or DEFAULT_SESSION
    if not _SESSION_PATTERN.fullmatch(name):
        raise invalid_argument(f"session names use [a-z0-9._-] and start with a letter or digit, got {name!r}")
    uid = os.getuid()
    system = _runtime_directory(system_configuration)
    if system is not None and (uid == 0 or uid == system[1]):
        return name, os.path.join(system[0], name, "client.sock")
    home = environment.get("HOME") or os.path.expanduser("~")
    # A relative HOME is refused, as the litebackup command refuses it.
    if not os.path.isabs(home):
        raise invalid_argument(
            f"no home directory to keep Litebackup's files in (HOME is {json.dumps(home)}); set HOME to an absolute directory"
        )
    user = _runtime_directory(os.path.join(home, ".config", "litebackup", "service.json"))
    if user is not None:
        return name, os.path.join(user[0], name, "client.sock")
    # A relative XDG_RUNTIME_DIR is ignored, as the litebackup command does.
    runtime_root = environment.get("XDG_RUNTIME_DIR")
    if not runtime_root or not os.path.isabs(runtime_root):
        temporary = environment.get("TMPDIR") or tempfile.gettempdir()
        if not os.path.isabs(temporary):
            raise invalid_argument(
                f"no temporary directory for the client socket (TMPDIR is {json.dumps(temporary)}); "
                "set XDG_RUNTIME_DIR or TMPDIR to an absolute directory"
            )
        runtime_root = os.path.join(temporary, f"litebackup-{uid}")
        _private_runtime_directory(runtime_root, uid)
    return name, os.path.join(runtime_root, "litebackup", name, "client.sock")


def _private_runtime_directory(directory: str, uid: int) -> None:
    """Makes sure the per-user runtime directory used without $XDG_RUNTIME_DIR is this user's own.

    The temporary directory is shared, so another local user could create it first
    and answer as the daemon. It is created with mode 0700 when missing; one that
    is a symlink, is not a directory, belongs to another user, or is open to anyone
    else is refused, as the litebackup command refuses it.
    """
    try:
        os.mkdir(directory, 0o700)
    except FileExistsError:
        pass
    except OSError as error:
        raise invalid_argument(f"creating {directory} failed: {error}") from error
    status = os.lstat(directory)
    if not stat.S_ISDIR(status.st_mode) or status.st_uid != uid or status.st_mode & 0o077:
        raise invalid_argument(
            f"{directory} is not a directory of this user's alone; remove it or set XDG_RUNTIME_DIR to this user's own directory"
        )
