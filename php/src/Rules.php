<?php

declare(strict_types=1);

namespace Litebackup;

use Litebackup\Generated\BackupRule;
use Litebackup\Generated\StopBackupResult;

/** Saved backup and failover rules. */
final class Rules extends Group
{
    /**
     * Every rule on this machine, reading every page.
     *
     * @return list<BackupRule>
     */
    public function list(): array
    {
        $rules = [];
        $cursor = null;
        while (true) {
            $listing = $this->client->call(Wire::rulesPage($cursor));
            array_push($rules, ...$listing->rules);
            if ($listing->nextCursor === null || $listing->nextCursor === '') {
                return $rules;
            }
            $cursor = $listing->nextCursor;
        }
    }

    /**
     * Stops a whole rule, including future matches.
     *
     * @param string $ruleID
     */
    public function stop(mixed $ruleID): StopBackupResult
    {
        return $this->client->call(Wire::stopRule($ruleID));
    }
}
