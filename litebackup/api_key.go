package litebackup

import (
	"os"
	"regexp"
	"strings"
)

// The parts of a credential, litebackup_<type>_<id>_<secret>, and the types
// the SDK tells apart. A key is type key and a join token is type join; an
// invite token, type invite, is refused.
const (
	credentialApp          = "litebackup"
	credentialKeyWord      = "key"
	credentialJoinWord     = "join"
	credentialInviteWord   = "invite"
	credentialPartCount    = 4
	credentialSecretDigits = 64
)

// credentialType is what a LITEBACKUP_API_KEY value holds, named as the
// contract fixtures name it.
type credentialType string

const (
	// credentialNone is an empty value: the daemon uses the key it saved.
	credentialNone credentialType = ""
	// credentialAPIKey is an API key the daemon uses as it is.
	credentialAPIKey credentialType = "api_key"
	// credentialJoinToken is a join token the daemon exchanges once for a
	// key of the machine.
	credentialJoinToken credentialType = "join_token"
)

// apiKeyCredential returns ConnectArgs.APIKey, or LITEBACKUP_API_KEY when
// it is empty.
func apiKeyCredential(args *ConnectArgs) string {
	if args.APIKey != "" {
		return args.APIKey
	}
	return os.Getenv(APIKeyEnvironment)
}

// checkCredential tells an API key from a join token by the type in its
// form, litebackup_<type>_<id>_<secret>, and refuses what the daemon would
// refuse with invalid_argument: an invite token, a value of any other type or
// form, or one without @ and the server's address, a host or an http:// or
// https:// URL of one. No message repeats the credential. White space around
// the value, as Unicode defines it (strings.TrimSpace), is ignored.
func checkCredential(keyAndServer string) (credentialType, error) {
	keyAndServer = strings.TrimSpace(keyAndServer)
	if keyAndServer == "" {
		return credentialNone, nil
	}
	separator := strings.LastIndex(keyAndServer, "@")
	secret, server := keyAndServer[:max(separator, 0)], keyAndServer[separator+1:]
	if secret == "" || !serverAddressPattern.MatchString(server) {
		return credentialNone, invalidArgument(
			"expected <API_KEY>@<HOST>: an API key or a " +
				"join token from Machines → Add machine, " +
				"then @ and the server's address: a host, or an http:// or https:// URL of one",
		)
	}
	switch credentialTypeWord(secret) {
	case credentialInviteWord:
		return credentialNone, invalidArgument(
			"this is an invite token, which signs a person in to the console; " +
				"use an API key or a join token from Machines → Add machine",
		)
	case credentialJoinWord:
		return credentialJoinToken, nil
	case credentialKeyWord:
		return credentialAPIKey, nil
	}
	return credentialNone, invalidArgument(
		"expected an API key or a join token as the console shows it, " +
			"litebackup_key_<id>_<secret> or litebackup_join_<id>_<secret>; " +
			"get one from Machines → Add machine",
	)
}

// credentialTypeWord returns the type word of a well-formed credential, or "" for
// a value that is not one: four parts split on _, the first litebackup, the
// third a canonical lowercase UUIDv7, the fourth 64 lowercase hexadecimal
// digits.
func credentialTypeWord(credential string) string {
	parts := strings.Split(credential, "_")
	if len(parts) != credentialPartCount || parts[0] != credentialApp || parts[1] == "" ||
		!isCanonicalUUIDv7(parts[2]) || !isLowerHex(parts[3], credentialSecretDigits) {
		return ""
	}
	return parts[1]
}

// isCanonicalUUIDv7 reports whether text is a lowercase hyphenated UUID of
// version 7 and the RFC 9562 variant.
func isCanonicalUUIDv7(text string) bool {
	if len(text) != 36 || text[8] != '-' || text[13] != '-' || text[18] != '-' ||
		text[23] != '-' {
		return false
	}
	if text[14] != '7' || !strings.ContainsRune("89ab", rune(text[19])) {
		return false
	}
	return isLowerHex(strings.ReplaceAll(text, "-", ""), 32)
}

// isLowerHex reports whether text is exactly length digits of [0-9a-f].
func isLowerHex(text string, length int) bool {
	if len(text) != length {
		return false
	}
	for _, digit := range []byte(text) {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
	}
	return true
}

// serverAddressPattern is the server address a credential may name, as the
// daemon checks it: an optional http:// or https:// in any case, a host
// name or a bracketed IPv6 address, an optional port, and an optional path
// without a query or fragment, of ASCII URL characters and percent escapes.
var serverAddressPattern = regexp.MustCompile(
	"^(?:[Hh][Tt][Tt][Pp][Ss]?://)?(?:[A-Za-z0-9._-]+|\\[[0-9A-" +
		"Fa-f:.]+\\])(?::[0-9]{1,5})?(?:/(?:[A-Za-z0-9._~!$&'()*+,;" +
		"=:/-]|%[0-9A-Fa-f]{2})*)?$",
)
