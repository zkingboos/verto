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
  ErrBanner,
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
import { phaseTone, stateTone } from "../utils";

export function AppPage({ wsName, appName, repo, envs = [] }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName}>‹ {wsName}</Link> / <b>{appName}</b>
      </Crumb>
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          <span>
            <Dot tone="ok" />
            {appName}
          </span>
        </h3>
        <Sub>repo {repo}</Sub>
        <Actions>
          <Btn small href={"/workspaces/" + wsName + "/apps/" + appName + "/tokens"}>
            Deploy tokens
          </Btn>
        </Actions>
      </Card>
      <Card>
        <h3 className="mb-2.5 text-[15px] font-semibold">Environments</h3>
        {envs.length === 0 ? <Empty>No environments yet.</Empty> : null}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {envs.map((env) => (
            <Card key={env.ID}>
              <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
                <Link
                  href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/" + env.Name}
                  className="inline-flex items-center text-ink hover:text-brand-dark"
                >
                  <Dot tone={stateTone(env.LatestState)} />
                  {env.Name}
                </Link>
                <Badge tone={env.Mode}>{env.Mode}</Badge>
              </h3>
              <Sub>ns {env.Namespace}</Sub>
              {env.LatestSHA ? (
                <div className="mt-2 rounded-lg border border-line bg-gray-50 px-2.5 py-2 text-xs">
                  <div className="font-mono text-ink">
                    {env.LatestSHA} · {env.LatestState}
                  </div>
                  <div className="mt-0.5 text-[11.5px] text-faint">{env.LatestWhen}</div>
                </div>
              ) : null}
            </Card>
          ))}
          <Link
            href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/new"}
            className="flex min-h-24 items-center justify-center gap-1.5 rounded-xl border border-dashed border-line px-5 py-4 text-sm font-semibold text-dim transition hover:border-brand hover:text-brand-dark"
          >
            <span className="text-base">＋</span> Add environment
          </Link>
        </div>
      </Card>
    </Layout>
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
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/" + appName}>‹ {appName}</Link> /{" "}
        <b>{env.Name}</b> <Badge>ns {env.Namespace}</Badge>
      </Crumb>

      <PageCard title="Provisioned data">
        {resources.length === 0 ? (
          <Empty>
            No managed resources for this environment yet (configure the admin endpoints on the
            central to enable provisioning).
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>resource</TH>
                <TH>name</TH>
                <TH>ref</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {resources.map((res, i) => (
                <TRow key={i}>
                  <TD className="font-mono text-xs text-ink">{res.Kind}</TD>
                  <TD>
                    <Code>{res.Name}</Code>
                  </TD>
                  <TD>{res.Ref}</TD>
                  <TD>
                    {res.BrowseURL ? (
                      <Link href={res.BrowseURL} className="text-info hover:underline">
                        browse ›
                      </Link>
                    ) : null}
                  </TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
        <Sub>
          Credentials are injected as the <Code>verto-managed</Code> Secret at deploy time.
        </Sub>
      </PageCard>

      <PageCard title="Domains">
        <Table>
          <thead>
            <tr>
              <TH>host</TH>
              <TH>path</TH>
              <TH></TH>
            </tr>
          </thead>
          <tbody>
            <TRow>
              <TD>
                <Code>{a.Hostname}</Code>
              </TD>
              <TD>/</TD>
              <TD>
                <Badge>automatic</Badge>
              </TD>
            </TRow>
            {domains.map((d) => (
              <TRow key={d.ID}>
                <TD>
                  <Code>{d.Host}</Code>
                </TD>
                <TD>{d.Path}</TD>
                <TD>
                  <Link
                    href={envBase + "/domains/" + d.ID + "/delete"}
                    className="text-info hover:underline"
                  >
                    remove
                  </Link>
                </TD>
              </TRow>
            ))}
          </tbody>
        </Table>
        <Actions>
          <Btn small href={envBase + "/domains/new"}>
            ＋ Add domain
          </Btn>
        </Actions>
        <Sub>
          At deploy time the central generates a <Code>networking.k8s.io/v1</Code> Ingress routing
          these hosts/paths to the recipe&apos;s Service. Point custom domain DNS at the cluster
          ingress; TLS is handled by the cluster/Cloudflare.
        </Sub>
      </PageCard>

      <PageCard title="Access">
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">hostname</TD>
              <TD>
                <Code>{a.Hostname}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">provider</TD>
              <TD>
                <Badge>{a.Provider}</Badge>
              </TD>
            </TRow>
            {a.AllowedEmails ? (
              <TRow>
                <TD className="font-mono text-xs text-ink">allowed</TD>
                <TD>
                  <Code>{a.AllowedEmails}</Code>
                </TD>
              </TRow>
            ) : null}
          </tbody>
        </Table>
        {a.Provider !== "public" && a.AppID ? (
          <Sub>
            Cloudflare Access app <Code>{a.AppID}</Code>
          </Sub>
        ) : null}
        <Actions>
          <Btn small href={envBase + "/access"}>
            Configure access
          </Btn>
        </Actions>
      </PageCard>

      <PageCard title="Integrations">
        {integrations.length === 0 ? (
          <Empty>
            No integration values yet (configure GlitchTip on the central to get a per-environment
            DSN).
          </Empty>
        ) : (
          <>
            <Table>
              <thead>
                <tr>
                  <TH>integration</TH>
                  <TH>external id</TH>
                  <TH>value</TH>
                </tr>
              </thead>
              <tbody>
                {integrations.map((inItem, i) => (
                  <TRow key={i}>
                    <TD className="font-mono text-xs text-ink">{inItem.Kind}</TD>
                    <TD>
                      <Code>{inItem.ExternalID}</Code>
                    </TD>
                    <TD>
                      <Code>{inItem.Value}</Code>
                    </TD>
                  </TRow>
                ))}
              </tbody>
            </Table>
            <Sub>
              Values are injected in the <Code>verto-managed</Code> Secret (
              <Code>SENTRY_DSN</Code>) and as <Code>%VERTO_SENTRY_DSN%</Code>.
            </Sub>
          </>
        )}
      </PageCard>

      <PageCard title="Variables">
        {variables.length === 0 ? (
          <Empty>No variables for this environment yet.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>variable</TH>
                <TH>value</TH>
                <TH>updated</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {variables.map((v) => (
                <TRow key={v.Key}>
                  <TD>
                    <Code>{v.Key}</Code>{" "}
                    {v.Runtime ? <Badge>runtime</Badge> : null}
                  </TD>
                  <TD>
                    <Code>{v.Value}</Code>
                    {v.Resolved ? (
                      <span>
                        {" "}
                        → <Code>{v.Resolved}</Code>
                      </span>
                    ) : null}
                  </TD>
                  <TD>{v.Updated}</TD>
                  <TD>
                    <form method="post" action={envBase + "/variables/delete"} className="inline">
                      <input type="hidden" name="key" value={v.Key} />
                      <button
                        type="submit"
                        className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                      >
                        Delete
                      </button>
                    </form>
                  </TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
        <form method="post" action={envBase + "/variables"} className="mt-2.5">
          <div className="flex flex-wrap items-end gap-2.5">
            <Field label="Key" htmlFor="var-key" className="mb-0 min-w-44">
              <input
                id="var-key"
                name="key"
                placeholder="LOG_LEVEL"
                autoComplete="off"
                required
                className={inputClass}
              />
            </Field>
            <Field label="Value" htmlFor="var-value" className="mb-0 min-w-60 flex-1">
              <input
                id="var-value"
                name="value"
                placeholder="info or %VERTO_DATABASE%"
                autoComplete="off"
                className={inputClass}
              />
            </Field>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Save variable
            </button>
          </div>
        </form>
        <Sub>
          Variables are injected into the <Code>verto-managed</Code> Secret at deploy time.{" "}
          <Code>%VERTO_*%</Code> placeholders are resolved. Keys starting with <Code>VERTO_</Code>{" "}
          and keys managed by the Secret are reserved. Keys starting with <Code>NEXT_PUBLIC_</Code>{" "}
          (badge <Code>runtime</Code>) are additionally written to the generated <Code>env.js</Code>{" "}
          ConfigMap and served to the browser at runtime — no rebuild required.
        </Sub>
      </PageCard>

      <PageCard title="Health">
        {!h.AgentOnline ? (
          <Sub className="text-warn">
            agent for this cluster is offline — snapshots resume when it reconnects
          </Sub>
        ) : null}
        {h.Error ? (
          <Sub className="text-bad">health error: {h.Error}</Sub>
        ) : !h.HasData ? (
          <Empty>
            No health snapshot yet — click Refresh health to read pods, restarts and events via the
            agent.
          </Empty>
        ) : (
          <>
            <Sub className="mb-1.5">
              live snapshot {h.Updated} · {(h.Pods || []).length} pods ·{" "}
              {(h.Deployments || []).length} deployments
            </Sub>
            {(h.Pods || []).length > 0 ? (
              <Table>
                <thead>
                  <tr>
                    <TH>pod</TH>
                    <TH>phase</TH>
                    <TH>ready</TH>
                    <TH>restarts</TH>
                    <TH>node</TH>
                    <TH>age</TH>
                  </tr>
                </thead>
                <tbody>
                  {h.Pods.map((p) => (
                    <TRow key={p.Name}>
                      <TD className="font-mono text-xs">
                        <Link
                          href={envBase + "/pods/" + p.Name}
                          className="inline-flex items-center text-info hover:underline"
                        >
                          <Dot tone={phaseTone(p.Phase)} />
                          {p.Name}
                        </Link>
                      </TD>
                      <TD>{p.Phase}</TD>
                      <TD>{p.Ready}</TD>
                      <TD>{p.Restarts}</TD>
                      <TD>{p.Node}</TD>
                      <TD>{p.Age}</TD>
                    </TRow>
                  ))}
                </tbody>
              </Table>
            ) : (
              <Sub>no pods in this namespace</Sub>
            )}
            {(h.Deployments || []).length > 0 ? (
              <Table className="mt-2">
                <thead>
                  <tr>
                    <TH>deployment</TH>
                    <TH>ready</TH>
                    <TH>updated</TH>
                    <TH>available</TH>
                  </tr>
                </thead>
                <tbody>
                  {h.Deployments.map((d, i) => (
                    <TRow key={i}>
                      <TD className="font-mono text-xs text-ink">{d.Name}</TD>
                      <TD>{d.Ready}</TD>
                      <TD>{d.Updated}</TD>
                      <TD>{d.Available}</TD>
                    </TRow>
                  ))}
                </tbody>
              </Table>
            ) : null}
            {(h.Events || []).length > 0 ? (
              <Table className="mt-2">
                <thead>
                  <tr>
                    <TH>event</TH>
                    <TH>object</TH>
                    <TH>message</TH>
                    <TH>when</TH>
                  </tr>
                </thead>
                <tbody>
                  {h.Events.map((e, i) => (
                    <TRow key={i}>
                      <TD className="font-mono text-xs text-ink">
                        {e.Type}/{e.Reason}
                      </TD>
                      <TD>{e.Object}</TD>
                      <TD>{e.Message}</TD>
                      <TD>{e.When}</TD>
                    </TRow>
                  ))}
                </tbody>
              </Table>
            ) : null}
          </>
        )}
        <form method="post" action={envBase + "/health/refresh"} className="mt-2">
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
          >
            Refresh health
          </button>
        </form>
        <Sub>Pods link to container logs (current, previous and follow) read via the agent.</Sub>
      </PageCard>

      <PageCard title="Secrets">
        {s.Error ? (
          <Sub>{s.Error}</Sub>
        ) : (
          <>
            <Table>
              <thead>
                <tr>
                  <TH>kind</TH>
                  <TH>name</TH>
                  <TH>keys</TH>
                </tr>
              </thead>
              <tbody>
                {(s.Items || []).map((sec, i) => (
                  <TRow key={i}>
                    <TD className="font-mono text-xs text-ink">{sec.Kind}</TD>
                    <TD>
                      <Code>{sec.Name}</Code>
                    </TD>
                    <TD>
                      <Code>{sec.Keys}</Code>
                    </TD>
                  </TRow>
                ))}
                {(s.InjectedKeys || []).length > 0 ? (
                  <TRow>
                    <TD className="font-mono text-xs text-ink">
                      Secret <Badge>verto-managed</Badge>
                    </TD>
                    <TD>
                      <Code>verto-managed</Code>
                    </TD>
                    <TD>
                      <Code>{(s.InjectedKeys || []).join(", ")}</Code>
                    </TD>
                  </TRow>
                ) : null}
              </tbody>
            </Table>
            {(s.Items || []).length === 0 && (s.InjectedKeys || []).length === 0 ? (
              <Empty>No Secrets declared in the recipe manifests yet.</Empty>
            ) : null}
          </>
        )}
        <div className="mt-3 text-xs text-dim">
          <b className="text-ink">Live in cluster</b> (names and keys only, read by the agent)
        </div>
        {s.LiveError ? (
          <Sub className="text-bad">live secrets error: {s.LiveError}</Sub>
        ) : (s.LiveItems || []).length > 0 ? (
          <>
            <Table className="mt-1">
              <thead>
                <tr>
                  <TH>secret</TH>
                  <TH>type</TH>
                  <TH>keys</TH>
                  <TH>age</TH>
                </tr>
              </thead>
              <tbody>
                {s.LiveItems.map((sec, i) => (
                  <TRow key={i}>
                    <TD>
                      <Code>{sec.Name}</Code>
                    </TD>
                    <TD>{sec.Type}</TD>
                    <TD>
                      <Code>{sec.Keys}</Code>
                    </TD>
                    <TD>{sec.Age}</TD>
                  </TRow>
                ))}
              </tbody>
            </Table>
            <Sub>live snapshot {s.LiveUpdated}</Sub>
          </>
        ) : (
          <Sub>no live snapshot yet</Sub>
        )}
        <form method="post" action={envBase + "/secrets/refresh"} className="mt-2">
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
          >
            Refresh live secrets
          </button>
        </form>
        {s.CommitURL ? (
          <Sub>
            Inventoried from recipe <Code>{appName}</Code> at{" "}
            <a href={s.CommitURL} className="text-info hover:underline">
              latest deployed commit
            </a>
            .
          </Sub>
        ) : s.Repo ? (
          <Sub>
            Inventoried from recipe <Code>{s.Repo}</Code> (no deploy yet).
          </Sub>
        ) : null}
        <Sub>
          Verto never stores or shows values. App secrets stay as SealedSecrets in git;{" "}
          <Code>verto-managed</Code> keys are injected at deploy time.
        </Sub>
      </PageCard>

      <PageCard title="Metrics">
        {metricViews.length === 0 ? (
          <Empty>
            Metrics are not configured (set <Code>VERTO_VM_URL</Code> on the central to query
            VictoriaMetrics).
          </Empty>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {metricViews.map((m) => (
              <Card key={m.Key || m.URL}>
                <h3 className="text-[15px] font-semibold">
                  <Link href={m.URL} className="text-ink hover:text-brand-dark">
                    {m.Title}
                  </Link>
                </h3>
                {m.Error ? (
                  <Sub>{m.Error}</Sub>
                ) : !m.HasData ? (
                  <Sub>no data in the last 30m</Sub>
                ) : (
                  <>
                    <Sub>
                      <b className="text-ink">{m.Latest}</b> {m.Unit}
                    </Sub>
                    <svg
                      viewBox="0 0 240 60"
                      width="100%"
                      height="60"
                      preserveAspectRatio="none"
                    >
                      <polyline
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                        points={m.Points}
                      />
                    </svg>
                  </>
                )}
                <Actions>
                  <Btn small href={m.URL}>
                    Expand chart ›
                  </Btn>
                </Actions>
              </Card>
            ))}
          </div>
        )}
      </PageCard>

      <PageCard title="Deploys">
        {deploys.length === 0 ? <Empty>No deploys for this environment yet.</Empty> : null}
        {deploys.length > 0 ? (
          <Table>
            <thead>
              <tr>
                <TH>sha</TH>
                <TH>state</TH>
                <TH>actor</TH>
                <TH>when</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {deploys.map((d) => (
                <TRow key={d.ID}>
                  <TD className="font-mono text-xs text-ink">{d.SHA}</TD>
                  <TD>
                    <span>
                      <Dot tone={stateTone(d.State)} />
                      {d.State}
                    </span>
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
        ) : null}
      </PageCard>

      <Card className="border-red-300">
        <h3 className="mb-2.5 text-[15px] font-semibold text-bad">Remove environment</h3>
        <div className="mb-2 text-xs text-dim">
          Removing this environment deletes its provisioned data (Postgres database+role after a
          prior backup, Redis ACL user, Garage/S3 bucket+key), variables, domains, integration
          records and deploy history.
        </div>
        <Btn href={envBase + "/delete"}>Remove environment…</Btn>
      </Card>
    </Layout>
  );
}

export function NewAppForm({ wsName }) {
  const [repos, setRepos] = useState([]);
  const [name, setName] = useState("");
  const [repo, setRepo] = useState("");
  const [recipePath, setRecipePath] = useState("deploy/");
  const [image, setImage] = useState("");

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
    const chosen = repos.find((r) => r.full_name === fullName);
    if (!chosen) return;
    setName(chosen.name);
    setRepo(chosen.full_name);
    if (!recipePath) setRecipePath("deploy/");
  };

  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName}>‹ {wsName}</Link> / <b>New project</b>
      </Crumb>
      <form
        method="post"
        action={"/workspaces/" + wsName + "/apps/preview"}
        className="max-w-lg rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Create project</h3>
        {repos.length > 0 ? (
          <Field
            label="From GitHub"
            htmlFor="gh-repo"
            hint="Loaded from your GitHub account; picking one fills the fields below."
          >
            <select
              id="gh-repo"
              autoComplete="off"
              defaultValue=""
              className={inputClass}
              onChange={(e) => pickRepo(e.target.value)}
            >
              <option value="">Pick one of your repositories…</option>
              {repos.map((r) => (
                <option key={r.full_name} value={r.full_name}>
                  {r.full_name + (r.private ? " (private)" : "")}
                </option>
              ))}
            </select>
          </Field>
        ) : null}
        <Field label="Name" htmlFor="name">
          <input
            id="name"
            name="name"
            required
            placeholder="backend"
            autoComplete="off"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className={inputClass}
          />
        </Field>
        <Field label="Repo" htmlFor="repo">
          <input
            id="repo"
            name="repo"
            required
            placeholder="acme/backend"
            autoComplete="off"
            value={repo}
            onChange={(e) => setRepo(e.target.value)}
            className={inputClass}
          />
        </Field>
        <Field
          label="Recipe path"
          htmlFor="recipe_path"
          hint={
            <>
              Folder with the plain Kubernetes manifests (<Code>deploy/</Code>, <Code>k8s/</Code>) —
              or a recipe file (<Code>deploy.yaml</Code>) pointing at one.
            </>
          }
        >
          <input
            id="recipe_path"
            name="recipe_path"
            value={recipePath}
            required
            autoComplete="off"
            onChange={(e) => setRecipePath(e.target.value)}
            className={inputClass}
          />
        </Field>
        <Field label="Image" htmlFor="image">
          <input
            id="image"
            name="image"
            required
            placeholder="registry.example.com/acme/backend"
            autoComplete="off"
            value={image}
            onChange={(e) => setImage(e.target.value)}
            className={inputClass}
          />
        </Field>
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

export function ConfirmApp({ wsName, name, repo, recipePath, image }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/new"}>‹ New project</Link> / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-lg">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm creation</h3>
        <div className="mb-3 text-xs text-dim">
          This will create the app <b>{name}</b> in workspace <b>{wsName}</b>:
        </div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">repo</TD>
              <TD>
                <Code>{repo}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">recipe path</TD>
              <TD>
                <Code>{recipePath}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">image</TD>
              <TD>
                <Code>{image}</Code>
              </TD>
            </TRow>
          </tbody>
        </Table>
        <form method="post" action={"/workspaces/" + wsName + "/apps"}>
          <input type="hidden" name="name" value={name} />
          <input type="hidden" name="repo" value={repo} />
          <input type="hidden" name="recipe_path" value={recipePath} />
          <input type="hidden" name="image" value={image} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm creation
            </button>
            <Btn href={"/workspaces/" + wsName + "/apps/new"}>Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function NewEnvironmentForm({ wsName, appName }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/" + appName}>‹ {appName}</Link> /{" "}
        <b>New environment</b>
      </Crumb>
      <form
        method="post"
        action={"/workspaces/" + wsName + "/apps/" + appName + "/environments/preview"}
        className="max-w-lg rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Create environment</h3>
        <Field label="Name" htmlFor="name">
          <input
            id="name"
            name="name"
            required
            placeholder="staging"
            autoComplete="off"
            className={inputClass}
          />
        </Field>
        <Field label="Mode" htmlFor="mode">
          <select id="mode" name="mode" defaultValue="auto" className={inputClass}>
            <option value="auto">auto (deploy on POST)</option>
            <option value="manual">manual (approve on GitHub)</option>
          </select>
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
          <input
            id="namespace"
            name="namespace"
            placeholder={wsName + "-<name>"}
            autoComplete="off"
            className={inputClass}
          />
        </Field>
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

export function ConfirmEnvironment({ wsName, appName, name, mode, namespace }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/new"}>
          ‹ New environment
        </Link>{" "}
        / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-lg">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm creation</h3>
        <div className="mb-3 text-xs text-dim">
          This will create environment <b>{name}</b> · app <b>{appName}</b>:
        </div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">mode</TD>
              <TD>
                <Code>{mode}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">namespace</TD>
              <TD>
                <Code>{namespace}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">cluster</TD>
              <TD>
                <Code>{wsName}</Code> workspace cluster
              </TD>
            </TRow>
          </tbody>
        </Table>
        <form method="post" action={"/workspaces/" + wsName + "/apps/" + appName + "/environments"}>
          <input type="hidden" name="name" value={name} />
          <input type="hidden" name="mode" value={mode} />
          <input type="hidden" name="namespace" value={namespace} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm creation
            </button>
            <Btn href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/new"}>
              Cancel
            </Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function AccessForm({ wsName, appName, envName, cur }) {
  const c = cur || {};
  const selected = c.Provider === "" || !c.Provider ? "public" : c.Provider;
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName}>
          ‹ {appName} · {envName}
        </Link>{" "}
        / <b>Access</b>
      </Crumb>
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
        className="max-w-xl rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Access protection</h3>
        <div className="mb-2.5 text-xs text-dim">
          Hostname <Code>{c.Hostname}</Code>. This manages the Cloudflare Access application and
          allow policy for the environment.
        </div>
        <Field label="Provider" htmlFor="provider">
          <select id="provider" name="provider" defaultValue={selected} className={inputClass}>
            <option value="public">public (no Access protection)</option>
            <option value="otp">one-time PIN by email (Cloudflare Access)</option>
            <option value="github">GitHub login (Cloudflare Access)</option>
            <option value="google">Google login (Cloudflare Access)</option>
          </select>
          {!c.CloudflareEnabled ? (
            <small className="mt-1 block text-xs text-dim">
              Cloudflare Access is not configured on the central (set{" "}
              <Code>VERTO_CF_API_TOKEN</Code> and <Code>VERTO_CF_ACCOUNT_ID</Code>); only{" "}
              <b>public</b> can be saved.
            </small>
          ) : null}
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
          <input
            id="allowed_emails"
            name="allowed_emails"
            defaultValue={c.AllowedEmails || ""}
            placeholder="alice@example.com, @example.com"
            autoComplete="off"
            className={inputClass}
          />
        </Field>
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
      <Crumb>
        <Link href={envBase + "/access"}>‹ Access</Link> / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-xl">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm access change</h3>
        <div className="mb-3 text-xs text-dim">
          This will update the Cloudflare Access application/policy for environment{" "}
          <b>{envName}</b>:
        </div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">hostname</TD>
              <TD>
                <Code>{hostname}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">provider</TD>
              <TD>
                <Code>{provider}</Code>
              </TD>
            </TRow>
            {allowedEmails ? (
              <TRow>
                <TD className="font-mono text-xs text-ink">allowed</TD>
                <TD>
                  <Code>{allowedEmails}</Code>
                </TD>
              </TRow>
            ) : null}
          </tbody>
        </Table>
        <form method="post" action={envBase + "/access"}>
          <input type="hidden" name="provider" value={provider} />
          <input type="hidden" name="allowed_emails" value={allowedEmails} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm access change
            </button>
            <Btn href={envBase + "/access"}>Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function DomainForm({ wsName, appName, envName, autoHost }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <Crumb>
        <Link href={envBase}>
          ‹ {appName} · {envName}
        </Link>{" "}
        / <b>Add domain</b>
      </Crumb>
      <form
        method="post"
        action={envBase + "/domains/preview"}
        className="max-w-xl rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Custom domain</h3>
        <div className="mb-2.5 text-xs text-dim">
          The environment already answers on <Code>{autoHost}</Code> (automatic). Add a custom host
          and/or path; the Ingress is created/patched on the next deploy.
        </div>
        <Field
          label="Host"
          htmlFor="host"
          hint="DNS name only (no scheme, port or wildcard). Point its DNS at the cluster ingress first."
        >
          <input
            id="host"
            name="host"
            placeholder="app.example.com"
            autoComplete="off"
            required
            className={inputClass}
          />
        </Field>
        <Field
          label="Path prefix"
          htmlFor="path"
          hint={
            <>
              Defaults to <Code>/</Code>. Use e.g. <Code>/api</Code> to route only a prefix to this
              environment.
            </>
          }
        >
          <input id="path" name="path" defaultValue="/" autoComplete="off" className={inputClass} />
        </Field>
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

export function ConfirmDomain({ wsName, appName, envName, host, path, autoHost }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <Crumb>
        <Link href={envBase + "/domains/new"}>‹ Add domain</Link> / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-xl">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm custom domain</h3>
        <div className="mb-3 text-xs text-dim">
          The next deploy of environment <b>{envName}</b> will generate an Ingress routing:
        </div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">host</TD>
              <TD>
                <Code>{host}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">path</TD>
              <TD>
                <Code>{path}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">automatic host</TD>
              <TD>
                <Code>{autoHost}</Code>
              </TD>
            </TRow>
          </tbody>
        </Table>
        <div className="my-2.5 text-xs text-dim">
          Make sure DNS for <Code>{host}</Code> points at the cluster ingress and TLS covers it.
          Verto does not create DNS records.
        </div>
        <form method="post" action={envBase + "/domains"}>
          <input type="hidden" name="host" value={host} />
          <input type="hidden" name="path" value={path} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm domain
            </button>
            <Btn href={envBase + "/domains/new"}>Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function ConfirmDeleteDomain({ wsName, appName, envName, id, host, path }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  return (
    <Layout>
      <Crumb>
        <Link href={envBase}>
          ‹ {appName} · {envName}
        </Link>{" "}
        / <b>Remove domain</b>
      </Crumb>
      <Card className="max-w-xl">
        <h3 className="mb-1.5 text-[15px] font-semibold">Remove domain</h3>
        <div className="mb-3 text-xs text-dim">
          This removes the custom domain from environment <b>{envName}</b>; the next deploy stops
          routing it in the Ingress.
        </div>
        <Table>
          <tbody>
            <TRow>
              <TD className="font-mono text-xs text-ink">host</TD>
              <TD>
                <Code>{host}</Code>
              </TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">path</TD>
              <TD>
                <Code>{path}</Code>
              </TD>
            </TRow>
          </tbody>
        </Table>
        <form method="post" action={envBase + "/domains/" + id + "/delete"}>
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm removal
            </button>
            <Btn href={envBase}>Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}

export function RemoveEnvironment({ wsName, appName, envName, view }) {
  const envBase = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  const v = view || {};
  return (
    <Layout>
      <Crumb>
        <Link href={envBase}>
          ‹ {appName} · {envName}
        </Link>{" "}
        / <b>Remove</b>
      </Crumb>
      <Card className="max-w-2xl border-red-300">
        <h3 className="mb-1.5 text-[15px] font-semibold text-bad">Remove environment {envName}</h3>
        <div className="mb-3 text-xs text-dim">
          This cannot be undone. Verto will tear down the provisioned data and integrations below
          before deleting the environment.
        </div>
        <Table>
          <tbody>
            {(v.Resources || []).length === 0 ? (
              <TRow>
                <TD className="font-mono text-xs text-ink">provisioned data</TD>
                <TD>none</TD>
              </TRow>
            ) : null}
            {(v.Resources || []).map((res, i) => (
              <TRow key={i}>
                <TD className="font-mono text-xs text-ink">{res.Kind}</TD>
                <TD>
                  <Code>{res.Name}</Code>
                  {res.Kind === "postgres" ? (
                    <span> — backed up with pg_dump, then DROP DATABASE/ROLE</span>
                  ) : res.Kind === "redis" ? (
                    <span> — ACL user deleted</span>
                  ) : res.Kind === "s3" ? (
                    <span> — bucket and scoped key deleted</span>
                  ) : null}
                </TD>
              </TRow>
            ))}
            <TRow>
              <TD className="font-mono text-xs text-ink">variables</TD>
              <TD>{v.Variables} deleted</TD>
            </TRow>
            <TRow>
              <TD className="font-mono text-xs text-ink">custom domains</TD>
              <TD>{v.Domains} deleted (automatic hostname stops routing)</TD>
            </TRow>
            {v.AccessAppID ? (
              <TRow>
                <TD className="font-mono text-xs text-ink">cloudflare access</TD>
                <TD>
                  app <Code>{v.AccessAppID}</Code> deleted
                </TD>
              </TRow>
            ) : null}
            {(v.Integrations || []).map((inItem, i) => (
              <TRow key={i}>
                <TD className="font-mono text-xs text-ink">{inItem.Kind}</TD>
                <TD>
                  project <Code>{inItem.ExternalID}</Code> deleted
                </TD>
              </TRow>
            ))}
            <TRow>
              <TD className="font-mono text-xs text-ink">deploys</TD>
              <TD>deploy history deleted</TD>
            </TRow>
          </tbody>
        </Table>
        <form method="post" action={envBase + "/delete"} className="mt-3">
          <Field
            label={
              <>
                Type <Code>{envName}</Code> to confirm
              </>
            }
            htmlFor="confirm"
          >
            <input id="confirm" name="confirm" autoComplete="off" required className={inputClass} />
          </Field>
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Remove environment
            </button>
            <Btn href={envBase}>Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}
