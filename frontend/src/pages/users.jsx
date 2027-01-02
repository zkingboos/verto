import { useEffect, useMemo, useRef, useState } from "react";
import { Lock, MailPlus, Search, ShieldCheck, UserRoundPlus, Users } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";
import {
  Badge,
  ButtonLink,
  ChoiceCard,
  Empty,
  Field,
  Layout,
  PersonAvatar,
  Section,
  Sub,
  WarnBanner,
} from "../components";
import { buildTree, enclosingScopes, inheritedFrom, isGranted, setGrant } from "../permissions";

const EVERYWHERE = { scope: "global", id: "", name: "Everywhere" };

function scopeName(scopes, scope, id) {
  if (scope === "global") return "everywhere";
  for (const ws of scopes) {
    if (scope === "workspace" && ws.id === id) return ws.name;
    const project = ws.projects.find((p) => p.id === id);
    if (project) return ws.name + " / " + project.name;
  }
  return "another scope";
}

function PermissionNode({ node, depth, ctx }) {
  const { catalog, scopes, grants, target, onChange } = ctx;
  const own = isGranted(grants, node.key, target);
  const locked = grants.some(
    (g) => g.locked && g.permission === node.key && g.scope === target.scope && g.id === target.id,
  );
  const source = inheritedFrom(catalog, scopes, grants, node.key, target);
  const partial =
    !own && !source && node.children.some(function held(c) {
      return isGranted(grants, c.key, target) || c.children.some(held);
    });
  const ref = useRef(null);
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = partial;
  }, [partial]);
  const fromScope =
    source && (source.scope !== target.scope || source.id !== target.id)
      ? scopeName(scopes, source.scope, source.id)
      : "";
  return (
    <li>
      <label
        className={cn(
          "flex items-start gap-2.5 rounded-lg px-2 py-1.5",
          source || locked ? "cursor-default" : "cursor-pointer hover:bg-muted/60",
        )}
        style={{ marginLeft: depth * 20 }}
      >
        <input
          ref={ref}
          type="checkbox"
          checked={own || Boolean(source)}
          disabled={Boolean(source) || locked}
          onChange={(e) => onChange(node.key, e.target.checked)}
          className="mt-0.5 size-4 shrink-0 rounded accent-primary"
        />
        <span className="min-w-0 flex-1">
          <span className="flex flex-wrap items-center gap-x-2 text-sm font-medium">
            {node.label}
            <span className="font-mono text-[11px] font-normal text-muted-foreground">{node.key}</span>
          </span>
          <span className="block text-xs text-muted-foreground">
            {node.description}
            {fromScope ? <span className="text-primary"> · inherited from {fromScope}</span> : null}
            {locked ? " · granted by someone with wider access" : null}
          </span>
        </span>
      </label>
      {node.children.length > 0 ? (
        <ul>
          {node.children.map((c) => (
            <PermissionNode key={c.key} node={c} depth={depth + 1} ctx={ctx} />
          ))}
        </ul>
      ) : null}
    </li>
  );
}

function ScopeButton({ target, label, indent, active, count, onSelect }) {
  return (
    <button
      type="button"
      onClick={() => onSelect(target)}
      aria-pressed={active}
      className={cn(
        "flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring",
        indent && "pl-6",
        active ? "bg-primary/10 font-medium text-primary" : "hover:bg-muted",
      )}
    >
      <span className="truncate">{label}</span>
      {count > 0 ? <Badge tone="brand">{count}</Badge> : null}
    </button>
  );
}

// PermissionEditor picks a scope on the left and edits its permission tree on
// the right. The selection is submitted as JSON in a hidden field.
function PermissionEditor({ catalog, scopes, offered, initial }) {
  const [grants, setGrants] = useState(initial);
  const [filter, setFilter] = useState("");
  const targets = useMemo(() => {
    const out = offered[""] ? [EVERYWHERE] : [];
    for (const ws of scopes) {
      if (offered[ws.id]) out.push({ scope: "workspace", id: ws.id, name: ws.name });
      for (const p of ws.projects) {
        if (offered[p.id]) out.push({ scope: "project", id: p.id, name: p.name, workspace: ws.name });
      }
    }
    return out;
  }, [scopes, offered]);
  // Open where there is something to see, else on the narrowest useful scope.
  const [target, setTarget] = useState(
    () =>
      targets.find((t) => initial.some((g) => g.scope === t.scope && g.id === t.id)) ||
      targets.find((t) => t.scope === "project") ||
      targets[0],
  );
  if (!target) return <Empty icon={Lock}>There is nothing you can grant access to yet.</Empty>;

  const count = (t) => grants.filter((g) => g.scope === t.scope && g.id === t.id).length;
  const term = filter.trim().toLowerCase();
  const visible = targets.filter((t) => !term || ((t.workspace || "") + " " + t.name).toLowerCase().includes(term));
  const keys = new Set(offered[target.id] || []);
  for (const g of grants) if (g.locked && g.scope === target.scope && g.id === target.id) keys.add(g.permission);
  const inheritsAll = enclosingScopes(scopes, target)
    .slice(1)
    .some((s) => isGranted(grants, "*", s));

  return (
    <div className="grid min-h-0 gap-4 md:grid-cols-[220px_minmax(0,1fr)]">
      <input
        type="hidden"
        name="grants"
        value={JSON.stringify(
          grants.filter((g) => !g.locked).map(({ permission, scope, id }) => ({ permission, scope, id })),
        )}
      />
      <div className="grid content-start gap-2">
        <div className="text-xs font-medium text-muted-foreground">Where</div>
        {targets.length > 8 ? (
          <div className="relative">
            <Search className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
            <Input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Find a project"
              aria-label="Find a workspace or project"
              className="pl-8"
            />
          </div>
        ) : null}
        <div className="grid max-h-[50vh] content-start gap-0.5 overflow-y-auto p-0.5">
          {visible.map((t) => (
            <ScopeButton
              key={t.scope + t.id}
              target={t}
              label={t.name}
              indent={t.scope === "project"}
              active={t.scope === target.scope && t.id === target.id}
              count={count(t)}
              onSelect={setTarget}
            />
          ))}
        </div>
      </div>
      <div className="min-w-0 rounded-xl border border-border p-3">
        <div className="mb-2 px-2 text-xs text-muted-foreground">
          Permissions on{" "}
          <b className="text-foreground">{scopeName(scopes, target.scope, target.id)}</b>
          {target.scope === "workspace" ? ", including all of its projects" : ""}
        </div>
        {inheritsAll ? <Sub className="px-2 pb-2">Full access is already inherited.</Sub> : null}
        <ul>
          {buildTree(catalog, [...keys]).map((n) => (
            <PermissionNode
              key={n.key}
              node={n}
              depth={0}
              ctx={{
                catalog,
                scopes,
                grants,
                target,
                onChange: (key, enabled) =>
                  setGrants((g) => setGrant(catalog, scopes, g, key, target, enabled)),
              }}
            />
          ))}
        </ul>
      </div>
    </div>
  );
}

function AccessSheet({ open, onClose, title, description, action, submit, children, editor }) {
  return (
    <Sheet open={open} onOpenChange={(v) => (v ? null : onClose())}>
      <SheetContent className="w-full gap-0 p-0 data-[side=right]:w-full data-[side=right]:sm:max-w-3xl">
        <form method="post" action={action} className="flex min-h-0 flex-1 flex-col">
          <SheetHeader className="border-b px-6 py-4">
            <SheetTitle>{title}</SheetTitle>
            <SheetDescription>{description}</SheetDescription>
          </SheetHeader>
          <div className="grid min-h-0 flex-1 content-start gap-5 overflow-y-auto px-6 py-5">
            {children}
            <PermissionEditor {...editor} />
          </div>
          <SheetFooter className="flex-row justify-end gap-2 border-t px-6 py-4">
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit">{submit}</Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}

function GrantSummary({ grants, scopes, superAdmin }) {
  if (superAdmin) return <Badge tone="brand">Super admin · full access</Badge>;
  if (grants.length === 0) return <span className="text-xs text-muted-foreground">No access yet</span>;
  const byScope = new Map();
  for (const g of grants) {
    const name = scopeName(scopes, g.scope, g.id);
    byScope.set(name, [...(byScope.get(name) || []), g.permission]);
  }
  const entries = [...byScope];
  return (
    <div className="flex flex-wrap gap-1.5">
      {entries.slice(0, 3).map(([name, perms]) => (
        <Badge key={name} variant="outline" title={perms.join(", ")}>
          {name}: {perms.length === 1 ? perms[0] : perms.length + " permissions"}
        </Badge>
      ))}
      {entries.length > 3 ? <Badge variant="outline">+{entries.length - 3} more</Badge> : null}
    </div>
  );
}

function ConfirmForm({ action, fields = {}, message, children, ...button }) {
  return (
    <form method="post" action={action} onSubmit={(e) => (window.confirm(message) ? null : e.preventDefault())}>
      {Object.entries(fields).map(([k, v]) => (
        <input key={k} type="hidden" name={k} value={v} />
      ))}
      <Button type="submit" variant="ghost" size="xs" {...button}>
        {children}
      </Button>
    </form>
  );
}

function RegistrationPolicy({ registrationMode, isSuperAdmin }) {
  const [mode, setMode] = useState(registrationMode);
  return (
    <Section
      title="Who can join"
      description="Applies to GitHub accounts that have never signed in here."
      action={
        isSuperAdmin ? (
          <ButtonLink href="/onboarding?step=github" variant="ghost" size="sm">
            GitHub settings
          </ButtonLink>
        ) : null
      }
    >
      <form method="post" action="/settings/users/policy" className="grid gap-3">
        <RegistrationChoices mode={mode} onChange={setMode} />
        <div>
          <Button type="submit" variant="outline" size="sm" disabled={mode === registrationMode}>
            Save policy
          </Button>
        </div>
      </form>
    </Section>
  );
}

export function RegistrationChoices({ mode, onChange }) {
  return (
    <div className="grid gap-3 sm:grid-cols-2" role="radiogroup" aria-label="Registration policy">
      <ChoiceCard
        name="registration_mode"
        value="invite_only"
        checked={mode === "invite_only"}
        onChange={onChange}
        icon={Lock}
        title="Invite only"
        badge="Recommended"
      >
        Only GitHub usernames you invite can sign in.
      </ChoiceCard>
      <ChoiceCard
        name="registration_mode"
        value="open"
        checked={mode === "open"}
        onChange={onChange}
        icon={Users}
        title="Allow self-signup"
      >
        Any GitHub account can sign in. New accounts see nothing until you grant them access.
      </ChoiceCard>
    </div>
  );
}

export function UsersPage({
  users = [],
  invitations = [],
  scopes = [],
  offered = {},
  catalog = [],
  registrationMode = "invite_only",
  authEnabled = false,
  canManageAll = false,
  isSuperAdmin = false,
}) {
  const [inviting, setInviting] = useState(false);
  const [editing, setEditing] = useState(null);
  const editor = { catalog, scopes, offered };
  return (
    <Layout>
      <div className="grid gap-4">
        {!authEnabled ? (
          <WarnBanner>
            GitHub sign-in is off, so everyone who reaches this page is an administrator. Permissions
            apply once sign-in is configured.
          </WarnBanner>
        ) : null}
        {canManageAll ? <RegistrationPolicy registrationMode={registrationMode} isSuperAdmin={isSuperAdmin && authEnabled} /> : null}

        <Section
          title="People"
          description="Access is granted per workspace or project. A parent permission includes everything below it."
          action={
            <Button size="sm" onClick={() => setInviting(true)}>
              <UserRoundPlus />
              Invite
            </Button>
          }
        >
          {users.length === 0 ? (
            <Empty icon={Users}>Nobody has signed in yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>person</TableHead>
                  <TableHead>access</TableHead>
                  <TableHead>last sign-in</TableHead>
                  <TableHead className="w-64" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {users.map((u) => (
                  <TableRow key={u.id} className={u.status === "disabled" ? "opacity-60" : ""}>
                    <TableCell>
                      <span className="flex items-center gap-2.5">
                        <PersonAvatar login={u.login} src={u.avatarURL} />
                        <span className="min-w-0 max-w-[16rem] font-medium [overflow-wrap:anywhere]">{u.login}</span>
                        {u.self ? <Badge>you</Badge> : null}
                        {u.status === "disabled" ? <Badge tone="err">disabled</Badge> : null}
                      </span>
                    </TableCell>
                    <TableCell className="whitespace-normal">
                      <GrantSummary grants={u.grants} scopes={scopes} superAdmin={u.superAdmin} />
                    </TableCell>
                    <TableCell className="text-muted-foreground">{u.lastLogin}</TableCell>
                    <TableCell>
                      <div className="flex justify-end gap-1">
                        {!u.superAdmin ? (
                          <Button variant="outline" size="xs" onClick={() => setEditing(u)}>
                            Edit access
                          </Button>
                        ) : null}
                        {isSuperAdmin && u.status === "active" ? (
                          <ConfirmForm
                            action={"/settings/users/" + u.id + "/super-admin"}
                            fields={{ super_admin: String(!u.superAdmin) }}
                            message={
                              u.superAdmin
                                ? `Remove super admin from ${u.login}? They keep only the access granted individually.`
                                : `Make ${u.login} a super admin with full access to everything?`
                            }
                          >
                            {u.superAdmin ? "Remove super admin" : "Make super admin"}
                          </ConfirmForm>
                        ) : null}
                        {canManageAll && !u.self && (isSuperAdmin || !u.superAdmin) ? (
                          <ConfirmForm
                            action={"/settings/users/" + u.id + "/status"}
                            fields={{ status: u.status === "active" ? "disabled" : "active" }}
                            message={
                              u.status === "active"
                                ? `Disable ${u.login}? They are signed out immediately.`
                                : `Let ${u.login} sign in again?`
                            }
                            className={u.status === "active" ? "text-destructive hover:bg-destructive/10 hover:text-destructive" : ""}
                          >
                            {u.status === "active" ? "Disable" : "Enable"}
                          </ConfirmForm>
                        ) : null}
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>

        <Section title="Pending invitations" description="Access starts with the first sign-in of the invited account.">
          {invitations.length === 0 ? (
            <Empty icon={MailPlus}>No pending invitations.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>GitHub username</TableHead>
                  <TableHead>access</TableHead>
                  <TableHead>invited</TableHead>
                  <TableHead className="w-24" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {invitations.map((inv) => (
                  <TableRow key={inv.id}>
                    <TableCell>
                      <span className="flex items-center gap-2.5">
                        <PersonAvatar login={inv.login} src={inv.avatarURL} />
                        <span className="min-w-0 max-w-[16rem] font-medium [overflow-wrap:anywhere]">{inv.login}</span>
                      </span>
                    </TableCell>
                    <TableCell className="whitespace-normal">
                      <GrantSummary grants={inv.grants} scopes={scopes} />
                    </TableCell>
                    <TableCell className="text-muted-foreground">{inv.created}</TableCell>
                    <TableCell className="text-right">
                      <ConfirmForm
                        action={"/settings/users/invitations/" + inv.id + "/revoke"}
                        message={`Revoke the invitation of ${inv.login}?`}
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      >
                        Revoke
                      </ConfirmForm>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>
      </div>

      <AccessSheet
        open={inviting}
        onClose={() => setInviting(false)}
        title="Invite by GitHub username"
        description="Pick what they can do. You can change it at any time."
        action="/settings/users/invitations"
        submit="Create invitation"
        editor={{ ...editor, initial: [] }}
      >
        <Field
          label="GitHub username"
          htmlFor="invite-login"
          hint="Verto does not send a message. Share this instance's address with them yourself."
        >
          <Input id="invite-login" name="login" placeholder="octocat" autoComplete="off" required autoFocus />
        </Field>
      </AccessSheet>
      {editing ? (
        <AccessSheet
          key={editing.id}
          open
          onClose={() => setEditing(null)}
          title={"Access of " + editing.login}
          description={
            <span className="inline-flex items-center gap-1.5">
              <ShieldCheck className="size-3.5" />
              Changes apply to their next request.
            </span>
          }
          action={"/settings/users/" + editing.id + "/grants"}
          submit="Save access"
          editor={{ ...editor, initial: editing.grants }}
        />
      ) : null}
    </Layout>
  );
}
