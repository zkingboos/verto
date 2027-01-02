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
  Globe,
  KeyRound,
  Play,
  Plus,
  Plug,
  RefreshCw,
  Rocket,
  Shield,
  ShieldCheck,
  Trash2,
  X,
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Actions,
  Badge,
  ButtonLink,
  ChoiceCard,
  Code,
  CodeBlock,
  Dot,
  Empty,
  Field,
  Layout,
  PageBreadcrumb,
  Section,
  SelectBox,
  Sub,
  WarnBanner,
  useCan,
} from "../components";
import { phaseTone, stateTone } from "../utils";

export function AppPage({ wsName, appName, repo, envs = [] }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName;
  const can = useCan();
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
            <span className="min-w-0 [overflow-wrap:anywhere]">{appName}</span>
          </CardTitle>
          <CardDescription className="flex items-center gap-1.5 font-mono text-xs">
            <GitBranch className="size-3.5 shrink-0" />
            <span className="min-w-0 [overflow-wrap:anywhere]">repo {repo}</span>
          </CardDescription>
          {can["project:tokens_manage"] ? (
            <CardAction>
              <ButtonLink href={base + "/tokens"} variant="outline" size="sm">
                <KeyRound />
                Deploy tokens
              </ButtonLink>
            </CardAction>
          ) : null}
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
                    <span className="min-w-0 [overflow-wrap:anywhere]">{env.Name}</span>
                    <Badge tone={env.Mode}>{env.Mode}</Badge>
                    {env.Branch ? (
                      <Badge variant="outline" className="gap-1 font-mono text-[11px]">
                        <GitBranch className="size-3" />
                        {env.Branch}
                      </Badge>
                    ) : null}
                  </CardTitle>
                  <CardDescription className="font-mono text-xs [overflow-wrap:anywhere]">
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
          {can["project:update"] ? (
            <Link
              href={base + "/environments/new"}
              className="group flex min-h-[104px] flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border bg-muted/20 px-5 py-4 text-sm font-medium text-muted-foreground transition-colors outline-none hover:border-primary/50 hover:bg-primary/5 hover:text-primary focus-visible:ring-2 focus-visible:ring-ring"
            >
              <span className="flex size-8 items-center justify-center rounded-full border border-dashed border-current/30 bg-background transition-colors group-hover:border-primary/40">
                <Plus className="size-4" />
              </span>
              Add environment
            </Link>
          ) : null}
        </div>
      </Section>
    </Layout>
  );
}

// Lazily resolves a small icon helper used only in the empty state above.
function LayersIcon(props) {
  return <Boxes {...props} />;
}

function formatRelativeTime(iso) {
  if (!iso) return "—";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return `${Math.floor(diffSec / 86400)}d ago`;
}

function actionConclusionTone(status, conclusion) {
  if (status === "in_progress" || status === "queued") return "roll";
  if (conclusion === "success") return "ok";
  if (conclusion === "failure" || conclusion === "timed_out" || conclusion === "action_required") {
    return "err";
  }
  return "";
}

function GitHubActionsSection({ envBase, branch }) {
  const [state, setState] = useState({
    loading: true,
    connected: false,
    repo: "",
    branch: branch || "",
    runs: [],
    error: "",
  });

  const loadRuns = () => {
    setState((prev) => ({ ...prev, loading: true, error: "" }));
    fetch(envBase + "/actions", { headers: { Accept: "application/json" } })
      .then((res) => (res.ok ? res.json() : Promise.reject(new Error("HTTP " + res.status))))
      .then((data) => {
        setState({
          loading: false,
          connected: Boolean(data.connected),
          repo: data.repo || "",
          branch: data.branch || branch || "",
          runs: Array.isArray(data.runs) ? data.runs : [],
          error: data.error || "",
        });
      })
      .catch((err) => {
        setState((prev) => ({
          ...prev,
          loading: false,
          error: err?.message || "failed to load GitHub Actions runs",
        }));
      });
  };

  useEffect(() => {
    loadRuns();
  }, [envBase, branch]);

  return (
    <Section
      title="GitHub Actions"
      description={
        state.branch ? (
          <>
            Recent workflow runs for branch <Code>{state.branch}</Code>.
          </>
        ) : (
          "Recent workflow runs for this repository."
        )
      }
      action={
        <Button type="button" variant="outline" size="sm" onClick={loadRuns} disabled={state.loading}>
          <RefreshCw className={state.loading ? "animate-spin" : ""} />
          Refresh
        </Button>
      }
    >
      {state.loading && state.runs.length === 0 ? (
        <Sub>Loading GitHub Actions runs…</Sub>
      ) : state.error ? (
        <Sub>GitHub Actions unavailable: {state.error}</Sub>
      ) : !state.connected ? (
        <Empty icon={Play}>
          GitHub is not connected (configure a GitHub App or sign in with GitHub OAuth to view
          live workflow runs here).
        </Empty>
      ) : state.runs.length === 0 ? (
        <Empty icon={Play}>
          {state.branch
            ? `No recent GitHub Actions runs found for branch "${state.branch}".`
            : "No recent GitHub Actions runs found for this repository."}
        </Empty>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>workflow</TableHead>
              <TableHead>status</TableHead>
              <TableHead>branch</TableHead>
              <TableHead>sha</TableHead>
              <TableHead>actor</TableHead>
              <TableHead>when</TableHead>
              <TableHead className="w-16" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {state.runs.map((run) => {
              const label = run.conclusion || run.status || "unknown";
              const tone = actionConclusionTone(run.status, run.conclusion);
              return (
                <TableRow key={run.id}>
                  <TableCell className="font-medium">{run.name || "Workflow"}</TableCell>
                  <TableCell>
                    <Badge variant="outline" className="gap-1.5 font-mono text-[11px]">
                      <Dot tone={tone} />
                      {run.status === "completed" && run.conclusion ? run.conclusion : label}
                    </Badge>
                  </TableCell>
                  <TableCell>
                    {run.head_branch ? (
                      <Badge variant="outline" className="gap-1 font-mono text-[11px]">
                        <GitBranch className="size-3" />
                        {run.head_branch}
                      </Badge>
                    ) : (
                      "—"
                    )}
                  </TableCell>
                  <TableCell className="font-mono text-xs">{run.short_sha || "—"}</TableCell>
                  <TableCell>{run.actor || "—"}</TableCell>
                  <TableCell className="text-muted-foreground">
                    {formatRelativeTime(run.created_at || run.updated_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    {run.html_url ? (
                      <Button asChild variant="ghost" size="xs">
                        <a href={run.html_url} target="_blank" rel="noreferrer">
                          GitHub
                          <ArrowUpRight />
                        </a>
                      </Button>
                    ) : null}
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}
    </Section>
  );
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
  const [deployOpen, setDeployOpen] = useState(false);
  const [deployRef, setDeployRef] = useState(env.Branch || "main");
  const [deployImage, setDeployImage] = useState("");
  const [editingBinding, setEditingBinding] = useState(false);

  const can = useCan();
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
        {env.Branch ? (
          <Badge variant="outline" className="gap-1 font-mono text-[11px]">
            <GitBranch className="size-3" />
            {env.Branch}
          </Badge>
        ) : null}
        {can["project:deploy_trigger"] ? (
          <Button
            type="button"
            size="sm"
            className="ml-auto"
            onClick={() => {
              setDeployRef(env.Branch || "main");
              setDeployOpen((v) => !v);
            }}
          >
            <Rocket />
            Deploy now
          </Button>
        ) : null}
      </PageBreadcrumb>

      <div className="space-y-4">
        {deployOpen ? (
          <Card className="border-primary/40 ring-1 ring-primary/20">
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <Rocket className="size-4 text-primary" />
                Deploy {appName} · {env.Name}
              </CardTitle>
              <CardDescription>
                Fetch the recipe from the repository and enqueue a rollout job on the cluster agent.
              </CardDescription>
              <CardAction>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label="Close deploy dialog"
                  onClick={() => setDeployOpen(false)}
                >
                  <X />
                </Button>
              </CardAction>
            </CardHeader>
            <CardContent>
              <form method="post" action={envBase + "/deploy"} className="grid gap-4 sm:grid-cols-2">
                <Field
                  label="Branch, tag, or commit SHA"
                  htmlFor="deploy-ref"
                  hint={
                    env.Branch ? (
                      <>
                        Defaults to bound branch <Code>{env.Branch}</Code>.
                      </>
                    ) : (
                      "Enter a Git branch name or commit SHA to deploy."
                    )
                  }
                >
                  <Input
                    id="deploy-ref"
                    name="ref"
                    required
                    value={deployRef}
                    onChange={(e) => setDeployRef(e.target.value)}
                    placeholder={env.Branch || "main"}
                    autoComplete="off"
                  />
                </Field>
                <Field
                  label="Image override (optional)"
                  htmlFor="deploy-image"
                  hint={
                    env.ImageTemplate ? (
                      <>
                        Leave empty to expand template <Code>{env.ImageTemplate}</Code>.
                      </>
                    ) : (
                      "Leave empty to use the app or manifest default image."
                    )
                  }
                >
                  <Input
                    id="deploy-image"
                    name="image"
                    value={deployImage}
                    onChange={(e) => setDeployImage(e.target.value)}
                    placeholder={env.ImageTemplate || "registry.acme.example.com/acme/api:sha"}
                    autoComplete="off"
                  />
                </Field>
                <div className="sm:col-span-2">
                  <Actions>
                    <Button type="submit">
                      <Rocket />
                      Trigger deploy
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => setDeployOpen(false)}
                    >
                      Cancel
                    </Button>
                  </Actions>
                </div>
              </form>
            </CardContent>
          </Card>
        ) : null}

        <Section
          title="Branch & image binding"
          description="Bind a Git branch for zero-config keyless OIDC deploys and an optional container image template."
          action={
            can["project:update"] ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setEditingBinding((v) => !v)}
              >
                {editingBinding ? "Cancel" : "Edit binding"}
              </Button>
            ) : null
          }
        >
          {editingBinding ? (
            <form method="post" action={envBase + "/binding"} className="grid gap-4 sm:grid-cols-2">
              <Field
                label="Git branch (optional)"
                htmlFor="binding-branch"
                hint={
                  <>
                    Normalized automatically (e.g. <Code>staging</Code> or <Code>main</Code>).
                    Must be unique per app.
                  </>
                }
              >
                <Input
                  id="binding-branch"
                  name="branch"
                  defaultValue={env.Branch || ""}
                  placeholder="staging"
                  autoComplete="off"
                />
              </Field>
              <Field
                label="Image template (optional)"
                htmlFor="binding-image-template"
                hint={
                  <>
                    Supports <Code>{"{{sha}}"}</Code>, <Code>{"{{short_sha}}"}</Code>, and{" "}
                    <Code>{"{{branch}}"}</Code>.
                  </>
                }
              >
                <Input
                  id="binding-image-template"
                  name="image_template"
                  defaultValue={env.ImageTemplate || ""}
                  placeholder="registry.acme.example.com/acme/api:{{sha}}"
                  autoComplete="off"
                />
              </Field>
              <div className="sm:col-span-2">
                <Actions>
                  <Button type="submit" size="sm">
                    Save binding
                  </Button>
                </Actions>
              </div>
            </form>
          ) : (
            <Table>
              <TableBody>
                <TableRow>
                  <TableCell className="w-44 font-mono text-xs text-muted-foreground">
                    bound branch
                  </TableCell>
                  <TableCell>
                    {env.Branch ? (
                      <Badge variant="outline" className="gap-1 font-mono text-[11px]">
                        <GitBranch className="size-3" />
                        {env.Branch}
                      </Badge>
                    ) : (
                      <span className="text-sm text-muted-foreground">Not bound</span>
                    )}
                  </TableCell>
                </TableRow>
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    image template
                  </TableCell>
                  <TableCell>
                    {env.ImageTemplate ? (
                      <Code>{env.ImageTemplate}</Code>
                    ) : (
                      <span className="text-sm text-muted-foreground">None (uses manifest/app image)</span>
                    )}
                  </TableCell>
                </TableRow>
              </TableBody>
            </Table>
          )}
        </Section>

        {can["project:deploys_read"] ? (
          <GitHubActionsSection envBase={envBase} branch={env.Branch} />
        ) : null}
        <Section
          hidden={!(can["project:env_vars_read"] || can["project:data_browse"])}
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
                      {res.BrowseURL && can["project:data_browse"] ? (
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
            can["project:domains_manage"] ? (
              <ButtonLink href={envBase + "/domains/new"} variant="outline" size="sm">
                <Plus />
                Add domain
              </ButtonLink>
            ) : null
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
                    {can["project:domains_manage"] ? (
                      <Button asChild variant="ghost" size="xs" className="text-destructive hover:bg-destructive/10 hover:text-destructive">
                        <Link href={envBase + "/domains/" + d.ID + "/delete"}>remove</Link>
                      </Button>
                    ) : null}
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
            can["project:update"] ? (
              <ButtonLink href={envBase + "/access"} variant="outline" size="sm">
                <Shield />
                Configure access
              </ButtonLink>
            ) : null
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
                    {ACCESS_LABELS[a.Provider] || a.Provider}
                  </Badge>
                </TableCell>
              </TableRow>
              {a.Provider === "verto_access" ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">requires</TableCell>
                  <TableCell>
                    <Code>{a.RequiredPermission}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
              {a.Provider === "verto_access" ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">proxy</TableCell>
                  <TableCell className="text-sm">
                    {a.ProxyMode === "manual" ? (
                      "Wired by you (nginx or your own ingress) with the snippets"
                    ) : a.EnforceError ? (
                      <span className="text-destructive">
                        NOT PROTECTED: {a.EnforceError}
                      </span>
                    ) : a.EnforcedAt ? (
                      "Traefik wired by Verto · confirmed " + a.EnforcedAt
                    ) : (
                      "Not protected yet: Traefik is wired when the first deploy finishes"
                    )}
                  </TableCell>
                </TableRow>
              ) : null}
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

        <Section hidden={!can["project:env_vars_read"]} title="Integrations">
          {integrations.length === 0 ? (
            <Empty icon={Plug}>
              No integration values yet (configure Sentry on the central to get a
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

        <Section hidden={!(can["project:env_vars_read"] || can["project:env_vars_write"])} title="Variables">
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
                      {can["project:env_vars_write"] ? (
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
                      ) : null}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          {can["project:env_vars_write"] ? (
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
          ) : null}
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
          hidden={!(can["project:pods_read"] || can["project:pod_logs_read"])}
          title="Health"
          action={
            can["project:pods_read"] ? (
              <form method="post" action={envBase + "/health/refresh"}>
                <Button type="submit" variant="outline" size="sm">
                  <RefreshCw />
                  Refresh health
                </Button>
              </form>
            ) : null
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
              {can["project:pods_read"]
                ? "No health snapshot yet — click Refresh health to read pods, restarts and events via the agent."
                : "No pods reported yet. They appear here after someone refreshes the health snapshot."}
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
                          {can["project:pod_logs_read"] ? (
                            <Link
                              href={envBase + "/pods/" + p.Name}
                              className="inline-flex items-center gap-1.5 font-mono text-xs font-medium text-primary underline-offset-4 hover:underline"
                            >
                              <Dot tone={phaseTone(p.Phase)} />
                              {p.Name}
                            </Link>
                          ) : (
                            <span className="inline-flex items-center gap-1.5 font-mono text-xs">
                              <Dot tone={phaseTone(p.Phase)} />
                              {p.Name}
                            </span>
                          )}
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

        <Section hidden={!can["project:env_vars_read"]} title="Secrets">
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

        <Section hidden={!can["project:metrics_read"]} title="Metrics">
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

        <Section hidden={!can["project:deploys_read"]} title="Deploys">
          {deploys.length === 0 ? (
            <Empty>No deploys for this environment yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>sha</TableHead>
                  <TableHead>state</TableHead>
                  <TableHead>deployed by</TableHead>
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
                    <TableCell>
                      {d.Source}
                      {/^https?:\/\//i.test(d.RunURL || "") ? (
                        <>
                          {" "}
                          <a
                            href={d.RunURL}
                            target="_blank"
                            rel="noreferrer"
                            className="font-medium text-primary underline-offset-4 hover:underline"
                          >
                            run
                          </a>
                        </>
                      ) : null}
                    </TableCell>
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

        {can["project:delete"] ? (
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
        ) : null}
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
            <Field
              label="Git branch (optional)"
              htmlFor="branch"
              hint={
                <>
                  Bind a branch (e.g. <Code>staging</Code>, <Code>main</Code>) to auto-resolve this
                  environment on keyless OIDC deploys.
                </>
              }
            >
              <Input
                id="branch"
                name="branch"
                placeholder="staging"
                autoComplete="off"
              />
            </Field>
            <Field
              label="Image template (optional)"
              htmlFor="image_template"
              hint={
                <>
                  Supports <Code>{"{{sha}}"}</Code>, <Code>{"{{short_sha}}"}</Code>, and{" "}
                  <Code>{"{{branch}}"}</Code> placeholders.
                </>
              }
            >
              <Input
                id="image_template"
                name="image_template"
                placeholder="registry.acme.example.com/acme/api:{{sha}}"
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

export function ConfirmEnvironment({
  wsName,
  appName,
  name,
  mode,
  namespace,
  branch = "",
  imageTemplate = "",
}) {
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
              {branch ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    branch
                  </TableCell>
                  <TableCell>
                    <Code>{branch}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
              {imageTemplate ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    image template
                  </TableCell>
                  <TableCell>
                    <Code>{imageTemplate}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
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
            <input type="hidden" name="branch" value={branch} />
            <input type="hidden" name="image_template" value={imageTemplate} />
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

const ACCESS_LABELS = {
  public: "public",
  verto_access: "Verto Access (GitHub + RBAC)",
  otp: "one-time PIN by email (Cloudflare Access)",
  github: "GitHub login (Cloudflare Access)",
  google: "Google login (Cloudflare Access)",
};

export function AccessForm({ wsName, appName, envName, cur, permissions = [] }) {
  const c = cur || {};
  const current = c.Provider || "public";
  const isCloudflare = !["public", "verto_access"].includes(current);
  const [mode, setMode] = useState(isCloudflare ? "cloudflare" : current);
  const [cfProvider, setCfProvider] = useState(isCloudflare ? current : "otp");
  const [manualProxy, setManualProxy] = useState(current === "verto_access" && c.ProxyMode === "manual");
  const [forceHttps, setForceHttps] = useState(
    current === "verto_access" ? !!c.ForceHTTPS : !!c.PublicHTTPS,
  );
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  const snippets = (c.Snippets || []).filter((sn) => sn.id !== "nginx");
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: appName + " · " + envName, href: envBase }]} current="Access" />
      <div className="grid max-w-3xl gap-4">
        <Card>
          <CardHeader>
            <CardTitle>Access mode</CardTitle>
            <CardDescription>
              Who can open <Code>{c.Hostname}</Code>.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form method="post" action={envBase + "/access/preview"} className="grid gap-4">
              <input type="hidden" name="provider" value={mode === "cloudflare" ? cfProvider : mode} />
              <div className="grid gap-2" role="radiogroup" aria-label="Access mode">
                <ChoiceCard name="mode" value="public" checked={mode === "public"} onChange={setMode} icon={Globe} title="Public">
                  Anyone with the address can open it.
                </ChoiceCard>
                <ChoiceCard
                  name="mode"
                  value="verto_access"
                  checked={mode === "verto_access"}
                  onChange={setMode}
                  icon={ShieldCheck}
                  title="Verto Access (GitHub + RBAC)"
                  disabled={!c.VertoEnabled && mode !== "verto_access"}
                >
                  {c.VertoEnabled
                    ? "Visitors sign in with GitHub and need a permission on this project. Your reverse proxy asks Verto about every request."
                    : "Needs GitHub sign-in and a public URL on this Verto instance."}
                </ChoiceCard>
                <ChoiceCard
                  name="mode"
                  value="cloudflare"
                  checked={mode === "cloudflare"}
                  onChange={setMode}
                  icon={Shield}
                  title="Cloudflare Access"
                  disabled={!c.CloudflareEnabled && mode !== "cloudflare"}
                >
                  {c.CloudflareEnabled
                    ? "Cloudflare checks visitors at its edge, by email or identity provider."
                    : "Cloudflare Access is not configured. Add it under Integrations."}
                </ChoiceCard>
              </div>

              {mode === "verto_access" ? (
                <Field
                  label="Required permission"
                  htmlFor="required_permission"
                  hint="Visitors need it on this project. “View project” suits most environments."
                >
                  <SelectBox
                    id="required_permission"
                    name="required_permission"
                    defaultValue={c.RequiredPermission || "project:read"}
                    options={permissions.map((p) => ({ value: p.key, label: p.label + " (" + p.key + ")" }))}
                  />
                </Field>
              ) : null}

              {mode === "verto_access" ? (
                <div className="grid gap-1 rounded-md border p-3 text-sm">
                  <p>
                    Verto protects this environment itself: its agent creates the Traefik
                    ForwardAuth middleware and attaches it to the Ingress Verto generates, and
                    removes both when you turn this off.
                  </p>
                  <label className="mt-1 flex items-start gap-2">
                    <input
                      type="checkbox"
                      name="proxy_mode"
                      value="manual"
                      checked={manualProxy}
                      onChange={(e) => setManualProxy(e.target.checked)}
                      className="mt-1"
                    />
                    <span>
                      I wire the proxy myself (nginx, or an Ingress Verto does not manage). Verto
                      then changes nothing in the cluster and shows the snippets below.
                    </span>
                  </label>
                  <label className="flex items-start gap-2">
                    <input
                      type="checkbox"
                      name="force_https"
                      value="1"
                      checked={forceHttps}
                      onChange={(e) => setForceHttps(e.target.checked)}
                      className="mt-1"
                    />
                    <span>
                      HTTPS ends before Traefik (load balancer or tunnel). Keeps the sign-in
                      redirect on https and the access cookie Secure.
                    </span>
                  </label>
                </div>
              ) : null}

              {mode === "cloudflare" ? (
                <>
                  <Field label="Sign-in method" htmlFor="cf_provider">
                    <SelectBox
                      id="cf_provider"
                      value={cfProvider}
                      onValueChange={setCfProvider}
                      options={[
                        { value: "otp", label: "One-time PIN by email" },
                        { value: "github", label: "GitHub login" },
                        { value: "google", label: "Google login" },
                      ]}
                    />
                  </Field>
                  <Field
                    label="Allowed emails / domains"
                    htmlFor="allowed_emails"
                    hint={
                      <>
                        Comma-separated emails and domains (<Code>@example.com</Code> allows the whole
                        domain).
                      </>
                    }
                  >
                    <Input
                      id="allowed_emails"
                      name="allowed_emails"
                      defaultValue={c.AllowedEmails || ""}
                      placeholder="alice@example.com, @example.com"
                      autoComplete="off"
                      required
                    />
                  </Field>
                </>
              ) : null}
              <Actions>
                <Button type="submit">Review</Button>
              </Actions>
            </form>
          </CardContent>
        </Card>

        {mode === "verto_access" && manualProxy && snippets.length > 0 ? (
          <Card>
            <CardHeader>
              <CardTitle>Connect your reverse proxy</CardTitle>
              <CardDescription>
                Protection starts once the proxy in front of this environment uses this snippet.
                Until then the environment stays reachable without signing in.
              </CardDescription>
            </CardHeader>
            <CardContent>
              <Tabs defaultValue={snippets[0].id}>
                <TabsList>
                  {snippets.map((sn) => (
                    <TabsTrigger key={sn.id} value={sn.id} className="px-3">
                      {sn.label}
                    </TabsTrigger>
                  ))}
                </TabsList>
                {snippets.map((sn) => (
                  <TabsContent key={sn.id} value={sn.id} className="mt-2 min-w-0">
                    <CodeBlock code={sn.code} hint={sn.hint} />
                  </TabsContent>
                ))}
              </Tabs>
            </CardContent>
          </Card>
        ) : null}
      </div>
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
  requiredPermission = "",
  proxyMode = "auto",
  forceHttps = false,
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
            This will change who can open environment{" "}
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
                  <Code>{ACCESS_LABELS[provider] || provider}</Code>
                </TableCell>
              </TableRow>
              {provider === "verto_access" ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">requires</TableCell>
                  <TableCell>
                    <Code>{requiredPermission || "project:read"}</Code>
                  </TableCell>
                </TableRow>
              ) : null}
              {provider === "verto_access" ? (
                <TableRow>
                  <TableCell className="font-mono text-xs text-muted-foreground">proxy</TableCell>
                  <TableCell className="text-sm">
                    {proxyMode === "manual"
                      ? "You wire it (nothing changes in the cluster)"
                      : "Verto wires Traefik through the cluster agent"}
                  </TableCell>
                </TableRow>
              ) : null}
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
            <input type="hidden" name="required_permission" value={requiredPermission} />
            <input type="hidden" name="proxy_mode" value={proxyMode} />
            <input type="hidden" name="force_https" value={forceHttps ? "1" : ""} />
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
