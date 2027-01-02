import { useEffect, useState } from "react";
import { Link } from "@inertiajs/react";
import {
  Activity,
  ArrowRight,
  ArrowUpRight,
  Boxes,
  ChartLine,
  Database,
  GitBranch,
  KeyRound,
  Plus,
  Plug,
  RefreshCw,
  Shield,
  Trash2,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Separator } from "@/components/ui/separator";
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
import { phaseTone, stateTone } from "../utils";

export function AppPage({ wsName, appName, repo, envs = [] }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: wsName, href: "/workspaces/" + wsName },
        ]}
        current={appName}
      />

      <Card className="mb-4">
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2">
            <Dot tone="ok" />
            <span>{appName}</span>
          </CardTitle>
          <CardDescription className="flex items-center gap-1.5 font-mono text-xs">
            <GitBranch className="size-3.5" />
            repo {repo}
          </CardDescription>
          <CardAction>
            <ButtonLink href={base + "/tokens"} variant="outline" size="sm">
              <KeyRound />
              Deploy tokens
            </ButtonLink>
          </CardAction>
        </CardHeader>
      </Card>

      <Section title="Environments">
        {envs.length === 0 ? (
          <Empty icon={LayersIcon} className="mb-4">
            No environments yet.
          </Empty>
        ) : null}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {envs.map((env) => (
            <Link
              key={env.ID}
              href={base + "/environments/" + env.Name}
              className="group block rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Card className="h-full gap-3 transition-all group-hover:-translate-y-0.5 group-hover:shadow-md group-hover:ring-primary/30">
                <CardHeader className="gap-2">
                  <CardTitle className="flex flex-wrap items-center gap-2">
                    <Dot tone={stateTone(env.LatestState)} />
                    <span>{env.Name}</span>
                    <Badge tone={env.Mode}>{env.Mode}</Badge>
                  </CardTitle>
                  <CardDescription className="font-mono text-xs">
                    ns {env.Namespace}
                  </CardDescription>
                </CardHeader>
                {env.LatestSHA ? (
                  <CardContent>
                    <div className="rounded-lg border bg-muted/40 px-3 py-2 text-xs">
                      <div className="font-mono text-foreground">
                        {env.LatestSHA} · {env.LatestState}
                      </div>
                      <div className="mt-0.5 text-[11px] text-muted-foreground">
                        {env.LatestWhen}
                      </div>
                    </div>
                  </CardContent>
                ) : null}
              </Card>
            </Link>
          ))}
          <Link
            href={base + "/environments/new"}
            className="group flex min-h-[104px] flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border bg-muted/20 px-5 py-4 text-sm font-medium text-muted-foreground transition-colors outline-none hover:border-primary/50 hover:bg-primary/5 hover:text-primary focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span className="flex size-8 items-center justify-center rounded-full border border-dashed border-current/30 bg-background transition-colors group-hover:border-primary/40">
              <Plus className="size-4" />
            </span>
            Add environment
          </Link>
        </div>
      </Section>
    </Layout>
  );
}

// Lazily resolves a small icon helper used only in the empty state above.
function LayersIcon(props) {
  return <Boxes {...props} />;
}

export function EnvironmentPage({
  wsName,
  appName,
  env,
  resources = [],
  access,
  integrations = [],
  domains = [],
  variables = [],
  secrets,
  health,
  metricViews = [],
  deploys = [],
}) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + env.Name;
  const a = access || {};
  const s = secrets || {};
  const h = health || {};
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: wsName, href: "/workspaces/" + wsName },
          { label: appName, href: "/workspaces/" + wsName + "/apps/" + appName },
        ]}
        current={env.Name}
      >
        <Badge variant="outline" className="font-mono text-[11px]">
          ns {env.Namespace}
        </Badge>
      </PageBreadcrumb>

      <div className="space-y-4">
        <Section
          title="Provisioned data"
          description={
            <>
              Credentials are injected as the <Code>verto-managed</Code> Secret at deploy time.
            </>
          }
        >
          {resources.length === 0 ? (
            <Empty icon={Database}>
              No managed resources for this environment yet (configure the admin endpoints on the
              central to enable provisioning).
            </Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>resource</TableHead>
                  <TableHead>name</TableHead>
                  <TableHead>ref</TableHead>
                  <TableHead className="w-20" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {resources.map((res, i) => (
                  <TableRow key={i}>
                    <TableCell>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {res.Kind}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <Code>{res.Name}</Code>
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">
                      {res.Ref}
                    </TableCell>
                    <TableCell className="text-right">
                      {res.BrowseURL ? (
                        <Button asChild variant="ghost" size="xs">
                          <Link href={res.BrowseURL}>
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
          title="Domains"
          action={
            <ButtonLink href={envBase + "/domains/new"} variant="outline" size="sm">
              <Plus />
              Add domain
            </ButtonLink>
          }
        >
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>host</TableHead>
                <TableHead>path</TableHead>
                <TableHead className="w-24" />
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow>
                <TableCell>
                  <Code>{a.Hostname}</Code>
                </TableCell>
                <TableCell className="font-mono text-xs">/</TableCell>
                <TableCell className="text-right">
                  <Badge variant="outline" className="text-[11px]">
                    automatic
                  </Badge>
                </TableCell>
              </TableRow>
              {domains.map((d) => (
                <TableRow key={d.ID}>
                  <TableCell>
                    <Code>{d.Host}</Code>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{d.Path}</TableCell>
                  <TableCell className="text-right">
                    <Button asChild variant="ghost" size="xs" className="text-destructive hover:bg-destructive/10 hover:text-destructive">
                      <Link href={envBase + "/domains/" + d.ID + "/delete"}>remove</Link>
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <div className="mt-3">
            <Sub>
              At deploy time the central generates a <Code>networking.k8s.io/v1</Code> Ingress
              routing these hosts/paths to the recipe&apos;s Service. Point custom domain DNS at the
              cluster ingress; TLS is handled by the cluster/Cloudflare.
            </Sub>
          </div>
        </Section>

        <Section
          title="Access"
          action={
            <ButtonLink href={envBase + "/access"} variant="outline" size="sm">
              <Shield />
              Configure access
            </ButtonLink>
          }
        >
          <Table>
            <TableBody>
              <TableRow>
                <TableCell className="w-44 font-mono text-xs text-muted-foreground">
                  hostname
                </TableCell>
                <TableCell>
                  <Code>{a.Hostname}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">provider</TableCell>
                <TableCell>
                  <Badge variant="outline" className="font-mono text-[11px]">
                    {a.Provider}
                  </Badge>
                </TableCell>
              </TableRow>
              {a.AllowedEmails ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">allowed</TableCell>
                  <TableCell>
                    <Code>{a.AllowedEmails}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
            </TableBody>
          </Table>
          {a.Provider !== "public" && a.AppID ? (
            <div className="mt-3">
              <Sub>
                Cloudflare Access app <Code>{a.AppID}</Code>
              </Sub>
            </div>
          ) : null}
        </Section>

        <Section title="Integrations">
          {integrations.length === 0 ? (
            <Empty icon={Plug}>
              No integration values yet (configure GlitchTip on the central to get a
              per-environment DSN).
            </Empty>
          ) : (
            <>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>integration</TableHead>
                    <TableHead>external id</TableHead>
                    <TableHead>value</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {integrations.map((inItem, i) => (
                    <TableRow key={i}>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {inItem.Kind}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <Code>{inItem.ExternalID}</Code>
                      </TableCell>
                      <TableCell>
                        <Code>{inItem.Value}</Code>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              <div className="mt-3">
                <Sub>
                  Values are injected in the <Code>verto-managed</Code> Secret (
                  <Code>SENTRY_DSN</Code>) and as <Code>%VERTO_SENTRY_DSN%</Code>.
                </Sub>
              </div>
            </>
          )}
        </Section>

        <Section title="Variables">
          {variables.length === 0 ? (
            <Empty icon={KeyRound}>No variables for this environment yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>variable</TableHead>
                  <TableHead>value</TableHead>
                  <TableHead>updated</TableHead>
                  <TableHead className="w-20" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {variables.map((v) => (
                  <TableRow key={v.Key}>
                    <TableCell>
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        <Code>{v.Key}</Code>
                        {v.Runtime ? (
                          <Badge variant="outline" className="text-[11px]">
                            runtime
                          </Badge>
                        ) : null}
                      </span>
                    </TableCell>
                    <TableCell>
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        <Code>{v.Value}</Code>
                        {v.Resolved ? (
                          <>
                            <span className="text-muted-foreground">→</span>
                            <Code>{v.Resolved}</Code>
                          </>
                        ) : null}
                      </span>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{v.Updated}</TableCell>
                    <TableCell className="text-right">
                      <form method="post" action={envBase + "/variables/delete"} className="inline">
                        <input type="hidden" name="key" value={v.Key} />
                        <Button
                          type="submit"
                          variant="ghost"
                          size="xs"
                          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        >
                          <Trash2 />
                          Delete
                        </Button>
                      </form>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          <form
            method="post"
            action={envBase + "/variables"}
            className="mt-4 grid gap-3 border-t pt-4 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)_auto] sm:items-end"
          >
            <Field label="Key" htmlFor="var-key">
              <Input id="var-key" name="key" placeholder="LOG_LEVEL" autoComplete="off" required />
            </Field>
            <Field label="Value" htmlFor="var-value">
              <Input
                id="var-value"
                name="value"
                placeholder="info or %VERTO_DATABASE%"
                autoComplete="off"
              />
            </Field>
            <Button type="submit">Save variable</Button>
          </form>
          <div className="mt-3">
            <Sub>
              Variables are injected into the <Code>verto-managed</Code> Secret at deploy time.{" "}
              <Code>%VERTO_*%</Code> placeholders are resolved. Keys starting with <Code>VERTO_</Code>{" "}
              and keys managed by the Secret are reserved. Keys starting with{" "}
              <Code>NEXT_PUBLIC_</Code> (badge <Code>runtime</Code>) are additionally written to the
              generated <Code>env.js</Code> ConfigMap and served to the browser at runtime — no
              rebuild required.
            </Sub>
          </div>
        </Section>

        <Section
          title="Health"
          action={
            <form method="post" action={envBase + "/health/refresh"}>
              <Button type="submit" variant="outline" size="sm">
                <RefreshCw />
                Refresh health
              </Button>
            </form>
          }
        >
          {!h.AgentOnline ? (
            <div className="mb-3">
              <WarnBanner>
                agent for this cluster is offline — snapshots resume when it reconnects
              </WarnBanner>
            </div>
          ) : null}
          {h.Error ? (
            <Sub className="text-destructive">health error: {h.Error}</Sub>
          ) : !h.HasData ? (
            <Empty icon={Activity}>
              No health snapshot yet — click Refresh health to read pods, restarts and events via
              the agent.
            </Empty>
          ) : (
            <>
              <Sub className="mb-3">
                live snapshot {h.Updated} · {(h.Pods || []).length} pods ·{" "}
                {(h.Deployments || []).length} deployments
              </Sub>
              {(h.Pods || []).length > 0 ? (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>pod</TableHead>
                      <TableHead>phase</TableHead>
                      <TableHead>ready</TableHead>
                      <TableHead>restarts</TableHead>
                      <TableHead>node</TableHead>
                      <TableHead>age</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {h.Pods.map((p) => (
                      <TableRow key={p.Name}>
                        <TableCell>
                          <Link
                            href={envBase + "/pods/" + p.Name}
                            className="inline-flex items-center gap-1.5 font-mono text-xs font-medium text-primary underline-offset-4 hover:underline"
                          >
                            <Dot tone={phaseTone(p.Phase)} />
                            {p.Name}
                          </Link>
                        </TableCell>
                        <TableCell>{p.Phase}</TableCell>
                        <TableCell>{p.Ready}</TableCell>
                        <TableCell>{p.Restarts}</TableCell>
                        <TableCell>{p.Node}</TableCell>
                        <TableCell className="text-muted-foreground">{p.Age}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              ) : (
                <Sub>no pods in this namespace</Sub>
              )}
              {(h.Deployments || []).length > 0 ? (
                <>
                  <div className="mt-4 mb-2 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
                    Deployments
                  </div>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>deployment</TableHead>
                        <TableHead>ready</TableHead>
                        <TableHead>updated</TableHead>
                        <TableHead>available</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {h.Deployments.map((d, i) => (
                        <TableRow key={i}>
                          <TableCell className="font-mono text-xs">{d.Name}</TableCell>
                          <TableCell>{d.Ready}</TableCell>
                          <TableCell>{d.Updated}</TableCell>
                          <TableCell>{d.Available}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </>
              ) : null}
              {(h.Events || []).length > 0 ? (
                <>
                  <div className="mt-4 mb-2 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
                    Events
                  </div>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>event</TableHead>
                        <TableHead>object</TableHead>
                        <TableHead>message</TableHead>
                        <TableHead>when</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {h.Events.map((e, i) => (
                        <TableRow key={i}>
                          <TableCell className="font-mono text-xs">
                            {e.Type}/{e.Reason}
                          </TableCell>
                          <TableCell>{e.Object}</TableCell>
                          <TableCell className="max-w-md whitespace-normal">{e.Message}</TableCell>
                          <TableCell className="text-muted-foreground">{e.When}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </>
              ) : null}
            </>
          )}
          <div className="mt-3">
            <Sub>Pods link to container logs (current, previous and follow) read via the agent.</Sub>
          </div>
        </Section>

        <Section title="Secrets">
          {s.Error ? (
            <Sub>{s.Error}</Sub>
          ) : (
            <>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>kind</TableHead>
                    <TableHead>name</TableHead>
                    <TableHead>keys</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {(s.Items || []).map((sec, i) => (
                    <TableRow key={i}>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {sec.Kind}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <Code>{sec.Name}</Code>
                      </TableCell>
                      <TableCell>
                        <Code>{sec.Keys}</Code>
                      </TableCell>
                    </TableRow>
                  ))}
                  {(s.InjectedKeys || []).length > 0 ? (
                    <TableRow>
                      <TableCell>
                        <span className="inline-flex items-center gap-1.5">
                          Secret
                          <Badge variant="outline" className="font-mono text-[11px]">
                            verto-managed
                          </Badge>
                        </span>
                      </TableCell>
                      <TableCell>
                        <Code>verto-managed</Code>
                      </TableCell>
                      <TableCell>
                        <Code>{(s.InjectedKeys || []).join(", ")}</Code>
                      </TableCell>
                    </TableRow>
                  ) : null}
                </TableBody>
              </Table>
              {(s.Items || []).length === 0 && (s.InjectedKeys || []).length === 0 ? (
                <Empty className="mt-3">No Secrets declared in the recipe manifests yet.</Empty>
              ) : null}
            </>
          )}

          <Separator className="my-4" />

          <div className="text-xs text-muted-foreground">
            <b className="text-foreground">Live in cluster</b> (names and keys only, read by the
            agent)
          </div>
          {s.LiveError ? (
            <div className="mt-2">
              <Sub className="text-destructive">live secrets error: {s.LiveError}</Sub>
            </div>
          ) : (s.LiveItems || []).length > 0 ? (
            <>
              <Table className="mt-2">
                <TableHeader>
                  <TableRow>
                    <TableHead>secret</TableHead>
                    <TableHead>type</TableHead>
                    <TableHead>keys</TableHead>
                    <TableHead>age</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {s.LiveItems.map((sec, i) => (
                    <TableRow key={i}>
                      <TableCell>
                        <Code>{sec.Name}</Code>
                      </TableCell>
                      <TableCell>{sec.Type}</TableCell>
                      <TableCell>
                        <Code>{sec.Keys}</Code>
                      </TableCell>
                      <TableCell className="text-muted-foreground">{sec.Age}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              <div className="mt-2">
                <Sub>live snapshot {s.LiveUpdated}</Sub>
              </div>
            </>
          ) : (
            <div className="mt-2">
              <Sub>no live snapshot yet</Sub>
            </div>
          )}

          <form method="post" action={envBase + "/secrets/refresh"} className="mt-3">
            <Button type="submit" variant="outline" size="sm">
              <RefreshCw />
              Refresh live secrets
            </Button>
          </form>

          {s.CommitURL ? (
            <div className="mt-3">
              <Sub>
                Inventoried from recipe <Code>{appName}</Code> at{" "}
                <a
                  href={s.CommitURL}
                  target="_blank"
                  rel="noreferrer"
                  className="font-medium text-primary underline-offset-4 hover:underline"
                >
                  latest deployed commit
                </a>
                .
              </Sub>
            </div>
          ) : s.Repo ? (
            <div className="mt-3">
              <Sub>
                Inventoried from recipe <Code>{s.Repo}</Code> (no deploy yet).
              </Sub>
            </div>
          ) : null}
          <div className="mt-2">
            <Sub>
              Verto never stores or shows values. App secrets stay as SealedSecrets in git;{" "}
              <Code>verto-managed</Code> keys are injected at deploy time.
            </Sub>
          </div>
        </Section>

        <Section title="Metrics">
          {metricViews.length === 0 ? (
            <Empty icon={ChartLine}>
              Metrics are not configured (set <Code>VERTO_VM_URL</Code> on the central to query
              VictoriaMetrics).
            </Empty>
          ) : (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
              {metricViews.map((m) => (
                <Card key={m.Key || m.URL} size="sm">
                  <CardHeader>
                    <CardTitle className="text-sm font-medium">
                      <Link href={m.URL} className="transition-colors hover:text-primary">
                        {m.Title}
                      </Link>
                    </CardTitle>
                    <CardAction>
                      <Button asChild variant="ghost" size="icon-xs" aria-label={"Open " + m.Title}>
                        <Link href={m.URL}>
                          <ArrowUpRight />
                        </Link>
                      </Button>
                    </CardAction>
                  </CardHeader>
                  <CardContent className="grid gap-2">
                    {m.Error ? (
                      <Sub>{m.Error}</Sub>
                    ) : !m.HasData ? (
                      <Sub>no data in the last 30m</Sub>
                    ) : (
                      <>
                        <div className="font-mono text-2xl font-semibold tracking-tight">
                          {m.Latest}
                          <span className="ml-1 text-xs font-normal text-muted-foreground">
                            {m.Unit}
                          </span>
                        </div>
                        <svg
                          viewBox="0 0 240 60"
                          width="100%"
                          height="60"
                          preserveAspectRatio="none"
                          className="text-primary"
                        >
                          <polyline
                            fill="none"
                            stroke="currentColor"
                            strokeWidth="2"
                            strokeLinejoin="round"
                            strokeLinecap="round"
                            points={m.Points}
                          />
                        </svg>
                      </>
                    )}
                    <Button
                      asChild
                      variant="ghost"
                      size="xs"
                      className="-ml-2 w-fit text-muted-foreground hover:text-foreground"
                    >
                      <Link href={m.URL}>
                        Expand chart
                        <ArrowRight />
                      </Link>
                    </Button>
                  </CardContent>
                </Card>
              ))}
            </div>
          )}
        </Section>

        <Section title="Deploys">
          {deploys.length === 0 ? (
            <Empty>No deploys for this environment yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>sha</TableHead>
                  <TableHead>state</TableHead>
                  <TableHead>actor</TableHead>
                  <TableHead>when</TableHead>
                  <TableHead className="w-16" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {deploys.map((d) => (
                  <TableRow key={d.ID}>
                    <TableCell className="font-mono text-xs">{d.SHA}</TableCell>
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

        <Card className="ring-destructive/25">
          <CardHeader>
            <CardTitle className="text-destructive">Remove environment</CardTitle>
            <CardDescription>
              Removing this environment deletes its provisioned data (Postgres database+role after a
              prior backup, Redis ACL user, Garage/S3 bucket+key), variables, domains, integration
              records and deploy history.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ButtonLink href={envBase + "/delete"} variant="destructive" size="sm">
              <Trash2 />
              Remove environment…
            </ButtonLink>
          </CardContent>
        </Card>
      </div>
    </Layout>
  );
}

export function NewAppForm({ wsName }) {
  const [repos, setRepos] = useState([]);
  const [name, setName] = useState("");
  const [repo, setRepo] = useState("");
  const [recipePath, setRecipePath] = useState("deploy/");
  const [image, setImage] = useState("");
  const [ghRepo, setGhRepo] = useState("");

  useEffect(() => {
    let active = true;
    fetch("/github/repos")
      .then((r) => (r.ok ? r.json() : Promise.reject()))
      .then((list) => {
        if (active && Array.isArray(list) && list.length) setRepos(list);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  const pickRepo = (fullName) => {
    setGhRepo(fullName);
    const chosen = repos.find((r) => r.full_name === fullName);
    if (!chosen) return;
    setName(chosen.name);
    setRepo(chosen.full_name);
    if (!recipePath) setRecipePath("deploy/");
  };

  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: wsName, href: "/workspaces/" + wsName },
        ]}
        current="New project"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Create project</CardTitle>
          <CardDescription>
            Connect a repository and point Verto at its Kubernetes manifests.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            method="post"
            action={"/workspaces/" + wsName + "/apps/preview"}
            className="grid gap-4"
          >
            {repos.length > 0 ? (
              <Field
                label="From GitHub"
                htmlFor="gh-repo"
                hint="Loaded from your GitHub account; picking one fills the fields below."
              >
                <SelectBox
                  id="gh-repo"
                  value={ghRepo}
                  onValueChange={pickRepo}
                  placeholder="Pick one of your repositories…"
                  options={repos.map((r) => ({
                    value: r.full_name,
                    label: r.full_name + (r.private ? " (private)" : ""),
                  }))}
                />
              </Field>
            ) : null}
            <Field label="Name" htmlFor="name">
              <Input
                id="name"
                name="name"
                required
                placeholder="backend"
                autoComplete="off"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field label="Repo" htmlFor="repo">
              <Input
                id="repo"
                name="repo"
                required
                placeholder="acme/backend"
                autoComplete="off"
                value={repo}
                onChange={(e) => setRepo(e.target.value)}
              />
            </Field>
            <Field
              label="Recipe path"
              htmlFor="recipe_path"
              hint={
                <>
                  Folder with the plain Kubernetes manifests (<Code>deploy/</Code>,{" "}
                  <Code>k8s/</Code>) — or a recipe file (<Code>deploy.yaml</Code>) pointing at one.
                </>
              }
            >
              <Input
                id="recipe_path"
                name="recipe_path"
                value={recipePath}
                required
                autoComplete="off"
                onChange={(e) => setRecipePath(e.target.value)}
              />
            </Field>
            <Field label="Image" htmlFor="image">
              <Input
                id="image"
                name="image"
                required
                placeholder="registry.example.com/acme/backend"
                autoComplete="off"
                value={image}
                onChange={(e) => setImage(e.target.value)}
              />
            </Field>
            <Actions>
              <Button type="submit">Review</Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmApp({ wsName, name, repo, recipePath, image }) {
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: wsName, href: "/workspaces/" + wsName },
          { label: "New project", href: "/workspaces/" + wsName + "/apps/new" },
        ]}
        current="Confirm"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Confirm creation</CardTitle>
          <CardDescription>
            This will create the app <b className="text-foreground">{name}</b> in workspace{" "}
            <b className="text-foreground">{wsName}</b>:
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-36 font-mono text-xs text-muted-foreground">repo</TableCell>
                <TableCell>
                  <Code>{repo}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">
                  recipe path
                </TableCell>
                <TableCell>
                  <Code>{recipePath}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">image</TableCell>
                <TableCell>
                  <Code>{image}</Code>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <form method="post" action={"/workspaces/" + wsName + "/apps"}>
            <input type="hidden" name="name" value={name} />
            <input type="hidden" name="repo" value={repo} />
            <input type="hidden" name="recipe_path" value={recipePath} />
            <input type="hidden" name="image" value={image} />
            <Actions>
              <Button type="submit">Confirm creation</Button>
              <ButtonLink href={"/workspaces/" + wsName + "/apps/new"} variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function NewEnvironmentForm({ wsName, appName }) {
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          { label: "Workspaces", href: "/" },
          { label: wsName, href: "/workspaces/" + wsName },
          { label: appName, href: "/workspaces/" + wsName + "/apps/" + appName },
        ]}
        current="New environment"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Create environment</CardTitle>
          <CardDescription>
            Environments isolate one deployment target inside a project.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            method="post"
            action={"/workspaces/" + wsName + "/apps/" + appName + "/environments/preview"}
            className="grid gap-4"
          >
            <Field label="Name" htmlFor="name">
              <Input id="name" name="name" required placeholder="staging" autoComplete="off" />
            </Field>
            <Field label="Mode" htmlFor="mode">
              <SelectBox
                id="mode"
                name="mode"
                defaultValue="auto"
                options={[
                  { value: "auto", label: "auto (deploy on POST)" },
                  { value: "manual", label: "manual (approve on GitHub)" },
                ]}
              />
            </Field>
            <Field
              label="Namespace"
              htmlFor="namespace"
              hint={
                <>
                  Defaults to <Code>{wsName}-&lt;name&gt;</Code> when empty.
                </>
              }
            >
              <Input
                id="namespace"
                name="namespace"
                placeholder={wsName + "-<name>"}
                autoComplete="off"
              />
            </Field>
            <Actions>
              <Button type="submit">Review</Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmEnvironment({ wsName, appName, name, mode, namespace }) {
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          {
            label: "New environment",
            href: "/workspaces/" + wsName + "/apps/" + appName + "/environments/new",
          },
        ]}
        current="Confirm"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Confirm creation</CardTitle>
          <CardDescription>
            This will create environment <b className="text-foreground">{name}</b> · app{" "}
            <b className="text-foreground">{appName}</b>:
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-36 font-mono text-xs text-muted-foreground">mode</TableCell>
                <TableCell>
                  <Code>{mode}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">
                  namespace
                </TableCell>
                <TableCell>
                  <Code>{namespace}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">cluster</TableCell>
                <TableCell>
                  <Code>{wsName}</Code> workspace cluster
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <form
            method="post"
            action={"/workspaces/" + wsName + "/apps/" + appName + "/environments"}
          >
            <input type="hidden" name="name" value={name} />
            <input type="hidden" name="mode" value={mode} />
            <input type="hidden" name="namespace" value={namespace} />
            <Actions>
              <Button type="submit">Confirm creation</Button>
              <ButtonLink
                href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/new"}
                variant="outline"
              >
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function AccessForm({ wsName, appName, envName, cur }) {
  const c = cur || {};
  const selected = c.Provider === "" || !c.Provider ? "public" : c.Provider;
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          {
            label: appName + " · " + envName,
            href: "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName,
          },
        ]}
        current="Access"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Access protection</CardTitle>
          <CardDescription>
            Hostname <Code>{c.Hostname}</Code>. This manages the Cloudflare Access application and
            allow policy for the environment.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            method="post"
            action={
              "/workspaces/" +
              wsName +
              "/apps/" +
              appName +
              "/environments/" +
              envName +
              "/access/preview"
            }
            className="grid gap-4"
          >
            <Field
              label="Provider"
              htmlFor="provider"
              hint={
                !c.CloudflareEnabled ? (
                  <>
                    Cloudflare Access is not configured on the central (set{" "}
                    <Code>VERTO_CF_API_TOKEN</Code> and <Code>VERTO_CF_ACCOUNT_ID</Code>); only{" "}
                    <b>public</b> can be saved.
                  </>
                ) : null
              }
            >
              <SelectBox
                id="provider"
                name="provider"
                defaultValue={selected}
                options={[
                  { value: "public", label: "public (no Access protection)" },
                  { value: "otp", label: "one-time PIN by email (Cloudflare Access)" },
                  { value: "github", label: "GitHub login (Cloudflare Access)" },
                  { value: "google", label: "Google login (Cloudflare Access)" },
                ]}
              />
            </Field>
            <Field
              label="Allowed emails / domains"
              htmlFor="allowed_emails"
              hint={
                <>
                  Comma-separated emails and domains (<Code>@example.com</Code> allows the whole
                  domain). Required for non-public providers.
                </>
              }
            >
              <Input
                id="allowed_emails"
                name="allowed_emails"
                defaultValue={c.AllowedEmails || ""}
                placeholder="alice@example.com, @example.com"
                autoComplete="off"
              />
            </Field>
            <Actions>
              <Button type="submit">Review</Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmAccess({
  wsName,
  appName,
  envName,
  provider,
  allowedEmails,
  hostname,
}) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: "Access", href: envBase + "/access" }]}
        current="Confirm"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Confirm access change</CardTitle>
          <CardDescription>
            This will update the Cloudflare Access application/policy for environment{" "}
            <b className="text-foreground">{envName}</b>:
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-36 font-mono text-xs text-muted-foreground">
                  hostname
                </TableCell>
                <TableCell>
                  <Code>{hostname}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">provider</TableCell>
                <TableCell>
                  <Code>{provider}</Code>
                </TableCell>
              </TableRow>
              {allowedEmails ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">allowed</TableCell>
                  <TableCell>
                    <Code>{allowedEmails}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
            </TableBody>
          </Table>
          <form method="post" action={envBase + "/access"}>
            <input type="hidden" name="provider" value={provider} />
            <input type="hidden" name="allowed_emails" value={allowedEmails} />
            <Actions>
              <Button type="submit">Confirm access change</Button>
              <ButtonLink href={envBase + "/access"} variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function DomainForm({ wsName, appName, envName, autoHost }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: appName + " · " + envName, href: envBase }]}
        current="Add domain"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Custom domain</CardTitle>
          <CardDescription>
            The environment already answers on <Code>{autoHost}</Code> (automatic). Add a custom
            host and/or path; the Ingress is created/patched on the next deploy.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form method="post" action={envBase + "/domains/preview"} className="grid gap-4">
            <Field
              label="Host"
              htmlFor="host"
              hint="DNS name only (no scheme, port or wildcard). Point its DNS at the cluster ingress first."
            >
              <Input
                id="host"
                name="host"
                placeholder="app.example.com"
                autoComplete="off"
                required
              />
            </Field>
            <Field
              label="Path prefix"
              htmlFor="path"
              hint={
                <>
                  Defaults to <Code>/</Code>. Use e.g. <Code>/api</Code> to route only a prefix to
                  this environment.
                </>
              }
            >
              <Input id="path" name="path" defaultValue="/" autoComplete="off" />
            </Field>
            <Actions>
              <Button type="submit">Review</Button>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmDomain({ wsName, appName, envName, host, path, autoHost }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: "Add domain", href: envBase + "/domains/new" }]}
        current="Confirm"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Confirm custom domain</CardTitle>
          <CardDescription>
            The next deploy of environment <b className="text-foreground">{envName}</b> will
            generate an Ingress routing:
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-40 font-mono text-xs text-muted-foreground">host</TableCell>
                <TableCell>
                  <Code>{host}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">path</TableCell>
                <TableCell>
                  <Code>{path}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">
                  automatic host
                </TableCell>
                <TableCell>
                  <Code>{autoHost}</Code>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <div className="mb-4">
            <Sub>
              Make sure DNS for <Code>{host}</Code> points at the cluster ingress and TLS covers it.
              Verto does not create DNS records.
            </Sub>
          </div>
          <form method="post" action={envBase + "/domains"}>
            <input type="hidden" name="host" value={host} />
            <input type="hidden" name="path" value={path} />
            <Actions>
              <Button type="submit">Confirm domain</Button>
              <ButtonLink href={envBase + "/domains/new"} variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function ConfirmDeleteDomain({ wsName, appName, envName, id, host, path }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: appName + " · " + envName, href: envBase }]}
        current="Remove domain"
      />
      <Card className="max-w-xl">
        <CardHeader>
          <CardTitle>Remove domain</CardTitle>
          <CardDescription>
            This removes the custom domain from environment{" "}
            <b className="text-foreground">{envName}</b>; the next deploy stops routing it in the
            Ingress.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table className="mb-4">
            <TableBody>
              <TableRow>
                <TableCell className="w-36 font-mono text-xs text-muted-foreground">host</TableCell>
                <TableCell>
                  <Code>{host}</Code>
                </TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">path</TableCell>
                <TableCell>
                  <Code>{path}</Code>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <form method="post" action={envBase + "/domains/" + id + "/delete"}>
            <Actions>
              <Button type="submit" variant="destructive">
                <Trash2 />
                Confirm removal
              </Button>
              <ButtonLink href={envBase} variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}

export function RemoveEnvironment({ wsName, appName, envName, view }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  const v = view || {};
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: appName + " · " + envName, href: envBase }]}
        current="Remove"
      />
      <Card className="max-w-2xl ring-destructive/30">
        <CardHeader>
          <CardTitle className="text-destructive">Remove environment {envName}</CardTitle>
          <CardDescription>
            This cannot be undone. Verto will tear down the provisioned data and integrations below
            before deleting the environment.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Table>
            <TableBody>
              {(v.Resources || []).length === 0 ? (
                <TableRow>
                  <TableCell className="w-44 font-mono text-xs text-muted-foreground">
                    provisioned data
                  </TableCell>
                  <TableCell>none</TableCell>
                </TableRow>
              ) : null}
              {(v.Resources || []).map((res, i) => (
                <TableRow key={i}>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    {res.Kind}
                  </TableCell>
                  <TableCell>
                    <Code>{res.Name}</Code>
                    {res.Kind === "postgres" ? (
                      <span className="ml-1.5">
                        — backed up with pg_dump, then DROP DATABASE/ROLE
                      </span>
                    ) : res.Kind === "redis" ? (
                      <span className="ml-1.5">— ACL user deleted</span>
                    ) : res.Kind === "s3" ? (
                      <span className="ml-1.5">— bucket and scoped key deleted</span>
                    ) : null}
                  </TableCell>
                </TableRow>
              ))}
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">variables</TableCell>
                <TableCell>{v.Variables} deleted</TableCell>
              </TableRow>
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">
                  custom domains
                </TableCell>
                <TableCell>{v.Domains} deleted (automatic hostname stops routing)</TableCell>
              </TableRow>
              {v.AccessAppID ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    cloudflare access
                  </TableCell>
                  <TableCell>
                    app <Code>{v.AccessAppID}</Code> deleted
                  </TableCell>
                </TableRow>
              ) : null}
              {(v.Integrations || []).map((inItem, i) => (
                <TableRow key={i}>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    {inItem.Kind}
                  </TableCell>
                  <TableCell>
                    project <Code>{inItem.ExternalID}</Code> deleted
                  </TableCell>
                </TableRow>
              ))}
              <TableRow>
                <TableCell className="font-mono text-xs text-muted-foreground">deploys</TableCell>
                <TableCell>deploy history deleted</TableCell>
              </TableRow>
            </TableBody>
          </Table>
          <form method="post" action={envBase + "/delete"} className="mt-4 grid gap-4">
            <Field
              label={
                <>
                  Type <Code>{envName}</Code> to confirm
                </>
              }
              htmlFor="confirm"
            >
              <Input id="confirm" name="confirm" autoComplete="off" required />
            </Field>
            <Actions>
              <Button type="submit" variant="destructive">
                <Trash2 />
                Remove environment
              </Button>
              <ButtonLink href={envBase} variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}
