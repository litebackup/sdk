//! Telling an API key from a join token, as the daemon does. A credential is
//! an API key, or a join token the daemon exchanges once for a key of the
//! machine, then `@` and the server's address. Each is
//! `litebackup_<type>_<id>_<secret>`: the type `key` or `join`, the
//! credential's lowercase `UUIDv7`, and 64 lowercase hexadecimal digits.

use crate::error::{Error, Result};

/// Holds the credential a daemon uses when it starts.
pub(crate) const API_KEY_ENVIRONMENT: &str = "LITEBACKUP_API_KEY";
/// The first part of every credential.
const APP: &str = "litebackup";
/// Hexadecimal digits in a secret: 32 random bytes.
const SECRET_LENGTH: usize = 64;

/// What a credential is.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum CredentialType {
    ApiKey,
    JoinToken,
}

impl CredentialType {
    /// The name the contract fixtures use.
    #[cfg(test)]
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::ApiKey => "api_key",
            Self::JoinToken => "join_token",
        }
    }
}

/// The type a well-formed credential names in its second part.
enum ParsedType {
    ApiKey,
    JoinToken,
    Invite,
    BrowserSession,
}

/// Reads `litebackup_<type>_<id>_<secret>`: exactly four parts split on `_`,
/// the first `litebackup`, the second a known type word, the third a
/// canonical lowercase `UUIDv7`, the fourth 64 lowercase hexadecimal digits.
/// `None` for anything else.
fn parsed_type(secret: &str) -> Option<ParsedType> {
    let mut parts = secret.split('_');
    let (Some(app), Some(type_word), Some(id), Some(digits), None) =
        (parts.next(), parts.next(), parts.next(), parts.next(), parts.next())
    else {
        return None;
    };
    if app != APP || !canonical_uuid_v7(id) || !lowercase_hexadecimal(digits, SECRET_LENGTH) {
        return None;
    }
    match type_word {
        "key" => Some(ParsedType::ApiKey),
        "join" => Some(ParsedType::JoinToken),
        "invite" => Some(ParsedType::Invite),
        "session" => Some(ParsedType::BrowserSession),
        _ => None,
    }
}

/// Whether text is exactly `length` characters of `[0-9a-f]`.
fn lowercase_hexadecimal(text: &str, length: usize) -> bool {
    text.len() == length && text.bytes().all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'))
}

/// Whether text is a UUID written lowercase and hyphenated as 8-4-4-4-12,
/// of version 7 and the RFC 9562 variant.
fn canonical_uuid_v7(text: &str) -> bool {
    let groups: Vec<&str> = text.split('-').collect();
    let [_, _, version, variant, _] = groups[..] else {
        return false;
    };
    groups.iter().zip([8, 4, 4, 4, 12]).all(|(group, length)| lowercase_hexadecimal(group, length))
        && version.starts_with('7')
        && variant.starts_with(['8', '9', 'a', 'b'])
}

/// Tells an API key from a join token by its type, or `None` for an empty
/// credential, which leaves the daemon its saved key. Fails with
/// `invalid_argument`, without repeating the credential, for an invite
/// token, a credential that is not well formed or of another type, or one
/// without `@` and the server's address.
pub(crate) fn credential_type(key_and_server: Option<&str>) -> Result<Option<CredentialType>> {
    // `str::trim` removes white space as Unicode defines it, the characters
    // Go's `strings.TrimSpace` removes, as the contract asks of every SDK.
    let stripped = key_and_server.unwrap_or_default().trim();
    if stripped.is_empty() {
        return Ok(None);
    }
    let (secret, server) = stripped.rsplit_once('@').unwrap_or_default();
    if secret.is_empty() || !server_address(server) {
        return Err(Error::invalid_argument(
            "expected <API_KEY>@<HOST>: an API key or a join token from Machines → Add machine, \
             then @ and the server's address: a host, or an http:// or https:// URL of one",
        ));
    }
    match parsed_type(secret) {
        Some(ParsedType::JoinToken) => Ok(Some(CredentialType::JoinToken)),
        Some(ParsedType::ApiKey) => Ok(Some(CredentialType::ApiKey)),
        Some(ParsedType::Invite) => Err(Error::invalid_argument(
            "this is an invite token, which signs a person in to the console; \
             use an API key or a join token from Machines → Add machine",
        )),
        Some(ParsedType::BrowserSession) | None => Err(Error::invalid_argument(
            "expected an API key or a join token as the console shows it, \
             litebackup_key_<id>_<secret> or litebackup_join_<id>_<secret>; \
             get one from Machines → Add machine",
        )),
    }
}

/// Whether text is a server address as the daemon checks it: an optional
/// `http://` or `https://` in any case, a host name or a bracketed IPv6
/// address, an optional port, and an optional path without a query or
/// fragment, of ASCII URL characters and percent escapes.
fn server_address(address: &str) -> bool {
    let mut rest = address;
    for scheme in ["https://", "http://"] {
        if rest.len() >= scheme.len()
            && rest.is_char_boundary(scheme.len())
            && rest[..scheme.len()].eq_ignore_ascii_case(scheme)
        {
            rest = &rest[scheme.len()..];
            break;
        }
    }
    let host_end = if let Some(bracketed) = rest.strip_prefix('[') {
        let Some(close) = bracketed.find(']') else {
            return false;
        };
        let inside = &bracketed[..close];
        if inside.is_empty() || !inside.bytes().all(|byte| byte.is_ascii_hexdigit() || byte == b':' || byte == b'.') {
            return false;
        }
        close + 2
    } else {
        let length =
            rest.bytes().take_while(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'_' | b'-')).count();
        if length == 0 {
            return false;
        }
        length
    };
    rest = &rest[host_end..];
    if let Some(port) = rest.strip_prefix(':') {
        let digits = port.bytes().take_while(u8::is_ascii_digit).count();
        if digits == 0 || digits > 5 {
            return false;
        }
        rest = &port[digits..];
    }
    let Some(path) = rest.strip_prefix('/') else {
        return rest.is_empty();
    };
    let bytes = path.as_bytes();
    let mut index = 0;
    while index < bytes.len() {
        let byte = bytes[index];
        if byte == b'%' {
            // A percent escape is two hex digits, both there.
            if !(bytes.get(index + 1).is_some_and(u8::is_ascii_hexdigit)
                && bytes.get(index + 2).is_some_and(u8::is_ascii_hexdigit))
            {
                return false;
            }
            index += 3;
            continue;
        }
        if !(byte.is_ascii_alphanumeric() || b"._~!$&'()*+,;=:/-".contains(&byte)) {
            return false;
        }
        index += 1;
    }
    true
}
