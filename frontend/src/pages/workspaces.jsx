import { useEffect, useState } from "react";
import { Link } from "@inertiajs/react";
import {
  Actions,
  Badge,
  Btn,
  Card,
  Code,
  Crumb,
  Dot,
  Empty,
  Field,
  Layout,
  PageCard,
  Sub,
  TD,
  TH,
  TRow,
  Table,
  inputClass,
} from "../components";
import { podLogURL, stateTone } from "../utils";

export function WorkspacesPage({ workspaces = [] }) {
  return (
    <Layout>
      {workspaces.length === 0 ? (
        <Empty>
          No workspaces yet. Workspaces group the projects of one company on one cluster.
        </Empty>
      ) : null}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {workspaces.map((ws) => (
          <Card key={ws.Name}>
            <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
              <Link
                href={"/workspaces/" + ws.Name}
                className="inline-flex items-center text-ink hover:text-brand-dark"
              >
                <Dot tone={ws.AppCount > 0 ? "ok" : ""} />
                {ws.Name}
              </Link>
              <Badge>{ws.Cluster}</Badge>
            </h3>
            <Sub>{ws.AppCount} projects</Sub>
          </Card>
        ))}
        <Link
          href="/workspaces/new"
          className="flex min-h-24 items-center justify-center gap-1.5 rounded-xl border border-dashed border-line px-5 py-4 text-sm font-semibold text-dim transition hover:border-brand hover:text-brand-dark"
        >
          <span className="text-base">＋</span> Add workspace
        </Link>
      </div>
    </Layout>
  );
}

export function WorkspacePage({ ws, apps = [], domainOptions = [] }) {
  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <b>{ws.Name}</b> <Badge>{ws.Cluster}</Badge>
      </Crumb>
      <Actions className="mb-3">
        <Btn small href={"/workspaces/" + ws.Name + "/health"}>
          Health
        </Btn>
        <Btn small href={"/workspaces/" + ws.Name + "/shared"}>
          Shared services
        </Btn>
      </Actions>
      <Card className="mb-4">
        <h3 className="mb-1 text-[15px] font-semibold">Default domain</h3>
        <div className="mb-2.5 text-xs text-dim">
          Automatic hostnames use <Code>{ws.BaseDomain}</Code> (
          <Code>{"<project>-<environment>-<cluster>." + ws.BaseDomain}</Code>). Change it to
          another registry domain (domains are shared across clusters); the new host is picked up on
          the next deploy.
        </div>
        <form
          method="post"
          action={"/workspaces/" + ws.Name + "/domain"}
          className="flex flex-wrap items-center gap-2.5"
        >
          <select
            name="base_domain"
            required
            autoComplete="off"
            defaultValue={ws.BaseDomain}
            className={inputClass + " min-w-64"}
          >
            <option value="">Select a registered domain…</option>
            {domainOptions.map((d) => (
              <option key={d} value={d}>
                {d === ws.BaseDomain ? d + "  (current)" : d}
              </option>
            ))}
          </select>
          <button type="submit" className="rounded-md border border-line bg-white px-3.5 py-2 text-sm font-medium text-ink transition hover:bg-canvas">
            Use domain
          </button>
        </form>
      </Card>
      {apps.length === 0 ? <Empty>No projects in this workspace yet.</Empty> : null}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {apps.map((app) => (
          <Card key={app.Name}>
            <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
              <Link
                href={"/workspaces/" + ws.Name + "/apps/" + app.Name}
                className="inline-flex items-center text-ink hover:text-brand-dark"
              >
                <Dot tone="ok" />
                {app.Name}
              </Link>
            </h3>
            <Sub>
              {app.Repo} · {app.EnvCount} environments
            </Sub>
          </Card>
        ))}
        <Link
          href={"/workspaces/" + ws.Name + "/apps/new"}
          className="flex min-h-24 items-center justify-center gap-1.5 rounded-xl border border-dashed border-line px-5 py-4 text-sm font-semibold text-dim transition hover:border-brand hover:text-brand-dark"
        >
          <span className="text-base">＋</span> Add project
        </Link>
      </div>
    </Layout>
  );
}

export function NewWorkspaceForm({ clusters = [], domains = [] }) {
  const [owners, setOwners] = useState([]);

  useEffect(() => {
    let active = true;
    fetch("/github/owners")
      .then((r) => (r.ok ? r.json() : []))
      .then((list) => {
        if (active && Array.isArray(list)) setOwners(list);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <b>New workspace</b>
      </Crumb>
      <form method="post" action="/workspaces/preview" className="max-w-lg rounded-xl border border-line bg-white p-5 shadow-sm">
        <h3 className="mb-2.5 text-[15px] font-semibold">Create workspace</h3>
        <Field
          label="Name"
          htmlFor="name"
          hint="Your GitHub realms (login + organizations) are suggested as the workspace name."
        >
          <input
            id="name"
            name="name"
            required
            placeholder="company-a"
            autoComplete="off"
            list="gh-owners"
            className={inputClass}
          />
        </Field>
        <datalist id="gh-owners">
          {owners.map((o) => (
            <option key={o.login} value={o.login} label={o.type === "org" ? "organization" : "user"} />
          ))}
        </datalist>
        <Field
          label="Cluster"
          htmlFor="cluster"
          hint={
            <>
              Only clusters with a registered agent appear here (see{" "}
              <Link href="/clusters" className="text-info hover:underline">
                Clusters
              </Link>
              ).
            </>
          }
        >
          <select id="cluster" name="cluster" required autoComplete="off" defaultValue="" className={inputClass}>
            <option value="">Select a registered cluster…</option>
            {clusters.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </Field>
        <Field
          label="Base domain"
          htmlFor="base_domain"
          hint={
            <>
              Only domains pre-registered under{" "}
              <Link href="/settings/domains" className="text-info hover:underline">
                Domains
              </Link>{" "}
              appear here; any registered domain works on any cluster.
            </>
          }
        >
          <select id="base_domain" name="base_domain" required autoComplete="off" defaultValue="" className={inputClass}>
            <option value="">Select a registered domain…</option>
            {domains.map((d) => (
              <option key={d} value={d}>
                {d}
              </option>
            ))}
          </select>
        </Field>
        {clusters.length === 0 || domains.length === 0 ? (
          <div className="mb-2.5 text-xs text-dim">
            ⚠ Register an agent (Clusters) and add a base domain (
            <Link href="/settings/domains" className="text-info hover:underline">
              Domains
            </Link>
            ) first — workspaces can only use pre-registered values.
          </div>
        ) : null}
        <Actions>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
          >
            Review
          </button>
        </Actions>
      </form>
    </Layout>
  );
}

export function ConfirmWorkspace({ name, cluster, baseDomain }) {
  return (
    <Layout>
      <Crumb>
        <Link href="/workspaces/new">‹ New workspace</Link> / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-lg">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm creation</h3>
        <div className="mb-3 text-xs text-dim">This will create:</div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">name</TD>
              <TD>
                <Code>{name}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">cluster</TD>
              <TD>
                <Code>{cluster}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">base domain</TD>
              <TD>
                <Code>{baseDomain}</Code>
              </TD>
            </TRow>
          </tbody>
        </Table>
        <form method="post" action="/workspaces">
          <input type="hidden" name="name" value={name} />
          <input type="hidden" name="cluster" value={cluster} />
          <input type="hidden" name="base_domain" value={baseDomain} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm creation
            </button>
            <Btn href="/workspaces/new">Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function SharedServicesPage({ view }) {
  const v = view;
  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <Link href={"/workspaces/" + v.Workspace}>{v.Workspace}</Link>{" "}
        / <b>Shared services</b> <Badge>{v.Cluster}</Badge>
      </Crumb>
      <Card className="mb-4">
        <h3 className="mb-2.5 text-[15px] font-semibold">Shared services</h3>
        <div className="mb-2 text-xs text-dim">
          Provisioned PostgreSQL, Redis and S3 resources across this workspace&apos;s apps and
          environments. Browsers connect with each environment&apos;s own scoped credentials.
        </div>
        {!v.Services || v.Services.length === 0 ? (
          <Empty>No shared services provisioned in this workspace yet.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>app</TH>
                <TH>env</TH>
                <TH>kind</TH>
                <TH>name</TH>
                <TH>ref</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {v.Services.map((svc, i) => (
                <TRow key={i}>
                  <TD className="font-mono text-xs">
                    <a href={svc.EnvURL} className="text-info hover:underline">
                      {svc.App} · {svc.Env}
                    </a>
                  </TD>
                  <TD>{svc.Env}</TD>
                  <TD>{svc.Kind}</TD>
                  <TD>
                    <Code>{svc.Name}</Code>
                  </TD>
                  <TD className="font-mono text-xs">{svc.Ref}</TD>
                  <TD>
                    {svc.BrowseURL ? (
                      <a href={svc.BrowseURL} className="text-info hover:underline">
                        browse ›
                      </a>
                    ) : null}
                  </TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </Layout>
  );
}

export function WorkspaceHealthPage({ view }) {
  const v = view;
  const graph = v.Graph || { HasData: false, Nodes: [], Edges: [] };
  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <Link href={"/workspaces/" + v.Workspace}>{v.Workspace}</Link>{" "}
        / <b>Health</b> <Badge>{v.Cluster}</Badge>
      </Crumb>
      <Actions className="mb-3">
        <Btn small href={"/workspaces/" + v.Workspace + "/shared"}>
          Shared services
        </Btn>
      </Actions>
      <PageCard title="Dependency map">
        {(v.RecipeErrors || []).map((re, i) => (
          <div key={i} className="text-xs text-warn">
            {re}
          </div>
        ))}
        {!graph.HasData ? (
          <Empty>No projects in this workspace yet.</Empty>
        ) : (
          <>
            <div className="mt-2.5 overflow-x-auto">
              <svg
                viewBox={"0 0 " + graph.Width + " " + graph.Height}
                width={graph.Width}
                height={graph.Height}
                role="img"
                aria-label="dependency graph"
              >
                {(graph.Edges || []).map((e, i) => (
                  <line
                    key={"e" + i}
                    x1={e.X1}
                    y1={e.Y1}
                    x2={e.X2}
                    y2={e.Y2}
                    stroke="#98a2b3"
                    strokeWidth="1.5"
                  />
                ))}
                {(graph.Nodes || []).map((n, i) => (
                  <g key={"n" + i}>
                    <rect x={n.X} y={n.Y} width="160" height="32" rx="7" fill={n.Fill} stroke={n.Stroke} />
                    <text
                      x={n.TX}
                      y={n.TY}
                      textAnchor="middle"
                      fontSize="12.5"
                      fontFamily="system-ui,sans-serif"
                      fill="#232429"
                    >
                      {n.Label}
                    </text>
                  </g>
                ))}
              </svg>
            </div>
            {v.EdgeLabels && v.EdgeLabels.length > 0 ? (
              <Table className="mt-2.5">
                <thead>
                  <tr>
                    <TH>dependency</TH>
                  </tr>
                </thead>
                <tbody>
                  {v.EdgeLabels.map((e, i) => (
                    <TRow key={i}>
                      <TD className="font-mono text-xs text-ink">{e.Text}</TD>
                    </TRow>
                  ))}
                </tbody>
              </Table>
            ) : (
              <Sub>No depends_on entries yet and no %VERTO_*% placeholders inferred.</Sub>
            )}
            <Sub>
              Edges come from <Code>depends_on</Code> in each app&apos;s recipe and from shared
              services inferred from <Code>%VERTO_DATABASE%</Code>, <Code>%VERTO_REDIS%</Code> and{" "}
              <Code>%VERTO_S3_*%</Code> placeholders in manifests or environment variables.
            </Sub>
          </>
        )}
      </PageCard>
      <PageCard title="Deployments">
        {!v.Deploys || v.Deploys.length === 0 ? (
          <Empty>No deploys in this workspace yet.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>sha</TH>
                <TH>app</TH>
                <TH>env</TH>
                <TH>state</TH>
                <TH>actor</TH>
                <TH>when</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {v.Deploys.map((d) => (
                <TRow key={d.ID}>
                  <TD className="font-mono text-xs text-ink">{d.SHA}</TD>
                  <TD>{d.App}</TD>
                  <TD>{d.Env}</TD>
                  <TD>
                    <Dot tone={stateTone(d.State)} />
                    {d.State}
                  </TD>
                  <TD>{d.Actor}</TD>
                  <TD>{d.When}</TD>
                  <TD>
                    <Link href={"/deploys/" + d.ID} className="text-info hover:underline">
                      open ›
                    </Link>
                  </TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
      </PageCard>
      <PageCard title="Events">
        {!v.Events || v.Events.length === 0 ? (
          <Empty>No deploy events in this workspace yet.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>stage</TH>
                <TH>app</TH>
                <TH>env</TH>
                <TH>sha</TH>
                <TH>detail</TH>
                <TH>when</TH>
              </tr>
            </thead>
            <tbody>
              {v.Events.map((ev, i) => (
                <TRow key={i}>
                  <TD className="font-mono text-xs text-ink">{ev.Stage}</TD>
                  <TD>{ev.App}</TD>
                  <TD>{ev.Env}</TD>
                  <TD>{ev.SHA}</TD>
                  <TD>{ev.Detail}</TD>
                  <TD>{ev.When}</TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
      </PageCard>
    </Layout>
  );
}

export { podLogURL };
