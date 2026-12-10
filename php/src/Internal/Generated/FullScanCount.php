<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use DateTimeImmutable;
use Litebackup\Internal\WireModel;

/** the full scans of one database for one reason in this client session */
final readonly class FullScanCount
{
    public function __construct(
        /**
         * why every page was read, such as first_sync, verify, hints_lost,
         * hints_lost_in_background, staged_resume, head_match, file_replaced, or unchanged_check; a
         * reason this list does not name may appear
         */
        public string $reason,
        public int $count,
        /** the pages read times the page size, summed over the scans */
        public int $bytes,
        /** when the newest of these scans ended */
        public ?DateTimeImmutable $scanned,
    ) {}

    /** Decodes FullScanCount from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            reason: WireModel::string($fields, 'reason', true),
            count: WireModel::integer($fields, 'count', true),
            bytes: WireModel::integer($fields, 'bytes', true),
            scanned: WireModel::time($fields, 'scanned'),
        );
    }
}
