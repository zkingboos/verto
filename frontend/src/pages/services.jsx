import { useState } from "react";
import {
  Box,
  Check,
  Cloud,
  Database,
  Layers,
  Pencil,
  Plus,
  RefreshCw,
  Server,
  Shield,
  Trash2,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Actions,
  Badge,
  Code,
  Empty,
  Field,
  Layout,
  OkBanner,
  Section,
  SelectBox,
  Sub,
} from "../components";

const SERVICE_KINDS = [
  { value: "postgres", label: "PostgreSQL", placeholder: "db.acme.example.com:5432", inClusterPlaceholder: "postgres.verto-services.svc.cluster.local:5432", secretPlaceholder: "verto-services/verto-postgres-admin" },
  { value: "redis", label: "Redis", placeholder: "redis.acme.example.com:6379", inClusterPlaceholder: "redis.verto-services.svc.cluster.local:6379", secretPlaceholder: "verto-services/verto-redis-admin" },
  { value: "s3", label: "S3 / Object Storage", placeholder: "https://s3.acme.example.com", inClusterPlaceholder: "http://garage.verto-services.svc.cluster.local:3900", secretPlaceholder: "verto-services/verto-garage-admin" },
  { value: "sentry", label: "Sentry / Error Tracking", placeholder: "https://sentry.acme.example.com", inClusterPlaceholder: "http://sentry.verto-services.svc.cluster.local:8000", secretPlaceholder: "verto-services/verto-sentry-admin" },
  { value: "monitoring_metrics", label: "Metrics (Prometheus / VictoriaMetrics)", placeholder: "https://metrics.acme.example.com", inClusterPlaceholder: "http://victoria-metrics.monitoring.svc.cluster.local:8428", secretPlaceholder: "monitoring/metrics-auth" },
  { value: "monitoring_logs", label: "Logs (Loki / VictoriaLogs)", placeholder: "https://logs.acme.example.com", inClusterPlaceholder: "http://loki.monitoring.svc.cluster.local:3100", secretPlaceholder: "monitoring/logs-auth" },
  { value: "registry", label: "Container Registry", placeholder: "registry.acme.example.com", inClusterPlaceholder: "registry.verto-services.svc.cluster.local:5000", secretPlaceholder: "verto-services/registry-auth" },
];

const TARGET_MODES = [
  { value: "all", label: "All clusters" },
  { value: "all_excluding", label: "All clusters excluding..." },
  { value: "only", label: "Only selected clusters..." },
];

function kindMeta(kind) {
  return SERVICE_KINDS.find((k) => k.value === kind) || SERVICE_KINDS[0];
}

function emptyDraft(defaultCluster = "") {
  return {
    id: "",
    name: "",
    kind: "postgres",
    scope: "external",
    cluster_name: defaultCluster,
    target_mode: "all",
    target_clusters: [],
    target_clusters_text: "",
    endpoint: "",
    secret_ref: "",
    provider_flavor: "",
    region: "",
    s3_endpoint: "",
    public_host: "",
    public_port: "",
    redis_isolation: "",
    org: "",
    team: "",
    secret_name: "",
    namespace: "",
    username: "",
    has_credentials: false,
  };
}

function draftFromProvider(p) {
  return {
    id: p.id,
    name: p.name,
    kind: p.kind,
    scope: p.scope,
    cluster_name: p.cluster_name || "",
    target_mode: p.target_mode || "all",
    target_clusters: p.target_clusters || [],
    target_clusters_text: (p.target_clusters || []).join(", "),
    endpoint: p.endpoint || "",
    secret_ref: p.secret_ref || "",
    provider_flavor: p.config?.provider_flavor || "",
    region: p.config?.region || "",
    s3_endpoint: p.config?.s3_endpoint || "",
    public_host: p.config?.public_host || "",
    public_port: p.config?.public_port || "",
    redis_isolation: p.config?.redis_isolation || "",
    org: p.config?.org || "",
    team: p.config?.team || "",
    secret_name: p.config?.secret_name || "",
    namespace: p.config?.namespace || "",
    username: p.credentials?.username || "",
    has_credentials: Boolean(p.credentials?.has_credentials),
  };
}

export function ServicesPage({
  providers = [],
  clusters = [],
  saved = false,
  synced = "",
  initialScope = "",
  initialCluster = "",
  initialAdd = false,
}) {
  const [filter, setFilter] = useState(initialScope === "in_cluster" ? "in_cluster" : "all");
  const [showForm, setShowForm] = useState(Boolean(initialAdd) || providers.length === 0);
  const [draft, setDraft] = useState(() => ({
    ...emptyDraft(initialCluster || clusters[0] || ""),
    scope: initialScope === "in_cluster" || initialScope === "external" ? initialScope : "external",
    cluster_name: initialCluster || clusters[0] || "",
  }));

  const isEdit = Boolean(draft.id);
  const meta = kindMeta(draft.kind);

  const filtered = providers.filter((p) => {
    if (filter === "external") return p.scope === "external" && p.kind !== "registry";
    if (filter === "in_cluster") return p.scope === "in_cluster";
    if (filter === "registry") return p.kind === "registry";
    return true;
  });

  const externalCount = providers.filter((p) => p.scope === "external" && p.kind !== "registry").length;
  const inClusterCount = providers.filter((p) => p.scope === "in_cluster").length;
  const registryCount = providers.filter((p) => p.kind === "registry").length;

  const openCreate = (preset = {}) => {
    setDraft({ ...emptyDraft(clusters[0] || ""), ...preset });
    setShowForm(true);
  };

  const openEdit = (p) => {
    setDraft(draftFromProvider(p));
    setShowForm(true);
  };

  const toggleTargetCluster = (cluster) => {
    const current = draft.target_clusters_text
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const exists = current.includes(cluster);
    const next = exists ? current.filter((c) => c !== cluster) : [...current, cluster];
    setDraft({ ...draft, target_clusters: next, target_clusters_text: next.join(", ") });
  };

  const selectedTargets = new Set(
    draft.target_clusters_text
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean),
  );

  return (
    <Layout>
      <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold tracking-tight">Services & providers</h2>
          <p className="text-sm text-muted-foreground">
            2-layer service catalog: configure shared <b>External</b> services with cluster
            targeting rules, or <b>In-Cluster</b> services provisioned via each cluster&apos;s
            outbound agent.
          </p>
        </div>
        <Actions>
          <Button size="sm" variant="outline" onClick={() => openCreate({ kind: "registry", scope: "external" })}>
            <Box />
            Add registry login
          </Button>
          <Button size="sm" onClick={() => openCreate()}>
            <Plus />
            Add service provider
          </Button>
        </Actions>
      </div>

      {saved ? (
        <OkBanner className="mb-4">Service provider saved.</OkBanner>
      ) : null}

      {synced ? (
        <OkBanner className="mb-4">
          Queued <Code>sync_registry_secret</Code> on clusters: <Code>{synced}</Code>.
        </OkBanner>
      ) : null}

      {showForm ? (
        <Section
          className="mb-5"
          title={isEdit ? `Edit provider · ${draft.name}` : "Add service provider"}
          description={
            draft.scope === "in_cluster"
              ? "In-cluster services run inside a single cluster and are reached over ClusterIP DNS by that cluster's Verto Agent."
              : "External services are shared across clusters according to a cluster targeting rule."
          }
          action={
            <Button size="sm" variant="ghost" onClick={() => setShowForm(false)}>
              Close
            </Button>
          }
        >
          <form
            method="post"
            action={isEdit ? `/settings/services/${draft.id}` : "/settings/services"}
            className="grid gap-4"
          >
            <div className="grid gap-4 sm:grid-cols-3">
              <Field label="Provider name" htmlFor="sp-name" hint="Lowercase identifier (e.g. prod-postgres, cluster-a-pg).">
                <Input
                  id="sp-name"
                  name="name"
                  required
                  value={draft.name}
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                  placeholder="prod-postgres"
                  autoComplete="off"
                />
              </Field>

              <Field label="Service kind" htmlFor="sp-kind">
                <SelectBox
                  id="sp-kind"
                  name="kind"
                  value={draft.kind}
                  onValueChange={(v) => setDraft({ ...draft, kind: v })}
                  options={SERVICE_KINDS.map((k) => ({ value: k.value, label: k.label }))}
                />
              </Field>

              <Field label="Layer / scope" htmlFor="sp-scope">
                <SelectBox
                  id="sp-scope"
                  name="scope"
                  value={draft.scope}
                  onValueChange={(v) => setDraft({ ...draft, scope: v })}
                  options={[
                    { value: "external", label: "External (shared across clusters)" },
                    { value: "in_cluster", label: "In-Cluster (agent-provisioned)" },
                  ]}
                />
              </Field>
            </div>

            {draft.kind === "redis" ? (
              <Field
                label="Isolation for new environments"
                htmlFor="sp-redis-isolation"
                hint="Existing environments keep their mode. Database isolation needs Valkey 9.1+ and a password on the default user; Verto refuses to provision on a server that cannot enforce it, it never falls back. Channels stay name-prefixed (pub/sub is server-wide)."
              >
                <SelectBox
                  id="sp-redis-isolation"
                  name="redis_isolation"
                  value={draft.redis_isolation || "prefix"}
                  onValueChange={(v) => setDraft({ ...draft, redis_isolation: v })}
                  options={[
                    { value: "prefix", label: "Key prefix (default, Redis 7+ / Valkey 7.2+)" },
                    { value: "database", label: "One logical database per environment (Valkey 9.1+)" },
                  ]}
                />
              </Field>
            ) : null}

            {draft.scope === "in_cluster" ? (
              <div className="grid gap-4 rounded-lg border border-orange-200/80 bg-orange-50/40 p-4">
                <div className="flex items-start gap-2 text-xs text-muted-foreground">
                  <Shield className="mt-0.5 size-4 shrink-0 text-orange-600" />
                  <span>
                    <b className="text-foreground">Zero central data-plane credentials:</b> Verto
                    Central never stores in-cluster admin passwords or tokens. The cluster&apos;s
                    Verto Agent reads them directly from the in-cluster Kubernetes Secret referenced
                    below.
                  </span>
                </div>
                <div className="grid gap-4 sm:grid-cols-3">
                  <Field label="Target cluster" htmlFor="sp-cluster" hint="Bound strictly to this cluster.">
                    {clusters.length > 0 ? (
                      <SelectBox
                        id="sp-cluster"
                        name="cluster_name"
                        value={draft.cluster_name || clusters[0]}
                        onValueChange={(v) => setDraft({ ...draft, cluster_name: v })}
                        options={(draft.cluster_name && !clusters.includes(draft.cluster_name)
                          ? [draft.cluster_name, ...clusters]
                          : clusters
                        ).map((c) => ({ value: c, label: c }))}
                      />
                    ) : (
                      <Input
                        id="sp-cluster"
                        name="cluster_name"
                        required
                        value={draft.cluster_name}
                        onChange={(e) => setDraft({ ...draft, cluster_name: e.target.value })}
                        placeholder="cluster-a"
                      />
                    )}
                  </Field>
                  <Field label="ClusterIP endpoint" htmlFor="sp-endpoint" hint="Reachable from inside the cluster.">
                    <Input
                      id="sp-endpoint"
                      name="endpoint"
                      required
                      value={draft.endpoint}
                      onChange={(e) => setDraft({ ...draft, endpoint: e.target.value })}
                      placeholder={meta.inClusterPlaceholder}
                    />
                  </Field>
                  <Field label="In-cluster Secret ref" htmlFor="sp-secret-ref" hint="Format: namespace/secret-name">
                    <Input
                      id="sp-secret-ref"
                      name="secret_ref"
                      value={draft.secret_ref}
                      onChange={(e) => setDraft({ ...draft, secret_ref: e.target.value })}
                      placeholder={meta.secretPlaceholder}
                    />
                  </Field>
                </div>
              </div>
            ) : (
              <div className="grid gap-4 rounded-lg border bg-muted/20 p-4">
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Cluster targeting rule" htmlFor="sp-target-mode">
                    <SelectBox
                      id="sp-target-mode"
                      name="target_mode"
                      value={draft.target_mode}
                      onValueChange={(v) => setDraft({ ...draft, target_mode: v })}
                      options={TARGET_MODES}
                    />
                  </Field>
                  <Field label="Endpoint / URL" htmlFor="sp-endpoint">
                    <Input
                      id="sp-endpoint"
                      name="endpoint"
                      required={draft.kind !== "postgres" && draft.kind !== "redis"}
                      value={draft.endpoint}
                      onChange={(e) => setDraft({ ...draft, endpoint: e.target.value })}
                      placeholder={meta.placeholder}
                    />
                  </Field>
                </div>

                {draft.target_mode !== "all" ? (
                  <Field
                    label={
                      draft.target_mode === "only"
                        ? "Only apply to these clusters"
                        : "Exclude these clusters"
                    }
                    htmlFor="sp-target-clusters"
                    hint="Click registered clusters or enter comma-separated cluster names."
                  >
                    {clusters.length > 0 ? (
                      <div className="mb-1.5 flex flex-wrap gap-1.5">
                        {clusters.map((c) => {
                          const active = selectedTargets.has(c);
                          return (
                            <button
                              type="button"
                              key={c}
                              onClick={() => toggleTargetCluster(c)}
                              className={
                                "inline-flex items-center gap-1 rounded-md border px-2.5 py-1 font-mono text-xs transition-colors " +
                                (active
                                  ? "border-primary bg-primary/10 text-primary font-medium"
                                  : "border-border bg-background text-muted-foreground hover:bg-muted")
                              }
                            >
                              {active ? <Check className="size-3" /> : null}
                              {c}
                            </button>
                          );
                        })}
                      </div>
                    ) : null}
                    <Input
                      id="sp-target-clusters"
                      name="target_clusters"
                      required
                      value={draft.target_clusters_text}
                      onChange={(e) => setDraft({ ...draft, target_clusters_text: e.target.value })}
                      placeholder="cluster-a, cluster-b"
                    />
                  </Field>
                ) : null}

                {/* Kind-specific external credentials (never echoed back in plaintext) */}
                {draft.kind === "postgres" ? (
                  <div className="grid gap-4 sm:grid-cols-3">
                    <Field
                      label="Admin DSN"
                      htmlFor="sp-admin-dsn"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "Superuser or CREATEDB+CREATEROLE DSN."}
                    >
                      <Input
                        id="sp-admin-dsn"
                        name="admin_dsn"
                        type="password"
                        placeholder="postgres://admin:password@db.acme.example.com:5432/postgres"
                        autoComplete="new-password"
                      />
                    </Field>
                    <Field label="Public host (optional)" htmlFor="sp-pub-host">
                      <Input
                        id="sp-pub-host"
                        name="public_host"
                        value={draft.public_host}
                        onChange={(e) => setDraft({ ...draft, public_host: e.target.value })}
                        placeholder="db.acme.example.com"
                      />
                    </Field>
                    <Field label="Public port (optional)" htmlFor="sp-pub-port">
                      <Input
                        id="sp-pub-port"
                        name="public_port"
                        value={draft.public_port}
                        onChange={(e) => setDraft({ ...draft, public_port: e.target.value })}
                        placeholder="5432"
                      />
                    </Field>
                  </div>
                ) : null}

                {draft.kind === "redis" ? (
                  <div className="grid gap-4 sm:grid-cols-3">
                    <Field
                      label="Admin URL"
                      htmlFor="sp-admin-url"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "host:port or redis:// URL"}
                    >
                      <Input
                        id="sp-admin-url"
                        name="admin_url"
                        type="password"
                        placeholder="redis://default:password@redis.acme.example.com:6379/0"
                        autoComplete="new-password"
                      />
                    </Field>
                    <Field label="Public host (optional)" htmlFor="sp-pub-host">
                      <Input
                        id="sp-pub-host"
                        name="public_host"
                        value={draft.public_host}
                        onChange={(e) => setDraft({ ...draft, public_host: e.target.value })}
                        placeholder="redis.acme.example.com"
                      />
                    </Field>
                    <Field label="Public port (optional)" htmlFor="sp-pub-port">
                      <Input
                        id="sp-pub-port"
                        name="public_port"
                        value={draft.public_port}
                        onChange={(e) => setDraft({ ...draft, public_port: e.target.value })}
                        placeholder="6379"
                      />
                    </Field>
                  </div>
                ) : null}

                {draft.kind === "s3" ? (
                  <div className="grid gap-4 sm:grid-cols-3">
                    <Field label="Admin API URL" htmlFor="sp-admin-url" hint="e.g. Garage Admin API v2">
                      <Input
                        id="sp-admin-url"
                        name="admin_url"
                        placeholder="http://garage-admin.acme.example.com:3903"
                      />
                    </Field>
                    <Field
                      label="Admin token"
                      htmlFor="sp-admin-token"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "Bearer token"}
                    >
                      <Input
                        id="sp-admin-token"
                        name="admin_token"
                        type="password"
                        placeholder="••••••••"
                        autoComplete="new-password"
                      />
                    </Field>
                    <Field label="Region" htmlFor="sp-region">
                      <Input
                        id="sp-region"
                        name="region"
                        value={draft.region}
                        onChange={(e) => setDraft({ ...draft, region: e.target.value })}
                        placeholder="garage"
                      />
                    </Field>
                  </div>
                ) : null}

                {draft.kind === "sentry" ? (
                  <div className="grid gap-4 sm:grid-cols-3">
                    <Field
                      label="API token"
                      htmlFor="sp-token"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "Sentry / GlitchTip API token"}
                    >
                      <Input id="sp-token" name="token" type="password" placeholder="••••••••" autoComplete="new-password" />
                    </Field>
                    <Field label="Organization slug" htmlFor="sp-org">
                      <Input
                        id="sp-org"
                        name="org"
                        value={draft.org}
                        onChange={(e) => setDraft({ ...draft, org: e.target.value })}
                        placeholder="acme"
                      />
                    </Field>
                    <Field label="Team slug" htmlFor="sp-team">
                      <Input
                        id="sp-team"
                        name="team"
                        value={draft.team}
                        onChange={(e) => setDraft({ ...draft, team: e.target.value })}
                        placeholder="platform"
                      />
                    </Field>
                  </div>
                ) : null}

                {draft.kind === "monitoring_metrics" || draft.kind === "monitoring_logs" ? (
                  <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Backend flavor" htmlFor="sp-flavor">
                      <SelectBox
                        id="sp-flavor"
                        name="provider_flavor"
                        value={
                          draft.provider_flavor ||
                          (draft.kind === "monitoring_metrics" ? "victoriametrics" : "loki")
                        }
                        onValueChange={(v) => setDraft({ ...draft, provider_flavor: v })}
                        options={
                          draft.kind === "monitoring_metrics"
                            ? [
                                { value: "victoriametrics", label: "VictoriaMetrics (PromQL)" },
                                { value: "prometheus", label: "Prometheus (PromQL)" },
                              ]
                            : [
                                { value: "loki", label: "Grafana Loki (LogQL)" },
                                { value: "victorialogs", label: "VictoriaLogs (Loki API)" },
                              ]
                        }
                      />
                    </Field>
                    <Field
                      label="Bearer token (optional)"
                      htmlFor="sp-token"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "Sent as Authorization: Bearer"}
                    >
                      <Input id="sp-token" name="token" type="password" placeholder="••••••••" autoComplete="new-password" />
                    </Field>
                  </div>
                ) : null}

                {draft.kind === "registry" ? (
                  <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                    <Field label="Username" htmlFor="sp-user">
                      <Input
                        id="sp-user"
                        name="username"
                        value={draft.username}
                        onChange={(e) => setDraft({ ...draft, username: e.target.value })}
                        placeholder="robot-pull"
                      />
                    </Field>
                    <Field
                      label="Password / Token"
                      htmlFor="sp-pass"
                      hint={draft.has_credentials ? "Stored (masked). Leave blank to keep." : "PAT or registry password"}
                    >
                      <Input
                        id="sp-pass"
                        name="password"
                        type="password"
                        placeholder="••••••••"
                        autoComplete="new-password"
                      />
                    </Field>
                    <Field label="imagePullSecret name" htmlFor="sp-sec-name" hint="Defaults to verto-registry-<name>">
                      <Input
                        id="sp-sec-name"
                        name="secret_name"
                        value={draft.secret_name}
                        onChange={(e) => setDraft({ ...draft, secret_name: e.target.value })}
                        placeholder="verto-registry-acme"
                      />
                    </Field>
                    <Field label="Default sync namespace" htmlFor="sp-ns" hint="Used for manual sync">
                      <Input
                        id="sp-ns"
                        name="namespace"
                        value={draft.namespace}
                        onChange={(e) => setDraft({ ...draft, namespace: e.target.value })}
                        placeholder="default"
                      />
                    </Field>
                  </div>
                ) : null}
              </div>
            )}

            <Actions>
              <Button type="submit">{isEdit ? "Save changes" : "Create provider"}</Button>
              <Button type="button" variant="outline" onClick={() => setShowForm(false)}>
                Cancel
              </Button>
            </Actions>
          </form>
        </Section>
      ) : null}

      <Tabs value={filter} onValueChange={setFilter} className="mb-4">
        <TabsList className="max-w-full justify-start overflow-x-auto [&>*]:shrink-0">
          <TabsTrigger value="all">All ({providers.length})</TabsTrigger>
          <TabsTrigger value="external">
            <Cloud className="mr-1.5 size-3.5" />
            External ({externalCount})
          </TabsTrigger>
          <TabsTrigger value="in_cluster">
            <Server className="mr-1.5 size-3.5" />
            In-Cluster ({inClusterCount})
          </TabsTrigger>
          <TabsTrigger value="registry">
            <Box className="mr-1.5 size-3.5" />
            Registries ({registryCount})
          </TabsTrigger>
        </TabsList>
      </Tabs>

      <Section
        title="Configured service providers"
        description="In-cluster providers automatically override external providers for their bound cluster. All external credentials are masked."
      >
        {filtered.length === 0 ? (
          <Empty icon={Layers}>
            No service providers in this view yet. Add an external service with cluster targeting or
            an in-cluster service backed by a Kubernetes Secret.
          </Empty>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>name</TableHead>
                <TableHead>kind</TableHead>
                <TableHead>layer &amp; targeting</TableHead>
                <TableHead>endpoint / secret ref</TableHead>
                <TableHead>credentials</TableHead>
                <TableHead>status</TableHead>
                <TableHead className="text-right">actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filtered.map((p) => (
                <TableRow key={p.id}>
                  <TableCell className="font-mono text-xs font-medium">{p.name}</TableCell>
                  <TableCell>
                    <Badge variant="outline" className="font-mono text-[11px]">
                      {p.kind_label}
                    </Badge>
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge tone={p.scope === "in_cluster" ? "brand" : "auto"}>
                        {p.scope === "in_cluster" ? "In-Cluster" : "External"}
                      </Badge>
                      <span className="text-xs text-muted-foreground">{p.targeting_summary}</span>
                    </div>
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    <div>{p.endpoint || "—"}</div>
                    {p.secret_ref ? (
                      <div className="mt-0.5 text-[11px] text-muted-foreground">
                        secret: <Code>{p.secret_ref}</Code>
                      </div>
                    ) : null}
                  </TableCell>
                  <TableCell className="text-xs">
                    {p.scope === "in_cluster" ? (
                      <span className="text-muted-foreground">In-cluster Secret only</span>
                    ) : p.credentials?.has_credentials ? (
                      <span className="font-mono text-muted-foreground">
                        {p.credentials.username ? `${p.credentials.username} · ` : ""}
                        {p.credentials.preview || "••••••••"}
                      </span>
                    ) : (
                      <span className="text-muted-foreground">None</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge tone={p.enabled ? "ok" : "warn"}>
                      {p.enabled ? "enabled" : "disabled"}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="inline-flex items-center gap-1">
                      {p.kind === "registry" && p.enabled ? (
                        <form method="post" action={`/settings/services/${p.id}/sync`}>
                          <Button type="submit" variant="outline" size="xs" title="Sync imagePullSecret to targeted clusters">
                            <RefreshCw />
                            Sync
                          </Button>
                        </form>
                      ) : null}
                      <Button variant="ghost" size="xs" onClick={() => openEdit(p)}>
                        <Pencil />
                        Edit
                      </Button>
                      <form method="post" action={`/settings/services/${p.id}/toggle`}>
                        <Button type="submit" variant="ghost" size="xs">
                          {p.enabled ? "Disable" : "Enable"}
                        </Button>
                      </form>
                      <form method="post" action={`/settings/services/${p.id}/delete`}>
                        <Button type="submit" variant="ghost" size="xs" className="text-destructive">
                          <Trash2 />
                        </Button>
                      </form>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <div className="mt-4">
        <Sub>
          Need to bootstrap in-cluster Postgres, Redis, or Garage? See{" "}
          <Code>examples/in-cluster-services/</Code> for anonymized Kubernetes manifests and Secret
          templates.
        </Sub>
      </div>
    </Layout>
  );
}
