import { useEffect, useState } from "react";
import { Link } from "@inertiajs/react";
import {
  Activity,
  ArrowRight,
  ArrowUpRight,
  Boxes,
  Database,
  Plus,
  Server,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  Actions,
  Badge,
  ButtonLink,
  Code,
  Dot,
  Empty,
  Field,
  Layout,
  PageBreadcrumb,
  Section,
  SelectBox,
  Sub,
  WarnBanner,
} from "../components";
import { podLogURL, stateTone } from "../utils";

export function WorkspacesPage({ workspaces = [] }) {
  return (
    <Layout>
      <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold tracking-tight">Workspaces</h2>
          <p className="text-sm text-muted-foreground">
            Group the projects of one company on one cluster.
          </p>
        </div>
        <ButtonLink href="/workspaces/new" size="sm">
          <Plus />
          Add workspace
        </ButtonLink>
      </div>

      {workspaces.length === 0 ? (
        <Empty icon={Boxes} className="mb-4">
          No workspaces yet. Workspaces group the projects of one company on one cluster.
        </Empty>
      ) : null}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {workspaces.map((ws) => (
          <Link
            key={ws.Name}
            href={"/workspaces/" + ws.Name}
            className="group block rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Card className="h-full gap-3 transition-all group-hover:-translate-y-0.5 group-hover:shadow-md group-hover:ring-primary/30">
              <CardHeader className="gap-2">
                <CardTitle className="flex min-w-0 items-center gap-2">
                  <Dot tone={ws.AppCount > 0 ? "ok" : ""} />
                  <span className="truncate">{ws.Name}</span>
                </CardTitle>
                <CardAction>
                  <Badge variant="outline" className="gap-1 font-mono text-[11px]">
                    <Server className="size-3" />
                    {ws.Cluster}
                  </Badge>
                </CardAction>
              </CardHeader>
              <CardContent className="flex items-center justify-between text-xs text-muted-foreground">
                <span className="inline-flex items-center gap-1.5">
                  <Boxes className="size-3.5" />
                  {ws.AppCount} {ws.AppCount === 1 ? "project" : "projects"}
                </span>
                <ArrowRight className="size-4 text-muted-foreground/50 transition-all group-hover:translate-x-0.5 group-hover:text-primary" />
              </CardContent>
            </Card>
          </Link>
        ))}
        <Link
          href="/workspaces/new"
          className="group flex min-h-[104px] flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border bg-muted/20 px-5 py-4 text-sm font-medium text-muted-foreground transition-colors outline-none hover:border-primary/50 hover:bg-primary/5 hover:text-primary focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className="flex size-8 items-center justify-center rounded-full border border-dashed border-current/30 bg-background transition-colors group-hover:border-primary/40">
            <Plus className="size-4" />
          </span>
          Add workspace
        </Link>
      </div>
    </Layout>
  );
}

export function WorkspacePage({ ws, apps = [], domainOptions = [] }) {
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current={ws.Name}>
        <Badge variant="outline" className="gap-1 font-mono text-[11px]">
          <Server className="size-3" />
          {ws.Cluster}
        </Badge>
      </PageBreadcrumb>

      <Actions className="mb-4">
        <ButtonLink href={"/workspaces/" + ws.Name + "/health"} variant="outline" size="sm">
          <Activity />
          Health
        </ButtonLink>
        <ButtonLink href={"/workspaces/" + ws.Name + "/shared"} variant="outline" size="sm">
          <Database />
          Shared services
        </ButtonLink>
      </Actions>

      <Section
        className="mb-5"
        title="Default domain"
        description={
          <>
            Automatic hostnames use <Code>{ws.BaseDomain}</Code> (
            <Code>{"<project>-<environment>-<cluster>." + ws.BaseDomain}</Code>). Change it to
            another registry domain (domains are shared across clusters); the new host is picked up
            on the next deploy.
          </>
        }
      >
        <form
          method="post"
          action={"/workspaces/" + ws.Name + "/domain"}
          className="flex flex-col gap-3 sm:flex-row sm:items-end"
        >
          <div className="grid flex-1 gap-2">
            <label htmlFor="base_domain" className="text-sm leading-none font-medium select-none">
              Base domain
            </label>
            <SelectBox
              id="base_domain"
              name="base_domain"
              required
              defaultValue={ws.BaseDomain}
              placeholder="Select a registered domain…"
              options={[...new Set([ws.BaseDomain, ...domainOptions])]
                .filter(Boolean)
                .map((d) => ({
                  value: d,
                  label: d === ws.BaseDomain ? d + " (current)" : d,
                }))}
            />
          </div>
          <Button type="submit" variant="outline">
            Use domain
          </Button>
        </form>
      </Section>

      {apps.length === 0 ? (
        <Empty icon={Boxes} className="mb-4">
          No projects in this workspace yet.
        </Empty>
      ) : null}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {apps.map((app) => (
          <Link
            key={app.Name}
            href={"/workspaces/" + ws.Name + "/apps/" + app.Name}
            className="group block rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Card className="h-full gap-2 transition-all group-hover:-translate-y-0.5 group-hover:shadow-md group-hover:ring-primary/30">
              <CardHeader className="gap-1.5">
                <CardTitle className="flex items-center gap-2">
                  <Dot tone="ok" />
                  <span className="truncate">{app.Name}</span>
                </CardTitle>
                <CardDescription className="truncate">
                  {app.Repo} · {app.EnvCount} {app.EnvCount === 1 ? "environment" : "environments"}
                </CardDescription>
              </CardHeader>
            </Card>
          </Link>
        ))}
        <Link
          href={"/workspaces/" + ws.Name + "/apps/new"}
          className="group flex min-h-[88px] flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border bg-muted/20 px-5 py-4 text-sm font-medium text-muted-foreground transition-colors outline-none hover:border-primary/50 hover:bg-primary/5 hover:text-primary focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className="flex size-8 items-center justify-center rounded-full border border-dashed border-current/30 bg-background transition-colors group-hover:border-primary/40">
            <Plus className="size-4" />
          </span>
          Add project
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
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="New workspace" />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Create workspace</CardTitle>
          <CardDescription>Group the projects of one company on one cluster.</CardDescription>
        </CardHeader>
        <CardContent>
          <form method="post" action="/workspaces/preview" className="grid gap-4">
            <Field
              label="Name"
              htmlFor="name"
              hint="Your GitHub realms (login + organizations) are suggested as the workspace name."
            >
              <Input
                id="name"
                name="name"
                required
                placeholder="company-a"
                autoComplete="off"
                list="gh-owners"
              />
            </Field>
            <datalist id="gh-owners">
              {owners.map((o) => (
                <option
                  key={o.login}
                  value={o.login}
                  label={o.type === "org" ? "organization" : "user"}
                />
              ))}
            </datalist>

            <Field
              label="Cluster"
              htmlFor="cluster"
              hint={
                <>
                  Only clusters with a registered agent appear here (see{" "}
                  <Link href="/clusters" className="font-medium text-primary underline-offset-4 hover:underline">
                    Clusters
                  </Link>
                  ).
                </>
              }
            >
              <SelectBox
                id="cluster"
                name="cluster"
                required
                placeholder="Select a registered cluster…"
                options={clusters.map((c) => ({ value: c, label: c }))}
              />
            </Field>

            <Field
              label="Base domain"
              htmlFor="base_domain"
              hint={
                <>
                  Only domains pre-registered under{" "}
                  <Link
                    href="/settings/domains"
                    className="font-medium text-primary underline-offset-4 hover:underline"
                  >
                    Domains
                  </Link>{" "}
                  appear here; any registered domain works on any cluster.
                </>
              }
            >
              <SelectBox
                id="base_domain"
                name="base_domain"
                required
                placeholder="Select a registered domain…"
                options={domains.map((d) => ({ value: d, label: d }))}
              />
            </Field>

            {clusters.length === 0 || domains.length === 0 ? (
              <WarnBanner>
                Register an agent (Clusters) and add a base domain (
                <Link href="/settings/domains" className="font-medium underline underline-offset-2">
                  Domains
                </Link>
                ) first — workspaces can only use pre-registered values.
              </WarnBanner>
            ) : null}

            <Actions>
              <Button type="submit">Review</Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmWorkspace({ name, cluster, baseDomain }) {
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: "New workspace", href: "/workspaces/new" }]}
        current="Confirm"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Confirm creation</CardTitle>
          <CardDescription>This will create:</CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-36 font-mono text-xs text-muted-foreground">name</TableCell>
                <TableCell>
                  <Code>{name}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">cluster</TableCell>
                <TableCell>
                  <Code>{cluster}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">base domain</TableCell>
                <TableCell>
                  <Code>{baseDomain}</Code>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <form method="post" action="/workspaces">
            <input type="hidden" name="name" value={name} />
            <input type="hidden" name="cluster" value={cluster} />
            <input type="hidden" name="base_domain" value={baseDomain} />
            <Actions>
              <Button type="submit">Confirm creation</Button>
              <ButtonLink href="/workspaces/new" variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function SharedServicesPage({ view }) {
  const v = view;
  const clusterServices = v.ClusterServices || [];
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: v.Workspace, href: "/workspaces/" + v.Workspace },
        ]}
        current="Shared services"
      >
        <Badge variant="outline" className="font-mono text-[11px]">
          {v.Cluster}
        </Badge>
      </PageBreadcrumb>
      <div className="space-y-4">
        <Section
          title="Provisioned shared services"
          description="PostgreSQL, Redis and S3 resources provisioned across this workspace's apps and environments, with the backing provider layer (In-Cluster vs External)."
          action={
            <ButtonLink href="/settings/services" variant="outline" size="sm">
              Manage service providers
            </ButtonLink>
          }
        >
          {!v.Services || v.Services.length === 0 ? (
            <Empty icon={Database}>No shared services provisioned in this workspace yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>app</TableHead>
                  <TableHead>env</TableHead>
                  <TableHead>kind</TableHead>
                  <TableHead>layer / provider</TableHead>
                  <TableHead>name</TableHead>
                  <TableHead>ref</TableHead>
                  <TableHead className="w-20" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {v.Services.map((svc, i) => (
                  <TableRow key={i}>
                    <TableCell>
                      <Link
                        href={svc.EnvURL}
                        className="font-medium text-primary underline-offset-4 hover:underline"
                      >
                        {svc.App} · {svc.Env}
                      </Link>
                    </TableCell>
                    <TableCell>{svc.Env}</TableCell>
                    <TableCell>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {svc.Kind}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge
                          tone={
                            svc.ProviderScope === "in_cluster"
                              ? "brand"
                              : svc.ProviderScope === "external"
                                ? "auto"
                                : ""
                          }
                        >
                          {svc.ProviderScope === "in_cluster"
                            ? "In-Cluster"
                            : svc.ProviderScope === "external"
                              ? "External"
                              : "Central env"}
                        </Badge>
                        {svc.ProviderName ? (
                          <span className="font-mono text-xs text-muted-foreground">
                            {svc.ProviderName}
                          </span>
                        ) : null}
                      </div>
                    </TableCell>
                    <TableCell>
                      <Code>{svc.Name}</Code>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{svc.Ref}</TableCell>
                    <TableCell className="text-right">
                      {svc.BrowseURL ? (
                        <Button asChild variant="ghost" size="xs">
                          <Link href={svc.BrowseURL}>
                            browse
                            <ArrowUpRight />
                          </Link>
                        </Button>
                      ) : null}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>

        <Section
          title={`Active providers on ${v.Cluster}`}
          description="Cluster-local (In-Cluster) and shared (External) providers resolved for this workspace's cluster."
        >
          {clusterServices.length === 0 ? (
            <Sub>
              No 2-layer providers configured for <Code>{v.Cluster}</Code> yet.
            </Sub>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>service</TableHead>
                  <TableHead>provider</TableHead>
                  <TableHead>layer</TableHead>
                  <TableHead>endpoint / secret ref</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {clusterServices.map((cs) => (
                  <TableRow key={cs.id} className={cs.overridden ? "opacity-55" : ""}>
                    <TableCell>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {cs.kind_label}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {cs.name}
                      {cs.overridden ? (
                        <span className="ml-1.5 text-[11px] text-muted-foreground">
                          (overridden)
                        </span>
                      ) : null}
                    </TableCell>
                    <TableCell>
                      <Badge tone={cs.scope === "in_cluster" ? "brand" : "auto"}>
                        {cs.scope === "in_cluster" ? "In-Cluster" : "External"}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs">
                      {cs.endpoint || "—"}
                      {cs.secret_ref ? (
                        <span className="ml-2 text-muted-foreground">
                          secret: <Code>{cs.secret_ref}</Code>
                        </span>
                      ) : null}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>
      </div>
    </Layout>
  );
}

export function WorkspaceHealthPage({ view }) {
  const v = view;
  const graph = v.Graph || { HasData: false, Nodes: [], Edges: [] };
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: v.Workspace, href: "/workspaces/" + v.Workspace },
        ]}
        current="Health"
      >
        <Badge variant="outline" className="font-mono text-[11px]">
          {v.Cluster}
        </Badge>
      </PageBreadcrumb>

      <Actions className="mb-4">
        <ButtonLink
          href={"/workspaces/" + v.Workspace + "/shared"}
          variant="outline"
          size="sm"
        >
          <Database />
          Shared services
        </ButtonLink>
      </Actions>

      <div className="space-y-4">
        <Section title="Dependency map">
          {(v.RecipeErrors || []).map((re, i) => (
            <div key={i} className="mb-2 text-xs text-amber-700">
              {re}
            </div>
          ))}
          {!graph.HasData ? (
            <Empty icon={Boxes}>No projects in this workspace yet.</Empty>
          ) : (
            <>
              <div className="overflow-x-auto rounded-lg border bg-muted/20 p-3">
                <svg
                  viewBox={"0 0 " + graph.Width + " " + graph.Height}
                  width={graph.Width}
                  height={graph.Height}
                  role="img"
                  aria-label="dependency graph"
                  className="mx-auto max-w-none"
                >
                  {(graph.Edges || []).map((e, i) => (
                    <line
                      key={"e" + i}
                      x1={e.X1}
                      y1={e.Y1}
                      x2={e.X2}
                      y2={e.Y2}
                      stroke="var(--border)"
                      strokeWidth="1.5"
                    />
                  ))}
                  {(graph.Nodes || []).map((n, i) => (
                    <g key={"n" + i}>
                      <rect
                        x={n.X}
                        y={n.Y}
                        width="160"
                        height="32"
                        rx="8"
                        fill="#ffffff"
                        stroke={n.Stroke}
                      />
                      <text
                        x={n.TX}
                        y={n.TY}
                        textAnchor="middle"
                        fontSize="12.5"
                        fontFamily="var(--font-sans)"
                        fill="#1b1b1e"
                      >
                        {n.Label}
                      </text>
                    </g>
                  ))}
                </svg>
              </div>
              {v.EdgeLabels && v.EdgeLabels.length > 0 ? (
                <Table className="mt-3">
                  <TableHeader>
                    <TableRow>
                      <TableHead>dependency</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {v.EdgeLabels.map((e, i) => (
                      <TableRow key={i}>
                        <TableCell className="font-mono text-xs">{e.Text}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              ) : (
                <div className="mt-3">
                  <Sub>No depends_on entries yet and no %VERTO_*% placeholders inferred.</Sub>
                </div>
              )}
              <div className="mt-3">
                <Sub>
                  Edges come from <Code>depends_on</Code> in each app&apos;s recipe and from shared
                  services inferred from <Code>%VERTO_DATABASE%</Code>, <Code>%VERTO_REDIS%</Code>{" "}
                  and <Code>%VERTO_S3_*%</Code> placeholders in manifests or environment
                  variables.
                </Sub>
              </div>
            </>
          )}
        </Section>

        <Section title="Deployments">
          {!v.Deploys || v.Deploys.length === 0 ? (
            <Empty>No deploys in this workspace yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>sha</TableHead>
                  <TableHead>app</TableHead>
                  <TableHead>env</TableHead>
                  <TableHead>state</TableHead>
                  <TableHead>actor</TableHead>
                  <TableHead>when</TableHead>
                  <TableHead className="w-16" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {v.Deploys.map((d) => (
                  <TableRow key={d.ID}>
                    <TableCell className="font-mono text-xs">{d.SHA}</TableCell>
                    <TableCell>{d.App}</TableCell>
                    <TableCell>{d.Env}</TableCell>
                    <TableCell>
                      <span className="inline-flex items-center gap-1.5">
                        <Dot tone={stateTone(d.State)} />
                        {d.State}
                      </span>
                    </TableCell>
                    <TableCell>{d.Actor}</TableCell>
                    <TableCell className="text-muted-foreground">{d.When}</TableCell>
                    <TableCell className="text-right">
                      <Button asChild variant="ghost" size="xs">
                        <Link href={"/deploys/" + d.ID}>
                          open
                          <ArrowRight />
                        </Link>
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>

        <Section title="Events">
          {!v.Events || v.Events.length === 0 ? (
            <Empty>No deploy events in this workspace yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>stage</TableHead>
                  <TableHead>app</TableHead>
                  <TableHead>env</TableHead>
                  <TableHead>sha</TableHead>
                  <TableHead>detail</TableHead>
                  <TableHead>when</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {v.Events.map((ev, i) => (
                  <TableRow key={i}>
                    <TableCell className="font-mono text-xs">{ev.Stage}</TableCell>
                    <TableCell>{ev.App}</TableCell>
                    <TableCell>{ev.Env}</TableCell>
                    <TableCell className="font-mono text-xs">{ev.SHA}</TableCell>
                    <TableCell>{ev.Detail}</TableCell>
                    <TableCell className="text-muted-foreground">{ev.When}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>
      </div>
    </Layout>
  );
}

export { podLogURL };
