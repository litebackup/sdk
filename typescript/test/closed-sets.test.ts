// Checks that each closed set has a constant for every value the client
// OpenAPI spec names. The compiler does the checking: a value missing from a
// set fails the build. The sets' own satisfies clauses check the other way,
// that no constant names a value the spec lacks.
import assert from "node:assert/strict";
import { test } from "node:test";

import { AcquireDecision, DatabaseState, Durability, EventType, ReadinessReason, Role, WatchMethod, WriteProtection } from "../src/index.js";
import type { components } from "../src/generated/client.js";

type Schemas = components["schemas"];

/** The values of a const object. */
type Values<T> = T[keyof T];

/** true when every value of the spec's union has a constant, never otherwise. */
type Covers<Constants, SpecValues> = [SpecValues] extends [Values<Constants>] ? true : never;

const covered: Record<string, true> = {
  Role: true satisfies Covers<typeof Role, Schemas["DatabaseStatus"]["role"] | Schemas["Failover"]["role"]>,
  DatabaseState: true satisfies Covers<typeof DatabaseState, Schemas["DatabaseStatus"]["state"]>,
  Durability: true satisfies Covers<typeof Durability, NonNullable<Schemas["ShutdownRequest"]["durability"]>>,
  WriteProtection: true satisfies Covers<typeof WriteProtection, NonNullable<Schemas["ReplicaRequest"]["write_protection"]>>,
  WatchMethod: true satisfies Covers<typeof WatchMethod, NonNullable<Schemas["BackupRequest"]["watch"]>>,
  EventType: true satisfies Covers<typeof EventType, Schemas["EventType"]>,
  ReadinessReason: true satisfies Covers<typeof ReadinessReason, Schemas["ReadinessReason"]>,
  AcquireDecision: true satisfies Covers<typeof AcquireDecision, Schemas["AcquireResult"]["decision"]>,
};

test("each closed set names every value the client spec names", () => {
  assert.equal(Object.keys(covered).length, 8);
  // The SDK's own values: a role it has not heard, and the readiness answers it gives without the daemon.
  assert.equal(Role.unknown, "unknown");
  assert.equal(ReadinessReason.unknownRole, "unknown_role");
  assert.equal(ReadinessReason.unavailable, "unavailable");
});
