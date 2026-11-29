<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * Telling an API key from a join token, as the daemon does. A credential is
 * an API key, or a join token the daemon exchanges once for a key of the
 * machine, then @ and the server's address.
 */
final class Credential
{
    /** Holds the credential a daemon uses when it starts. */
    public const API_KEY_ENVIRONMENT = 'LITEBACKUP_API_KEY';
    public const API_KEY = 'api_key';
    public const JOIN_TOKEN = 'join_token';

    /** Every credential is litebackup_<type>_<id>_<secret>: the first of its four parts. */
    private const APP = 'litebackup';
    private const API_KEY_TYPE = 'key';
    private const JOIN_TOKEN_TYPE = 'join';
    private const INVITE_TYPE = 'invite';

    /**
     * White space at either end, as Unicode defines it: the characters Go's
     * strings.TrimSpace removes, matched as UTF-8 bytes so a value that is
     * not UTF-8 is still trimmed of them. PHP's trim() removes only ASCII
     * white space, and NUL, which is not white space.
     */
    private const WHITE_SPACE = '(?:[\t\n\x0B\x0C\r ]|\xC2[\x85\xA0]|\xE1\x9A\x80|\xE2\x80[\x80-\x8A\xA8\xA9\xAF]'
        . '|\xE2\x81\x9F|\xE3\x80\x80)';

    private const NOT_A_CREDENTIAL = 'expected an API key or a join token as the console shows it, '
        . 'litebackup_key_<id>_<secret> or litebackup_join_<id>_<secret>; get one from Machines → Add machine';

    /**
     * The server address a credential names, as the daemon checks it: an
     * optional http:// or https:// in any case, a host name or a bracketed
     * IPv6 address, an optional port, and an optional path without a query
     * or fragment, of ASCII URL characters and percent escapes.
     */
    private const SERVER_ADDRESS = '~\A(?:[Hh][Tt][Tt][Pp][Ss]?://)?(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])'
        . '(?::[0-9]{1,5})?(?:/(?:[A-Za-z0-9._\~!$&\'()*+,;=:/-]|%[0-9A-Fa-f]{2})*)?\z~';

    /** The id of a credential: a canonical lowercase UUIDv7 of the RFC 9562 variant. */
    private const IDENTIFIER = '~\A[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\z~';

    /** The secret of a credential: 32 random bytes as lowercase hexadecimal. */
    private const SECRET = '~\A[0-9a-f]{64}\z~';

    /**
     * Tells an API key from a join token by its type word: api_key or
     * join_token, or null for an empty credential, which leaves the daemon
     * its saved key. Throws invalid_argument, without repeating the
     * credential, for an invite token, a credential that is not four
     * _-separated parts litebackup, a key or join type, a lowercase UUIDv7,
     * and 64 lowercase hexadecimal digits, or one without @ and the
     * server's address.
     */
    public static function credentialType(?string $keyAndServer): ?string
    {
        $stripped = self::trimWhiteSpace((string) $keyAndServer);
        if ($stripped === '') {
            return null;
        }
        $separator = strrpos($stripped, '@');
        $secret = $separator === false ? '' : substr($stripped, 0, $separator);
        $server = $separator === false ? '' : substr($stripped, $separator + 1);
        if ($secret === '' || preg_match(self::SERVER_ADDRESS, $server) !== 1) {
            throw LitebackupError::invalidArgument(
                "expected <API_KEY>@<HOST>: an API key or a join token from Machines → Add machine, "
                . "then @ and the server's address: a host, or an http:// or https:// URL of one",
            );
        }
        $parts = explode('_', $secret);
        if (
            count($parts) !== 4
            || $parts[0] !== self::APP
            || !in_array($parts[1], [self::API_KEY_TYPE, self::JOIN_TOKEN_TYPE, self::INVITE_TYPE], true)
            || preg_match(self::IDENTIFIER, $parts[2]) !== 1
            || preg_match(self::SECRET, $parts[3]) !== 1
        ) {
            throw LitebackupError::invalidArgument(self::NOT_A_CREDENTIAL);
        }
        return match ($parts[1]) {
            self::INVITE_TYPE => throw LitebackupError::invalidArgument(
                'this is an invite token, which signs a person in to the console; '
                . 'use an API key or a join token from Machines → Add machine',
            ),
            self::JOIN_TOKEN_TYPE => self::JOIN_TOKEN,
            // The only type left is key.
            default => self::API_KEY,
        };
    }

    /** The value without white space at either end. */
    private static function trimWhiteSpace(string $value): string
    {
        $pattern = '~\A' . self::WHITE_SPACE . '+|' . self::WHITE_SPACE . '+\z~';
        return (string) preg_replace($pattern, '', $value);
    }
}
