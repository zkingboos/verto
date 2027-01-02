import { Link } from "@inertiajs/react";
import { Badge, Card, Code, Crumb, Dot, ErrBanner, Layout, OkBanner, PreBlock, Sub } from "../components";
import { phaseTone, podLogURL, stageTone, stateTone } from "../utils";

const stageDotClass = {
  done: "border-green-600 bg-green-600",
  err: "border-red-600 bg-red-600",
  running: "animate-pulse border-amber-500",
  idle: "border-line",
};

const stageTextClass = {
  done: "text-ink",
  err: "text-bad",
  running: "text-warn",
  idle: "text-faint",
};

export function DeployPage({ d }) {
  const events = d.Events || [];
  return (
    <Layout>
      <Crumb>
        <Link
          href={"/workspaces/" + d.WorkspaceName + "/apps/" + d.AppName + "/environments/" + d.EnvName}
        >
          ‹ {d.AppName} · {d.EnvName}
        </Link>{" "}
        / <b>{d.SHA}</b>
      </Crumb>
      <Card>
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          <span className="inline-flex items-center">
            <Dot tone={stateTone(d.State)} />
            {d.AppName}
          </span>
          <Badge>{d.EnvName}</Badge>
          <Badge>ns {d.Namespace}</Badge>
        </h3>
        <Sub>
          SHA {d.SHA} · {d.Image}
        </Sub>
        {d.Actor && d.Actor !== "—" ? <Sub>actor {d.Actor}</Sub> : null}
        {d.RunURL ? (
          <Sub>
            run{" "}
            <a href={d.RunURL} className="text-info hover:underline">
              {d.RunURL}
            </a>
          </Sub>
        ) : null}
        <Sub>created {d.Created}</Sub>
        <div className="mt-3.5 border-t border-dashed border-line pt-3">
          <div className="mb-2 font-mono text-[11px] uppercase tracking-wide text-faint">
            live deploy timeline
          </div>
          {events.map((e, i) => {
            const tone = stageTone(e.Stage, i === events.length - 1);
            return (
              <div
                key={i}
                className={
                  "flex items-baseline gap-2.5 py-1 text-[13.5px] " + stageTextClass[tone]
                }
              >
                <span
                  className={
                    "inline-block h-3.5 w-3.5 shrink-0 self-center rounded-full border-2 " +
                    stageDotClass[tone]
                  }
                />
                <span className="font-mono text-xs">{e.Stage}</span>
                <span className="ml-auto text-right font-mono text-xs">
                  {e.Detail} · {e.When}
                </span>
              </div>
            );
          })}
        </div>
        {d.State === "done" ? (
          <OkBanner className="mt-3">✓ healthy — rollout complete</OkBanner>
        ) : null}
        {d.State === "failed" ? (
          <ErrBanner className="mt-3">✗ deploy failed — see the timeline above</ErrBanner>
        ) : null}
      </Card>
    </Layout>
  );
}

export function PodPage({ wsName, appName, envName, p }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  const containers = p.Containers || [];
  return (
    <Layout>
      <Crumb>
        <Link href={base}>
          ‹ {appName} · {envName}
        </Link>{" "}
        / <b>{p.PodName}</b>
      </Crumb>
      <Card className="mb-4">
        <h3 className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
          {p.HasPod ? <Dot tone={phaseTone(p.Pod.Phase)} /> : null}
          pod {p.PodName}
          <Badge>ns {p.Namespace}</Badge>
        </h3>
        {p.HasPod ? (
          <Sub>
            phase {p.Pod.Phase} · ready {p.Pod.Ready} · restarts {p.Pod.Restarts} · node{" "}
            {p.Pod.Node} · ip {p.Pod.IP} · age {p.Pod.Age}
          </Sub>
        ) : (
          <Sub>no pod metadata yet — refresh health on the environment page</Sub>
        )}
      </Card>
      <Card>
        <h3 className="mb-2.5 text-[15px] font-semibold">Container logs</h3>
        {!p.AgentOnline ? (
          <Sub className="text-warn">
            agent for this cluster is offline — logs are unavailable until it reconnects
          </Sub>
        ) : (
          <>
            <div className="mb-2.5 flex flex-wrap items-center gap-2">
              {containers.length > 1 && p.Container ? (
                <a
                  href={podLogURL(wsName, appName, envName, p.PodName, "", p.Previous, p.Follow)}
                  className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                >
                  all containers
                </a>
              ) : null}
              {containers.map((c) => (
                <a
                  key={c}
                  href={podLogURL(wsName, appName, envName, p.PodName, c, p.Previous, p.Follow)}
                  className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                >
                  container {c}
                </a>
              ))}
            </div>
            <div className="mb-2.5 flex flex-wrap items-center gap-2">
              {p.Previous ? (
                <>
                  <a
                    href={podLogURL(wsName, appName, envName, p.PodName, p.Container, false, p.Follow)}
                    className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                  >
                    current container
                  </a>
                  <Badge>previous (crash) logs</Badge>
                </>
              ) : (
                <a
                  href={podLogURL(wsName, appName, envName, p.PodName, p.Container, true, p.Follow)}
                  className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                >
                  previous container
                </a>
              )}
              {p.Follow ? (
                <>
                  <a
                    href={podLogURL(wsName, appName, envName, p.PodName, p.Container, p.Previous, false)}
                    className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                  >
                    stop follow
                  </a>
                  <Badge>following (5s refresh)</Badge>
                </>
              ) : (
                <a
                  href={podLogURL(wsName, appName, envName, p.PodName, p.Container, p.Previous, true)}
                  className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                >
                  follow
                </a>
              )}
            </div>
            {p.Error ? (
              <Sub className="text-bad">{p.Error}</Sub>
            ) : p.Pending ? (
              <Sub>waiting for the agent to return logs…</Sub>
            ) : (
              <PreBlock className="max-h-[520px]">{p.Logs}</PreBlock>
            )}
          </>
        )}
        <Sub>
          Logs are collected by the agent with <Code>kubectl logs</Code> (tail 200, current or
          previous container); follow refreshes the page every 5s.
        </Sub>
      </Card>
    </Layout>
  );
}
