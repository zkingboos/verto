// Permission-tree logic of the access editor. The server (internal/rbac) is
// the authority; this mirrors it so the form shows what a selection means.

// ancestors lists the parents of key, nearest first.
export function ancestors(catalog, key) {
  const parents = new Map(catalog.map((p) => [p.key, p.parent]));
  const out = [];
  for (let p = parents.get(key); p; p = parents.get(p)) out.push(p);
  return out;
}

export function covers(catalog, granted, required) {
  return granted === required || ancestors(catalog, required).includes(granted);
}

// buildTree nests the given permission keys below their closest listed parent.
export function buildTree(catalog, keys) {
  const offered = new Set(keys);
  const nodes = new Map(
    catalog.filter((p) => offered.has(p.key)).map((p) => [p.key, { ...p, children: [] }]),
  );
  const roots = [];
  for (const node of nodes.values()) {
    const parent = ancestors(catalog, node.key).find((k) => nodes.has(k));
    (parent ? nodes.get(parent).children : roots).push(node);
  }
  return roots;
}

// enclosingScopes lists the scopes whose grants also apply to target: itself,
// its workspace and the whole instance. `scopes` is the server's list of
// workspaces with their projects.
export function enclosingScopes(scopes, target) {
  const out = [target];
  if (target.scope === "project") {
    const ws = scopes.find((w) => w.projects.some((p) => p.id === target.id));
    if (ws) out.push({ scope: "workspace", id: ws.id });
  }
  if (target.scope !== "global") out.push({ scope: "global", id: "" });
  return out;
}

const on = (g, target) => g.scope === target.scope && g.id === target.id;

// inheritedFrom returns the grant that already gives key on target through a
// parent permission or a wider scope, if any.
export function inheritedFrom(catalog, scopes, grants, key, target) {
  const wider = enclosingScopes(scopes, target);
  return grants.find(
    (g) =>
      wider.some((s) => on(g, s)) &&
      covers(catalog, g.permission, key) &&
      !(on(g, target) && g.permission === key),
  );
}

export function isGranted(grants, key, target) {
  return grants.some((g) => on(g, target) && g.permission === key);
}

// setGrant adds or removes key on target. Adding a parent drops the children
// it makes redundant. Adding anything inside a project also adds "View
// project", without which its pages cannot be reached.
export function setGrant(catalog, scopes, grants, key, target, enabled) {
  if (!enabled) {
    return grants.filter((g) => g.locked || !(on(g, target) && g.permission === key));
  }
  const next = grants.filter(
    (g) => g.locked || !(on(g, target) && covers(catalog, key, g.permission)),
  );
  next.push({ permission: key, scope: target.scope, id: target.id });
  const read = "project:read";
  if (
    ancestors(catalog, key).includes("project") &&
    !isGranted(next, read, target) &&
    !inheritedFrom(catalog, scopes, next, read, target)
  ) {
    next.push({ permission: read, scope: target.scope, id: target.id });
  }
  return next;
}
