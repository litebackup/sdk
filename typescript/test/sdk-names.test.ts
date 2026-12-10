// Checks the TypeScript SDK against testdata/contract/names/sdk-names.json,
// the names every SDK shares, TypeScript's own spellings, and the 1.x names
// 2.0 removed.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import ts from "typescript";

import { Litebackup } from "../src/index.js";
import { Failover } from "../src/failover.js";

interface SDKNames {
  operations: { operation: string; go: string }[];
  types: string[];
  spellings: ({ concept: string } & Record<string, string | null>)[];
  removed: Record<string, string[]>;
}

const sdkNames = JSON.parse(
  readFileSync(new URL("../../../testdata/contract/names/sdk-names.json", import.meta.url), "utf8"),
) as SDKNames;

/** Writes a Python method name, such as start_prefix, in camelCase. */
function camelCase(name: string): string {
  return name.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase());
}

/** The package's public declarations: each export of src/index.ts, and the property names of each exported type. */
const exported = (() => {
  const index = fileURLToPath(new URL("../../src/index.ts", import.meta.url));
  const program = ts.createProgram([index], {
    module: ts.ModuleKind.NodeNext, // vocabulary:allow the TypeScript compiler API names it
    moduleResolution: ts.ModuleResolutionKind.NodeNext, // vocabulary:allow the TypeScript compiler API names it
    target: ts.ScriptTarget.ES2023,
    strict: true,
    types: ["node"],
  });
  const checker = program.getTypeChecker();
  const module = checker.getSymbolAtLocation(program.getSourceFile(index)!)!; // vocabulary:allow the TypeScript compiler API names it
  const exports = new Map<string, ts.Symbol>();
  for (const symbol of checker.getExportsOfModule(module)) { // vocabulary:allow the TypeScript compiler API names it
    exports.set(symbol.name, symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol);
  }
  return {
    has(name: string): boolean {
      const [typeName, property] = name.split(".") as [string, string | undefined];
      const symbol = exports.get(typeName);
      if (!symbol || property === undefined) return symbol !== undefined;
      // Internal members (#private, @internal) are not public, and a class's instance type holds its properties, getters, and methods.
      return checker.getDeclaredTypeOfSymbol(symbol).getProperty(property) !== undefined; // vocabulary:allow the TypeScript compiler API names it
    },
  };
})();

test("each shared operation is its group's method", () => {
  const litebackup = new Litebackup({ socketPath: "/nonexistent/client.sock" });
  // A failover handle is not a group of the client: its operations are Failover methods.
  const groups = { ...litebackup, failover: Failover.prototype } as unknown as Record<string, Record<string, unknown>>;
  for (const { operation } of sdkNames.operations) {
    const [group, method] = operation.split(".") as [string, string];
    assert.equal(typeof groups[group]?.[camelCase(method)], "function", `${group}.${camelCase(method)}`);
  }
});

test("the package exports each shared type", () => {
  for (const typeName of sdkNames.types) {
    assert.ok(exported.has(typeName), `the package exports no ${typeName}`);
  }
});

test("the package spells each concept as sdk-names.json says for TypeScript", () => {
  for (const spelling of sdkNames.spellings) {
    const name = spelling.typescript;
    if (name === null || name === undefined) continue;
    assert.ok(exported.has(name), `${spelling.concept}: the package has no ${name}`);
  }
});

test("the package has none of the 1.x names 2.0 removed", () => {
  const removed = sdkNames.removed.typescript ?? [];
  assert.ok(removed.length > 0);
  for (const name of removed) {
    assert.ok(!exported.has(name), `the package still has ${name}`);
  }
});
