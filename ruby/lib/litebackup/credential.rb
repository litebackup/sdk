# frozen_string_literal: true

module Litebackup
  module Internal
    # Holds the credential a daemon uses when it starts: an API key, or a join
    # token the daemon exchanges once for a key of the machine, then @ and the
    # server's address.
    API_KEY_ENVIRONMENT = "LITEBACKUP_API_KEY"

    # Telling an API key from a join token, as the daemon does.
    module Credential
      # Every credential is litebackup_<type>_<id>_<secret>.
      APP = "litebackup"
      API_KEY = "api_key"
      JOIN_TOKEN = "join_token"
      INVITE_TYPE = "invite"
      # The credential types that open something: the second part of the form.
      TYPES = { "key" => API_KEY, "join" => JOIN_TOKEN }.freeze

      # An id is a canonical lowercase UUIDv7: version 7, RFC 9562 variant.
      ID = /\A[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\z/
      # A secret is 32 random bytes as lowercase hexadecimal.
      SECRET = /\A[0-9a-f]{64}\z/

      # The server address a credential names, as the daemon checks it: an
      # optional http:// or https:// in any case, a host name or a bracketed
      # IPv6 address, an optional port, and an optional path without a query or
      # fragment, of ASCII URL characters and percent escapes.
      SERVER_ADDRESS = %r{
        \A
        (?:[Hh][Tt][Tt][Pp][Ss]?://)?
        (?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])
        (?::[0-9]{1,5})?
        (?:/(?:[A-Za-z0-9._~!$&'()*+,;=:/-]|%[0-9A-Fa-f]{2})*)?
        \z
      }x

      # White space at either end of a credential, as Unicode defines white
      # space and Go's strings.TrimSpace trims it, no-break spaces included.
      EDGE_WHITE_SPACE = /\A\p{White_Space}+|\p{White_Space}+\z/

      module_function

      # Tells an API key from a join token by the type in its form:
      # "api_key" or "join_token", or nil for an empty credential, which
      # leaves the daemon its saved key. Raises invalid_argument, without
      # repeating the credential, for an invite token, a credential that is
      # not a well-formed API key or join token, or one without @ and the
      # server's address.
      def credential_type(key_and_server)
        stripped = trim_white_space(key_and_server)
        return nil if stripped.empty?

        separator = stripped.rindex("@")
        secret = separator.nil? ? "" : stripped[0...separator]
        server = separator.nil? ? "" : stripped[(separator + 1)..]
        if secret.empty? || !SERVER_ADDRESS.match?(server)
          raise Internal.invalid_argument(
            "expected <API_KEY>@<HOST>: an API key or a join token from Machines → Add machine, " \
            "then @ and the server's address: a host, or an http:// or https:// URL of one"
          )
        end

        type = form_type(secret)
        if type == INVITE_TYPE
          raise Internal.invalid_argument(
            "this is an invite token, which signs a person in to the console; " \
            "use an API key or a join token from Machines → Add machine"
          )
        end
        return TYPES[type] if TYPES.key?(type)

        raise Internal.invalid_argument(
          "expected an API key or a join token as the console shows it, " \
          "litebackup_key_<id>_<secret> or litebackup_join_<id>_<secret>; " \
          "get one from Machines → Add machine"
        )
      end

      # The value as UTF-8 without the white space at either end. Bytes that
      # are not UTF-8 stay as replacement characters, which no form accepts.
      def trim_white_space(value)
        text = value.to_s
        text = if text.encoding == Encoding::BINARY
                 text.dup.force_encoding(Encoding::UTF_8)
               else
                 text.encode(Encoding::UTF_8, invalid: :replace, undef: :replace)
               end
        text.scrub.gsub(EDGE_WHITE_SPACE, "")
      end

      # The type word of a well-formed credential, or nil.
      def form_type(secret)
        parts = secret.split("_", -1)
        return nil unless parts.length == 4 && parts[0] == APP && ID.match?(parts[2]) && SECRET.match?(parts[3])

        parts[1]
      end
    end
  end
end
