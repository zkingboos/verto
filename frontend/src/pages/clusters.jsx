import { useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Clock,
  Layers,
  Plus,
  RefreshCw,
  Search,
  Server,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";
import {
  Actions,
  Badge,
  ButtonLink,
  Code,
  Dot,
  Empty,
  ErrBanner,
  Field,
  Layout,
  PageBreadcrumb,
  Sub,
  useCan,
} from "../components";
import { formatK8sCPU, formatK8sMemory } from "../utils";

const PAGE_SIZE_OPTIONS = [10, 25, 50, 100];
const DEFAULT_PAGE_SIZE = 25;
const CLUSTER_PAGE_SIZE = 25;

function PaginationBar({ page, pageSize, total, onPageChange, onPageSizeChange, label = "rows" }) {
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const safePage = Math.min(page, totalPages);
  const start = total === 0 ? 0 : (safePage - 1) * pageSize + 1;
  const end = Math.min(total, safePage * pageSize);

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 pt-2 text-xs text-muted-foreground">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono">
          {start}–{end} of {total} {label}
        </span>
        {onPageSizeChange ? (
          <label className="inline-flex items-center gap-1.5">
            <span>per page</span>
            <select
              value={pageSize}
              onChange={(e) => {
                onPageSizeChange(Number(e.target.value));
                onPageChange(1);
              }}
              className="h-7 rounded-md border border-input bg-background px-1.5 font-mono text-xs text-foreground"
            >
              {PAGE_SIZE_OPTIONS.map((sz) => (
                <option key={sz} value={sz}>
                  {sz}
                </option>
              ))}
            </select>
          </label>
        ) : null}
      </div>
      <div className="flex items-center gap-1.5">
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={safePage <= 1}
          onClick={() => onPageChange(safePage - 1)}
        >
          <ChevronLeft className="size-3.5" />
          Prev
        </Button>
        <span className="px-1 font-mono text-[11px]">
          {safePage}/{totalPages}
        </span>
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={safePage >= totalPages}
          onClick={() => onPageChange(safePage + 1)}
        >
          Next
          <ChevronRight className="size-3.5" />
        </Button>
      </div>
    </div>
  );
}

function ClusterCard({ ag, query, defaultExpanded }) {
  const can = useCan();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const [nodePage, setNodePage] = useState(1);
  const [nodePageSize, setNodePageSize] = useState(DEFAULT_PAGE_SIZE);
  const [workloadPage, setWorkloadPage] = useState(1);
  const [eventPage, setEventPage] = useState(1);

  const snap = ag.Snapshot || {};
  const rawNodes = snap.Nodes || [];
  const rawWorkloads = snap.Workloads || [];
  const rawEvents = snap.Events || [];
  const clusterServices = ag.Services || [];

  const q = query.trim().toLowerCase();
  const clusterMatches =
    !q ||
    (ag.Cluster || "").toLowerCase().includes(q) ||
    (ag.Status || "").toLowerCase().includes(q) ||
    (ag.Version || "").toLowerCase().includes(q);

  const nodes = useMemo(() => {
    if (!q || clusterMatches) return rawNodes;
    return rawNodes.filter(
      (n) =>
        (n.Name || "").toLowerCase().includes(q) ||
        (n.Roles || "").toLowerCase().includes(q) ||
        (n.Version || "").toLowerCase().includes(q),
    );
  }, [rawNodes, q, clusterMatches]);

  const workloads = useMemo(() => {
    if (!q || clusterMatches) return rawWorkloads;
    return rawWorkloads.filter(
      (w) =>
        (w.Name || "").toLowerCase().includes(q) ||
        (w.Namespace || "").toLowerCase().includes(q) ||
        (w.Kind || "").toLowerCase().includes(q),
    );
  }, [rawWorkloads, q, clusterMatches]);

  const events = useMemo(() => {
    if (!q || clusterMatches) return rawEvents;
    return rawEvents.filter(
      (e) =>
        (e.Object || "").toLowerCase().includes(q) ||
        (e.Namespace || "").toLowerCase().includes(q) ||
        (e.Reason || "").toLowerCase().includes(q) ||
        (e.Message || "").toLowerCase().includes(q),
    );
  }, [rawEvents, q, clusterMatches]);

  const nodeTotalPages = Math.max(1, Math.ceil(nodes.length / nodePageSize));
  const safeNodePage = Math.min(nodePage, nodeTotalPages);
  const visibleNodes = nodes.slice(
    (safeNodePage - 1) * nodePageSize,
    safeNodePage * nodePageSize,
  );

  const workloadTotalPages = Math.max(1, Math.ceil(workloads.length / DEFAULT_PAGE_SIZE));
  const safeWorkloadPage = Math.min(workloadPage, workloadTotalPages);
  const visibleWorkloads = workloads.slice(
    (safeWorkloadPage - 1) * DEFAULT_PAGE_SIZE,
    safeWorkloadPage * DEFAULT_PAGE_SIZE,
  );

  const eventTotalPages = Math.max(1, Math.ceil(events.length / DEFAULT_PAGE_SIZE));
  const safeEventPage = Math.min(eventPage, eventTotalPages);
  const visibleEvents = events.slice(
    (safeEventPage - 1) * DEFAULT_PAGE_SIZE,
    safeEventPage * DEFAULT_PAGE_SIZE,
  );

  return (
    <section className="overflow-hidden rounded-xl border border-border bg-card shadow-xs">
      <button
        type="button"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
        className="flex w-full flex-wrap items-center justify-between gap-3 px-5 py-4 text-left transition-colors hover:bg-muted/35"
      >
        <div className="min-w-0 space-y-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <ChevronDown
              className={cn(
                "size-4 shrink-0 text-muted-foreground transition-transform",
                expanded ? "rotate-0" : "-rotate-90",
              )}
            />
            <Dot tone={ag.Online ? "ok" : "warn"} />
            <span className="min-w-0 font-mono text-[15px] font-semibold tracking-tight [overflow-wrap:anywhere] text-foreground">
              {ag.Cluster}
            </span>
          </div>
          <p className="pl-6 text-xs text-muted-foreground">
            agent {ag.Version} · {ag.Status}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {snap.HasData ? (
            <>
              <Badge variant="outline" className="font-mono text-[11px]">
                {rawNodes.length} {rawNodes.length === 1 ? "node" : "nodes"}
              </Badge>
              <Badge variant="outline" className="font-mono text-[11px]">
                {rawWorkloads.length} {rawWorkloads.length === 1 ? "workload" : "workloads"}
              </Badge>
              {rawEvents.length > 0 ? (
                <Badge variant="outline" className="font-mono text-[11px]">
                  {rawEvents.length} {rawEvents.length === 1 ? "event" : "events"}
                </Badge>
              ) : null}
            </>
          ) : null}
          <Badge tone={ag.Online ? "ok" : "warn"}>{ag.Online ? "online" : "offline"}</Badge>
        </div>
      </button>

      {expanded ? (
        <div className="border-t border-border/80 px-5 py-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div
              className={
                "inline-flex items-center gap-1.5 font-mono text-xs " +
                (ag.Online ? "text-muted-foreground" : "text-amber-700")
              }
            >
              <Clock className="size-3.5" />
              {ag.Online ? (
                <span>last check-in: {ag.LastSeen}</span>
              ) : (
                <span>last check-in: {ag.LastSeen} — reconnecting with backoff</span>
              )}
            </div>
            <form method="post" action={"/clusters/" + ag.Cluster + "/sync"}>
              <Button type="submit" variant="outline" size="sm">
                <RefreshCw />
                Sync cluster snapshot
              </Button>
            </form>
          </div>

          {snap.Error ? (
            <div className="mt-4">
              <ErrBanner>snapshot error: {snap.Error}</ErrBanner>
            </div>
          ) : null}

          {snap.HasData ? (
            <div className="mt-4 grid gap-5">
              <Sub>snapshot {snap.Updated}</Sub>

              {nodes.length > 0 ? (
                <div className="space-y-1.5">
                  <Table className="min-w-[44rem]">
                    <TableHeader>
                      <TableRow>
                        <TableHead>node</TableHead>
                        <TableHead>ready</TableHead>
                        <TableHead>role</TableHead>
                        <TableHead>version</TableHead>
                        <TableHead>cpu</TableHead>
                        <TableHead>memory</TableHead>
                        <TableHead>age</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {visibleNodes.map((n) => (
                        <TableRow key={n.Name}>
                          <TableCell className="font-medium">{n.Name}</TableCell>
                          <TableCell>
                            {n.Ready ? (
                              <span className="inline-flex items-center gap-1.5 text-emerald-700">
                                <Dot tone="ok" /> ready
                              </span>
                            ) : (
                              <span className="inline-flex items-center gap-1.5 text-red-700">
                                <Dot tone="err" /> not ready
                              </span>
                            )}
                          </TableCell>
                          <TableCell>{n.Roles}</TableCell>
                          <TableCell className="font-mono text-xs">{n.Version}</TableCell>
                          <TableCell title={n.CPU} className="font-mono text-xs">
                            {formatK8sCPU(n.CPU)}
                          </TableCell>
                          <TableCell title={n.Memory} className="font-mono text-xs">
                            {formatK8sMemory(n.Memory)}
                          </TableCell>
                          <TableCell className="text-muted-foreground">{n.Age}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                  {nodes.length > 10 ? (
                    <PaginationBar
                      page={safeNodePage}
                      pageSize={nodePageSize}
                      total={nodes.length}
                      onPageChange={setNodePage}
                      onPageSizeChange={setNodePageSize}
                      label="nodes"
                    />
                  ) : null}
                </div>
              ) : null}

              {workloads.length > 0 ? (
                <div className="space-y-1.5">
                  <Table className="min-w-[32rem]">
                    <TableHeader>
                      <TableRow>
                        <TableHead>workload</TableHead>
                        <TableHead>namespace</TableHead>
                        <TableHead>ready</TableHead>
                        <TableHead>age</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {visibleWorkloads.map((w, i) => (
                        <TableRow key={`${w.Namespace}/${w.Kind}/${w.Name}/${i}`}>
                          <TableCell>
                            {w.Kind}/{w.Name}
                          </TableCell>
                          <TableCell>{w.Namespace}</TableCell>
                          <TableCell>{w.Ready}</TableCell>
                          <TableCell className="text-muted-foreground">{w.Age}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                  {workloads.length > DEFAULT_PAGE_SIZE ? (
                    <PaginationBar
                      page={safeWorkloadPage}
                      pageSize={DEFAULT_PAGE_SIZE}
                      total={workloads.length}
                      onPageChange={setWorkloadPage}
                      label="workloads"
                    />
                  ) : null}
                </div>
              ) : null}

              {events.length > 0 ? (
                <div className="space-y-1.5">
                  <Table className="min-w-[48rem]">
                    <TableHeader>
                      <TableRow>
                        <TableHead>event</TableHead>
                        <TableHead>namespace</TableHead>
                        <TableHead>object</TableHead>
                        <TableHead>message</TableHead>
                        <TableHead>when</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {visibleEvents.map((e, i) => (
                        <TableRow key={`${e.Namespace}/${e.Object}/${e.Reason}/${i}`}>
                          <TableCell>
                            {e.Type}/{e.Reason}
                          </TableCell>
                          <TableCell>{e.Namespace}</TableCell>
                          <TableCell>{e.Object}</TableCell>
                          <TableCell className="max-w-md whitespace-normal">
                            {e.Message}
                          </TableCell>
                          <TableCell className="text-muted-foreground">{e.When}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                  {events.length > DEFAULT_PAGE_SIZE ? (
                    <PaginationBar
                      page={safeEventPage}
                      pageSize={DEFAULT_PAGE_SIZE}
                      total={events.length}
                      onPageChange={setEventPage}
                      label="events"
                    />
                  ) : null}
                </div>
              ) : null}

              {nodes.length === 0 && workloads.length === 0 && events.length === 0 ? (
                <Sub>{q ? "no matching items in this cluster" : "snapshot is empty"}</Sub>
              ) : null}
            </div>
          ) : !snap.Error ? (
            <div className="mt-3">
              <Sub>no cluster snapshot yet — click Sync cluster snapshot</Sub>
            </div>
          ) : null}

          <div className="mt-5 border-t pt-4">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <div className="inline-flex items-center gap-1.5 text-xs font-semibold tracking-tight text-foreground">
                <Layers className="size-3.5 text-primary" />
                Effective services &amp; providers ({clusterServices.length})
              </div>
              {can["settings:services_manage"] || can["cluster:services_manage"] ? (
                <div className="flex flex-wrap items-center gap-1.5">
                  <ButtonLink
                    href={
                      "/settings/services?scope=in_cluster&cluster=" +
                      encodeURIComponent(ag.Cluster) +
                      "&add=1"
                    }
                    variant="outline"
                    size="xs"
                  >
                    <Plus className="size-3" />
                    Add in-cluster service
                  </ButtonLink>
                  <ButtonLink href="/settings/services" variant="ghost" size="xs">
                    Manage services
                  </ButtonLink>
                </div>
              ) : null}
            </div>
            {clusterServices.length === 0 ? (
              <Sub>
                No 2-layer service providers bound to this cluster yet (falling back to global
                central env vars if configured).
              </Sub>
            ) : (
              <Table className="min-w-[40rem]">
                <TableHeader>
                  <TableRow>
                    <TableHead>service</TableHead>
                    <TableHead>provider</TableHead>
                    <TableHead>layer</TableHead>
                    <TableHead>endpoint / secret ref</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {clusterServices.map((svc) => (
                    <TableRow key={svc.id} className={svc.overridden ? "opacity-55" : ""}>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {svc.kind_label}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {svc.name}
                        {svc.overridden ? (
                          <span className="ml-1.5 text-[11px] text-muted-foreground">
                            (overridden by in-cluster)
                          </span>
                        ) : null}
                      </TableCell>
                      <TableCell>
                        <Badge tone={svc.scope === "in_cluster" ? "brand" : "auto"}>
                          {svc.scope === "in_cluster" ? "In-Cluster" : "External"}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {svc.endpoint || "—"}
                        {svc.secret_ref ? (
                          <span className="ml-2 text-muted-foreground">
                            secret: <Code>{svc.secret_ref}</Code>
                          </span>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </div>
        </div>
      ) : null}
    </section>
  );
}

export function ClustersPage({ agents = [] }) {
  const can = useCan();
  const [query, setQuery] = useState("");
  const [clusterPage, setClusterPage] = useState(1);

  const filteredAgents = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return agents;
    return agents.filter((ag) => {
      if ((ag.Cluster || "").toLowerCase().includes(q)) return true;
      if ((ag.Status || "").toLowerCase().includes(q)) return true;
      if ((ag.Version || "").toLowerCase().includes(q)) return true;
      const snap = ag.Snapshot || {};
      if (
        (snap.Nodes || []).some(
          (n) =>
            (n.Name || "").toLowerCase().includes(q) ||
            (n.Roles || "").toLowerCase().includes(q) ||
            (n.Version || "").toLowerCase().includes(q),
        )
      ) {
        return true;
      }
      if (
        (snap.Workloads || []).some(
          (w) =>
            (w.Name || "").toLowerCase().includes(q) ||
            (w.Namespace || "").toLowerCase().includes(q) ||
            (w.Kind || "").toLowerCase().includes(q),
        )
      ) {
        return true;
      }
      if (
        (snap.Events || []).some(
          (e) =>
            (e.Object || "").toLowerCase().includes(q) ||
            (e.Namespace || "").toLowerCase().includes(q) ||
            (e.Reason || "").toLowerCase().includes(q) ||
            (e.Message || "").toLowerCase().includes(q),
        )
      ) {
        return true;
      }
      return false;
    });
  }, [agents, query]);

  const totalClusterPages = Math.max(1, Math.ceil(filteredAgents.length / CLUSTER_PAGE_SIZE));
  const safeClusterPage = Math.min(clusterPage, totalClusterPages);
  const visibleAgents = filteredAgents.slice(
    (safeClusterPage - 1) * CLUSTER_PAGE_SIZE,
    safeClusterPage * CLUSTER_PAGE_SIZE,
  );

  return (
    <Layout>
      <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold tracking-tight">Cluster agents</h2>
          <p className="text-sm text-muted-foreground">
            Agents connect out to the central and report cluster snapshots.
          </p>
        </div>
        {can["cluster:manage"] ? (
          <ButtonLink href="/clusters/new" size="sm">
            <Plus />
            Register agent
          </ButtonLink>
        ) : null}
      </div>

      {agents.length > 0 ? (
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div className="relative w-full max-w-sm">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              type="search"
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setClusterPage(1);
              }}
              placeholder="Filter clusters, nodes, workloads, events..."
              className="pl-8"
            />
          </div>
          <span className="font-mono text-xs text-muted-foreground">
            {filteredAgents.length} of {agents.length}{" "}
            {agents.length === 1 ? "cluster" : "clusters"}
          </span>
        </div>
      ) : null}

      {agents.length === 0 ? (
        <Empty icon={Server} className="mb-4">
          No agents registered yet. Register the cluster below to generate its agent token.
        </Empty>
      ) : filteredAgents.length === 0 ? (
        <Empty icon={Search} className="mb-4">
          No clusters, nodes, or workloads match &ldquo;{query}&rdquo;.
        </Empty>
      ) : null}

      <div className="space-y-4">
        {visibleAgents.map((ag, idx) => (
          <ClusterCard
            key={ag.Cluster}
            ag={ag}
            query={query}
            defaultExpanded={filteredAgents.length <= 3 || idx === 0}
          />
        ))}
      </div>

      {filteredAgents.length > CLUSTER_PAGE_SIZE ? (
        <div className="mt-4">
          <PaginationBar
            page={safeClusterPage}
            pageSize={CLUSTER_PAGE_SIZE}
            total={filteredAgents.length}
            onPageChange={setClusterPage}
            label="clusters"
          />
        </div>
      ) : null}
    </Layout>
  );
}

export function NewAgentForm() {
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Clusters", href: "/clusters" }]} current="Register agent" />
      <Card className="max-w-lg">
        <CardHeader>
          <CardTitle>Register cluster agent</CardTitle>
          <CardDescription>
            Generate a token the agent uses to connect out to the central.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form method="post" action="/clusters/preview" className="grid gap-4">
            <Field
              label="Cluster name"
              htmlFor="cluster"
              hint="Must match the cluster name used by workspaces bound to it."
            >
              <Input id="cluster" name="cluster" required placeholder="dev-c" autoComplete="off" />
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

export function ConfirmAgent({ cluster }) {
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: "Register agent", href: "/clusters/new" }]}
        current="Confirm"
      />
      <Card className="max-w-lg">
        <CardHeader>
          <CardTitle>Confirm registration</CardTitle>
          <CardDescription>
            This will register the agent for cluster <b className="text-foreground">{cluster}</b>{" "}
            and generate its token (shown once).
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form method="post" action="/clusters" className="grid gap-4">
            <input type="hidden" name="cluster" value={cluster} />
            <div className="rounded-lg border bg-muted/30 px-3 py-2.5 text-sm">
              cluster <Code>{cluster}</Code>
            </div>
            <Actions>
              <Button type="submit">Confirm and generate token</Button>
              <ButtonLink href="/clusters/new" variant="outline">
                Cancel
              </ButtonLink>
            </Actions>
          </form>
        </CardContent>
      </Card>
    </Layout>
  );
}
