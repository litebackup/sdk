import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { SignatureError, findRelease } from "../src/release.js";

// The fixtures are shared with the Go tests: the website's package metadata as
// Litebackup's release key signed it, and a copy whose 1.8.0 document has one
// SHA-256 changed under the original signature. Tests run from dist/test.
const testdata = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "testdata", "contract", "binary");
const fixture = (name: string) => readFileSync(join(testdata, name), "utf8");
const fixtureKeyID = "01a21b80-c106-7d2a-ab03-c305fbb7d46f";
const fixtureKeys = { [fixtureKeyID]: "iUAcapVFbnp7ojjxLMff2rnx4XZR5wLfLhnjoJY1hhI" };

test("checks the 2.1.2 release with the default keys", () => {
  assert.equal(findRelease(fixture("package-metadata-2.1.2.json")).version, "2.1.2");
  assert.throws(() => findRelease(fixture("package-metadata-2.1.2-tampered.json")), SignatureError);
});

test("verifies the signed package metadata", () => {
  const metadata = fixture("package-metadata.json");
  const release = findRelease(metadata, { keys: fixtureKeys });
  assert.equal(release.version, "1.8.0");
  assert.deepEqual(release.channels, ["stable"]);
  const file = release.files.find((candidate) => candidate.name === "litebackup-linux-amd64");
  assert.equal(file?.sha256, "67191ad43a02b3bc4637506825f6c76d749abdc05a65d201a63fd09cbbbcbe60");
  assert.equal(file?.size, 57493968);
  assert.throws(() => findRelease(JSON.parse(metadata), { version: "0.3.1", keys: fixtureKeys }));
  assert.throws(() => findRelease(metadata, { keys: { [fixtureKeyID]: "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo" } }), SignatureError);
});

test("rejects the historical signing key by default", () => {
  assert.throws(() => findRelease(fixture("package-metadata.json")), SignatureError);
});

test("refuses the tampered copy", () => {
  const metadata = fixture("package-metadata-tampered.json");
  assert.throws(() => findRelease(metadata, { keys: fixtureKeys }), SignatureError);
});
