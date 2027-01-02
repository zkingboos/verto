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
  Sub,
  TD,
  TH,
  TRow,
  Table,
  inputClass,
} from "../components";

export function ClustersPage({ agents = [] }) {
  return (
    <Layout>
      {agents.length === 0 ? (
        <Empty>
          No agents registered yet. Register the cluster below to generate its agent token.
        </Empty>
      ) : null}
      <Actions className="mb-3">
        <Btn primary small href="/clusters/new">
          ＋ Register agent
        </Btn>
      </Actions>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {agents.map((ag) => {
          const snap = ag.Snapshot || {};
          const nodes = snap.Nodes || [];
          const workloads = snap.Workloads || [];
          const events = snap.Events || [];
          return (
            <Card key={ag.Cluster}>
              <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
                <span className="inline-flex items-center">
                  <Dot tone={ag.Online ? "ok" : "warn"} />
                  {ag.Cluster}
                </span>
              </h3>
              <Sub>
                agent {ag.Version} · {ag.Status}
              </Sub>
              <div
                className={
                  "mt-2 font-mono text-xs " + (ag.Online ? "text-faint" : "text-warn")
                }
              >
                {ag.Online ? (
                  <span>last check-in: {ag.LastSeen}</span>
                ) : (
                  <span>last check-in: {ag.LastSeen} — reconnecting with backoff</span>
                )}
              </div>
              <form method="post" action={"/clusters/" + ag.Cluster + "/sync"} className="mt-2.5">
                <button
                  type="submit"
                  className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                >
                  Sync cluster snapshot
                </button>
              </form>
              {snap.Error ? <Sub className="text-bad">snapshot error: {snap.Error}</Sub> : null}
              {snap.HasData ? (
                <>
                  <Sub>snapshot {snap.Updated}</Sub>
                  {nodes.length > 0 ? (
                    <Table className="mt-2">
                      <thead>
                        <tr>
                          <TH>node</TH>
                          <TH>ready</TH>
                          <TH>role</TH>
                          <TH>version</TH>
                          <TH>cpu</TH>
                          <TH>memory</TH>
                          <TH>age</TH>
                        </tr>
                      </thead>
                      <tbody>
                        {nodes.map((n) => (
                          <TRow key={n.Name}>
                            <TD>{n.Name}</TD>
                            <TD>
                              {n.Ready ? (
                                <span className="inline-flex items-center text-good">
                                  <Dot tone="ok" /> ready
                                </span>
                              ) : (
                                <span className="inline-flex items-center text-bad">
                                  <Dot tone="err" /> not ready
                                </span>
                              )}
                            </TD>
                            <TD>{n.Roles}</TD>
                            <TD>{n.Version}</TD>
                            <TD>{n.CPU}</TD>
                            <TD>{n.Memory}</TD>
                            <TD>{n.Age}</TD>
                          </TRow>
                        ))}
                      </tbody>
                    </Table>
                  ) : null}
                  {workloads.length > 0 ? (
                    <Table className="mt-2">
                      <thead>
                        <tr>
                          <TH>workload</TH>
                          <TH>namespace</TH>
                          <TH>ready</TH>
                          <TH>age</TH>
                        </tr>
                      </thead>
                      <tbody>
                        {workloads.map((w, i) => (
                          <TRow key={i}>
                            <TD>
                              {w.Kind}/{w.Name}
                            </TD>
                            <TD>{w.Namespace}</TD>
                            <TD>{w.Ready}</TD>
                            <TD>{w.Age}</TD>
                          </TRow>
                        ))}
                      </tbody>
                    </Table>
                  ) : null}
                  {events.length > 0 ? (
                    <Table className="mt-2">
                      <thead>
                        <tr>
                          <TH>event</TH>
                          <TH>namespace</TH>
                          <TH>object</TH>
                          <TH>message</TH>
                          <TH>when</TH>
                        </tr>
                      </thead>
                      <tbody>
                        {events.map((e, i) => (
                          <TRow key={i}>
                            <TD>
                              {e.Type}/{e.Reason}
                            </TD>
                            <TD>{e.Namespace}</TD>
                            <TD>{e.Object}</TD>
                            <TD>{e.Message}</TD>
                            <TD>{e.When}</TD>
                          </TRow>
                        ))}
                      </tbody>
                    </Table>
                  ) : null}
                  {nodes.length === 0 && workloads.length === 0 && events.length === 0 ? (
                    <Sub>snapshot is empty</Sub>
                  ) : null}
                </>
              ) : snap.Error ? null : (
                <Sub>no cluster snapshot yet — click Sync cluster snapshot</Sub>
              )}
            </Card>
          );
        })}
      </div>
    </Layout>
  );
}

export function NewAgentForm() {
  return (
    <Layout>
      <Crumb>
        <Link href="/clusters">‹ Clusters</Link> / <b>Register agent</b>
      </Crumb>
      <form
        method="post"
        action="/clusters/preview"
        className="max-w-lg rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Register cluster agent</h3>
        <Field
          label="Cluster name"
          htmlFor="cluster"
          hint="Must match the cluster name used by workspaces bound to it."
        >
          <input
            id="cluster"
            name="cluster"
            required
            placeholder="dev-c"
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

export function ConfirmAgent({ cluster }) {
  return (
    <Layout>
      <Crumb>
        <Link href="/clusters/new">‹ Register agent</Link> / <b>Confirm</b>
      </Crumb>
      <Card className="max-w-lg">
        <h3 className="mb-1.5 text-[15px] font-semibold">Confirm registration</h3>
        <div className="mb-3 text-xs text-dim">
          This will register the agent for cluster <b>{cluster}</b> and generate its token (shown
          once).
        </div>
        <form method="post" action="/clusters">
          <input type="hidden" name="cluster" value={cluster} />
          <Actions>
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Confirm and generate token
            </button>
            <Btn href="/clusters/new">Cancel</Btn>
          </Actions>
        </form>
      </Card>
    </Layout>
  );
}
