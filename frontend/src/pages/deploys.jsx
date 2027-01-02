import { Link } from "@inertiajs/react";

import { Badge as UIBadge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";
import { cn } from "@/lib/utils";
import {
  Badge,
  Code,
  Dot,
  ErrBanner,
  Layout,
  OkBanner,
  PageBreadcrumb,
  PreBlock,
  Sub,
  WarnBanner,
} from "../components";
import { phaseTone, podLogURL, stageTone, stateTone } from "../utils";

const stageDotClass = {
  done: "border-emerald-500 bg-emerald-500",
  err: "border-red-500 bg-red-500",
  running: "animate-pulse border-amber-500 bg-background",
  idle: "border-border bg-background",
};

const stageTextClass = {
  done: "text-foreground",
  err: "text-red-700",
  running: "text-amber-700",
  idle: "text-muted-foreground",
};

export function DeployPage({ d }) {
  const events = d.Events || [];
  return (
    <Layout>
      <PageBreadcrumb
        items={[
          {
            label: d.AppName + " · " + d.EnvName,
            href:
              "/workspaces/" +
              d.WorkspaceName +
              "/apps/" +
              d.AppName +
              "/environments/" +
              d.EnvName,
          },
        ]}
        current={<span className="font-mono text-xs">{d.SHA}</span>}
      />
      <Card>
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2">
            <Dot tone={stateTone(d.State)} />
            <span className="min-w-0 [overflow-wrap:anywhere]">{d.AppName}</span>
            <Badge>{d.EnvName}</Badge>
            <UIBadge variant="outline" className="font-mono text-[11px]">
              ns {d.Namespace}
            </UIBadge>
          </CardTitle>
          <CardDescription className="grid grid-cols-[minmax(0,1fr)] gap-1 pt-1">
            <span className="min-w-0 font-mono text-xs text-foreground/80 [overflow-wrap:anywhere]">
              SHA {d.SHA} · {d.Image}
            </span>
            {d.Source && d.Source !== "—" ? <span className="min-w-0 [overflow-wrap:anywhere]">deployed by {d.Source}</span> : null}
            {/^https?:\/\//i.test(d.RunURL || "") ? (
              <span className="min-w-0 [overflow-wrap:anywhere]">
                run{" "}
                <a
                  href={d.RunURL}
                  target="_blank"
                  rel="noreferrer"
                  className="font-medium text-primary underline-offset-4 [overflow-wrap:anywhere] hover:underline"
                >
                  {d.RunURL}
                </a>
              </span>
            ) : null}
            <span>created {d.Created}</span>
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          <Separator />
          <div>
            <div className="mb-3 font-mono text-[11px] tracking-wider text-muted-foreground uppercase">
              live deploy timeline
            </div>
            <ol className="relative ml-1.5 space-y-3 border-l border-border pl-5">
              {events.map((e, i) => {
                const tone = stageTone(e.Stage, i === events.length - 1);
                return (
                  <li
                    key={i}
                    className="relative flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[13.5px]"
                  >
                    <span
                      className={cn(
                        "absolute top-1 -left-[26px] size-3 rounded-full border-2",
                        stageDotClass[tone],
                      )}
                    />
                    <span className={cn("font-mono text-xs font-medium", stageTextClass[tone])}>
                      {e.Stage}
                    </span>
                    <span className="ml-auto min-w-0 max-w-full text-right font-mono text-xs text-muted-foreground [overflow-wrap:anywhere]">
                      {e.Detail} · {e.When}
                    </span>
                  </li>
                );
              })}
            </ol>
          </div>
          {d.State === "done" ? <OkBanner>healthy — rollout complete</OkBanner> : null}
          {d.State === "failed" ? (
            <ErrBanner>deploy failed — see the timeline above</ErrBanner>
          ) : null}
        </CardContent>
      </Card>
    </Layout>
  );
}

export function PodPage({ wsName, appName, envName, p }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName;
  const containers = p.Containers || [];
  return (
    <Layout>
      <PageBreadcrumb
        items={[{ label: appName + " · " + envName, href: base }]}
        current={<span className="font-mono text-xs">{p.PodName}</span>}
      />
      <Card className="mb-4">
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2">
            {p.HasPod ? <Dot tone={phaseTone(p.Pod.Phase)} /> : null}
            <span className="min-w-0 [overflow-wrap:anywhere]">pod {p.PodName}</span>
            <UIBadge variant="outline" className="font-mono text-[11px]">
              ns {p.Namespace}
            </UIBadge>
          </CardTitle>
          {p.HasPod ? (
            <CardDescription className="font-mono text-xs">
              phase {p.Pod.Phase} · ready {p.Pod.Ready} · restarts {p.Pod.Restarts} · node{" "}
              {p.Pod.Node} · ip {p.Pod.IP} · age {p.Pod.Age}
            </CardDescription>
          ) : (
            <CardDescription>
              no pod metadata yet — refresh health on the environment page
            </CardDescription>
          )}
        </CardHeader>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Container logs</CardTitle>
        </CardHeader>
        <CardContent className="grid gap-3">
          {!p.AgentOnline ? (
            <WarnBanner>
              agent for this cluster is offline — logs are unavailable until it reconnects
            </WarnBanner>
          ) : (
            <>
              <div className="flex flex-wrap items-center gap-2">
                {containers.length > 1 && p.Container ? (
                  <Button asChild variant="outline" size="xs">
                    <Link
                      href={podLogURL(wsName, appName, envName, p.PodName, "", p.Previous, p.Follow)}
                    >
                      all containers
                    </Link>
                  </Button>
                ) : null}
                {containers.map((c) => (
                  <Button
                    key={c}
                    asChild
                    variant={p.Container === c ? "default" : "outline"}
                    size="xs"
                  >
                    <Link
                      href={podLogURL(wsName, appName, envName, p.PodName, c, p.Previous, p.Follow)}
                    >
                      container {c}
                    </Link>
                  </Button>
                ))}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {p.Previous ? (
                  <>
                    <Button asChild variant="outline" size="xs">
                      <Link
                        href={podLogURL(wsName, appName, envName, p.PodName, p.Container, false, p.Follow)}
                      >
                        current container
                      </Link>
                    </Button>
                    <Badge>previous (crash) logs</Badge>
                  </>
                ) : (
                  <Button asChild variant="outline" size="xs">
                    <Link
                      href={podLogURL(wsName, appName, envName, p.PodName, p.Container, true, p.Follow)}
                    >
                      previous container
                    </Link>
                  </Button>
                )}
                {p.Follow ? (
                  <>
                    <Button asChild variant="outline" size="xs">
                      <Link
                        href={podLogURL(wsName, appName, envName, p.PodName, p.Container, p.Previous, false)}
                      >
                        stop follow
                      </Link>
                    </Button>
                    <Badge tone="brand">following (5s refresh)</Badge>
                  </>
                ) : (
                  <Button asChild variant="outline" size="xs">
                    <Link
                      href={podLogURL(wsName, appName, envName, p.PodName, p.Container, p.Previous, true)}
                    >
                      follow
                    </Link>
                  </Button>
                )}
              </div>
              {p.Error ? (
                <Sub className="text-destructive">{p.Error}</Sub>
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
        </CardContent>
      </Card>
    </Layout>
  );
}
