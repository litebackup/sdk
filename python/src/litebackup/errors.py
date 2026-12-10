"""The one error the SDK raises, and what a pool's failed lease cleanup carries."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

from . import _decode, models
from .enums import Durability, ErrorCode, LeaseCleanupStep, known_code


@dataclass(frozen=True, kw_only=True, slots=True)
class LeaseCleanup:
    """What a pool could not close or release, on a ``lease_cleanup_failed`` error.

    ``step`` is ``LeaseCleanupStep.CLOSE`` when closing the handle failed: the database was not
    released and, with ``acquired``, stays acquired by this machine with its file as it is; close
    every connection, then call ``pool.release(name)`` again. It is ``LeaseCleanupStep.RELEASE``
    when the release itself failed, as with still_open or an unreachable server: the file at
    ``path`` is intact; call ``pool.release(name)`` again before another machine needs it.
    ``durability`` is what that release waited for.
    """

    step: LeaseCleanupStep
    name: str
    path: str
    acquired: bool | None = None
    """True when the database stays acquired by this machine; None for a release, which may or may not have let go."""
    durability: Durability | None = None


class LitebackupError(Exception):
    """Every failure the SDK raises: the daemon's answer, or an error the SDK raised itself with status 0.

    ``code`` is the ``ErrorCode`` for a code this SDK knows and the code as sent, a plain ``str``,
    for one it does not; check it with ``is_code``. ``str(error)`` is ``"<code>: <message>"``.
    ``request_id`` is the ID to quote when reporting a problem: the answer's ``request_id``, or
    else its ``Litebackup-Request-ID`` header, or ``None``. ``field`` is the request field at fault,
    or ``None``. ``rule`` is the saved rule of ``rule_exists``, and ``lease_cleanup`` what a pool
    could not clean up with ``lease_cleanup_failed``. The underlying error, when there is one, is
    ``__cause__``.
    """

    code: ErrorCode | str
    message: str
    status: int
    request_id: str | None
    field: str | None
    lease_cleanup: LeaseCleanup | None

    def __init__(
        self,
        code: ErrorCode | str,
        message: str,
        *,
        status: int = 0,
        request_id: str | None = None,
        field: str | None = None,
        lease_cleanup: LeaseCleanup | None = None,
    ) -> None:
        """Arguments:

        code: the code; one this SDK does not know stays the string it is.
        message: what went wrong.
        status: the HTTP status of the daemon's answer, or 0 for an error the SDK raised itself.
        request_id: the ID to quote when reporting a problem.
        field: the request field at fault.
        lease_cleanup: what a pool could not clean up, with ``lease_cleanup_failed``.
        """
        self.code = known_code(code)
        super().__init__(f"{self.code}: {message}")
        self.message = message
        self.status = status
        self.request_id = request_id
        self.field = field
        self.lease_cleanup = lease_cleanup
        self._attributes: dict[str, Any] = {}

    def __str__(self) -> str:
        return f"{self.code}: {self.message}"

    def __repr__(self) -> str:
        return (
            f"{type(self).__name__}(code={str(self.code)!r}, message={self.message!r}, status={self.status!r}, "
            f"request_id={self.request_id!r}, field={self.field!r})"
        )

    def is_code(self, code: ErrorCode | str) -> bool:
        """Whether the error's code is ``code``; a code this SDK does not know matches its string::

        if error.is_code(ErrorCode.LOCK_UNAVAILABLE): ...
        """
        return str(self.code) == str(code)

    @property
    def rule(self) -> models.BackupRule | None:
        """The backup rule already saved for the path, with ``rule_exists`` from ``backups.start()``; otherwise None."""
        saved = self._attributes.get("rule")
        if not self.is_code(ErrorCode.RULE_EXISTS) or not isinstance(saved, dict):
            return None
        try:
            return _decode.decode(models.BackupRule, saved)
        except (TypeError, ValueError):
            return None


def new_error(
    code: ErrorCode | str,
    message: str,
    *,
    status: int = 0,
    request_id: str | None = None,
    field: str | None = None,
    attributes: dict[str, Any] | None = None,
) -> LitebackupError:
    """The error for a daemon's answer; attributes are the answer's other fields, which typed accessors read."""
    error = LitebackupError(code, message, status=status, request_id=request_id, field=field)
    if attributes:
        error._attributes = dict(attributes)
    return error


def invalid_argument(message: str) -> LitebackupError:
    """The error for a failed local check."""
    return LitebackupError(ErrorCode.INVALID_ARGUMENT, message)
