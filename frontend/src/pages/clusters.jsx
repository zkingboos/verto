import { Clock, Plus, RefreshCw, Server } from "lucide-react";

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
  Section,
  Sub,
} from "../components";

export function ClustersPage({ agents = [] }) {
  return (
    <Layout>
      <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold tracking-tight">Cluster agents</h2>
          <p className="text-sm text-muted-foreground">
            Agents connect out to the central and report cluster snapshots.
          </p>
        </div>
        <ButtonLink href="/clusters/new" size="sm">
          <Plus />
          Register agent
        </ButtonLink>
      </div>

      {agents.length === 0 ? (
        <Empty icon={Server} className="mb-4">
          No agents registered yet. Register the cluster below to generate its agent token.
        </Empty>
      ) : null}

      <div className="space-y-4">
        {agents.map((ag) => {
          const snap = ag.Snapshot || {};
          const nodes = snap.Nodes || [];
          const workloads = snap.Workloads || [];
          const events = snap.Events || [];
          return (
            <Section
              key={ag.Cluster}
              title={
                <span className="inline-flex items-center gap-2">
                  <Dot tone={ag.Online ? "ok" : "warn"} />
                  <span className="font-mono">{ag.Cluster}</span>
                </span>
              }
              description={`agent ${ag.Version} · ${ag.Status}`}
              action={
                <Badge tone={ag.Online ? "ok" : "warn"}>{ag.Online ? "online" : "offline"}</Badge>
              }
            >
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
                <div className="mt-4 grid gap-4">
                  <Sub>snapshot {snap.Updated}</Sub>

                  {nodes.length > 0 ? (
                    <Table>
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
                        {nodes.map((n) => (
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
                            <TableCell>{n.CPU}</TableCell>
                            <TableCell>{n.Memory}</TableCell>
                            <TableCell className="text-muted-foreground">{n.Age}</TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  ) : null}

                  {workloads.length > 0 ? (
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead>workload</TableHead>
                          <TableHead>namespace</TableHead>
                          <TableHead>ready</TableHead>
                          <TableHead>age</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {workloads.map((w, i) => (
                          <TableRow key={i}>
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
                  ) : null}

                  {events.length > 0 ? (
                    <Table>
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
                        {events.map((e, i) => (
                          <TableRow key={i}>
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
                  ) : null}

                  {nodes.length === 0 && workloads.length === 0 && events.length === 0 ? (
                    <Sub>snapshot is empty</Sub>
                  ) : null}
                </div>
              ) : !snap.Error ? (
                <div className="mt-3">
                  <Sub>no cluster snapshot yet — click Sync cluster snapshot</Sub>
                </div>
              ) : null}
            </Section>
          );
        })}
      </div>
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
