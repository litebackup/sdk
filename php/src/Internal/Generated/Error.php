<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class Error
{
    public function __construct(
        public string $code,
        public string $message,
        /**
         * the ID of the request that failed, also in the Litebackup-Request-ID response header: the
         * server's, when the server refused or failed the call, or else the client's own; quote it
         * when reporting a problem
         */
        public string $requestId,
        /** on 400 invalid_argument, the request field at fault, when one is */
        public ?string $field,
        /**
         * for rule_exists from backup-rules/start, the rule already saved for the path; stop it by
         * its ID before saving different settings
         */
        public ?BackupRule $rule,
    ) {}

    /** Decodes Error from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            code: WireModel::string($fields, 'code', true),
            message: WireModel::string($fields, 'message', true),
            requestId: WireModel::string($fields, 'request_id', true),
            field: WireModel::string($fields, 'field', false),
            rule: WireModel::model($fields, 'rule', BackupRule::fromWire(...), false),
        );
    }
}
