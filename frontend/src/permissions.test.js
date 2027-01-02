import assert from "node:assert/strict";
import test from "node:test";

import { buildTree, covers, inheritedFrom, isGranted, setGrant } from "./permissions.js";

const catalog = [
  { key: "*", parent: "" },
  { key: "workspace", parent: "*" },
  { key: "workspace:read", parent: "workspace" },
  { key: "project", parent: "*" },
  { key: "project:read", parent: "project" },
  { key: "project:pod_logs_read", parent: "project" },
];
const scopes = [
  { id: "ws1", projects: [{ id: "x" }, { id: "y" }] },
  { id: "ws2", projects: [{ id: "z" }] },
];
const x = { scope: "project", id: "x" };
const z = { scope: "project", id: "z" };
const ws1 = { scope: "workspace", id: "ws1" };
const has = (grants, key, target) =>
  isGranted(grants, key, target) || Boolean(inheritedFrom(catalog, scopes, grants, key, target));

test("covers follows explicit parents only", () => {
  assert.ok(covers(catalog, "project", "project:read"));
  assert.ok(covers(catalog, "*", "project:read"));
  assert.ok(!covers(catalog, "project:read", "project"));
  assert.ok(!covers(catalog, "workspace", "project:read"));
});

test("buildTree nests below the closest offered parent", () => {
  const [root] = buildTree(catalog, catalog.map((p) => p.key));
  assert.equal(root.key, "*");
  assert.deepEqual(root.children.map((c) => c.key), ["workspace", "project"]);
  assert.deepEqual(
    buildTree(catalog, ["project:read", "project:pod_logs_read"]).map((n) => n.key),
    ["project:read", "project:pod_logs_read"],
  );
});

test("granting logs on one project also shows that project and nothing else", () => {
  const grants = setGrant(catalog, scopes, [], "project:pod_logs_read", x, true);
  assert.deepEqual(grants.map((g) => g.permission).sort(), ["project:pod_logs_read", "project:read"]);
  assert.ok(!has(grants, "project:read", z));
  assert.ok(!has(grants, "project", x));
});

test("a parent replaces its children and wider scopes are inherited", () => {
  let grants = setGrant(catalog, scopes, [], "project:pod_logs_read", x, true);
  grants = setGrant(catalog, scopes, grants, "project", x, true);
  assert.deepEqual(grants.map((g) => g.permission), ["project"]);
  grants = setGrant(catalog, scopes, [], "project", ws1, true);
  assert.ok(has(grants, "project:read", x));
  assert.ok(!has(grants, "project:read", z));
});

test("locked grants survive every change", () => {
  const locked = { permission: "project:read", scope: "project", id: "x", locked: true };
  assert.deepEqual(setGrant(catalog, scopes, [locked], "project:read", x, false), [locked]);
  assert.ok(setGrant(catalog, scopes, [locked], "project", x, true).includes(locked));
});
