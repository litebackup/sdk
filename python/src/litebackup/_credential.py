"""Telling an API key from a join token, as the daemon does."""

from __future__ import annotations

import re
from typing import Literal

from .errors import invalid_argument

CredentialType = Literal["api_key", "join_token"]

_NOT_A_CREDENTIAL = (
    "expected an API key or a join token as the console shows it, "
    "litebackup_key_<id>_<secret> or litebackup_join_<id>_<secret>; get one from Machines → Add machine"
)

# White space as Unicode defines it, the characters Go's strings.TrimSpace removes. Python's
# str.strip() also removes U+001C to U+001F, which are not white space.
_WHITE_SPACE = "\t\n\v\f\r \x85\xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

API_KEY_ENVIRONMENT = "LITEBACKUP_API_KEY"
"""Holds the credential a daemon uses when it starts: an API key, or a join token the daemon
exchanges once for a key of the machine, then @ and the server's address."""

# Every credential is litebackup_<type>_<id>_<secret>: <id> is a canonical lowercase UUIDv7
# (version 7, RFC 9562 variant) and <secret> is 64 lowercase hexadecimal digits.
_CREDENTIAL = re.compile(
    r"litebackup_(?P<type>[a-z]+)_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}_[0-9a-f]{64}",
    re.ASCII,
)

_TYPES: dict[str, CredentialType] = {"key": "api_key", "join": "join_token"}


# The server address a credential may name, as the daemon checks it: an optional http:// or https://
# in any case, a host name or a bracketed IPv6 address, an optional port, and an optional path
# without a query or fragment, of ASCII URL characters and percent escapes.
_SERVER_ADDRESS = re.compile(
    r"(?:[Hh][Tt][Tt][Pp][Ss]?://)?(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?(?:/(?:[A-Za-z0-9._~!$&'()*+,;=:/-]|%[0-9A-Fa-f]{2})*)?"
)


def credential_type(key_and_server: str | None) -> CredentialType | None:
    """Tells an API key from a join token by its type, key or join, in litebackup_<type>_<id>_<secret>.

    None for an empty credential, which leaves the daemon its saved key. Raises invalid_argument,
    without repeating the credential, for an invite token, a credential of any other type or form,
    or one without @ and the server's address: a host, or an http:// or https:// URL of one.
    """
    stripped = (key_and_server or "").strip(_WHITE_SPACE)
    if not stripped:
        return None
    secret, separator, server = stripped.rpartition("@")
    if not separator or not secret or not _SERVER_ADDRESS.fullmatch(server):
        raise invalid_argument(
            "expected <API_KEY>@<HOST>: an API key or a join token from Machines → Add machine, "
            "then @ and the server's address: a host, or an http:// or https:// URL of one"
        )
    match = _CREDENTIAL.fullmatch(secret)
    if match is not None and match["type"] == "invite":
        raise invalid_argument(
            "this is an invite token, which signs a person in to the console; use an API key or a join token from Machines → Add machine"
        )
    if match is None or match["type"] not in _TYPES:
        raise invalid_argument(_NOT_A_CREDENTIAL)
    return _TYPES[match["type"]]
