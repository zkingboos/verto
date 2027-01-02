export function stateTone(state) {
  if (state === "done") return "ok";
  if (state === "failed") return "err";
  if (state === "running" || state === "claimed") return "roll";
  return "";
}

export function phaseTone(phase) {
  if (phase === "Running") return "ok";
  if (phase === "Pending") return "warn";
  if (phase === "Failed") return "err";
  return "";
}

export function stageTone(stage, isLast) {
  if (stage === "done") return "done";
  if (stage === "failed") return "err";
  if (stage === "running") return isLast ? "running" : "done";
  return "idle";
}

export function podLogURL(ws, app, env, pod, container, previous, follow) {
  const params = new URLSearchParams();
  if (container) params.set("container", container);
  if (previous) params.set("previous", "1");
  if (follow) params.set("follow", "1");
  const qs = params.toString();
  const base = `/workspaces/${ws}/apps/${app}/environments/${env}/pods/${pod}`;
  return qs ? `${base}?${qs}` : base;
}
