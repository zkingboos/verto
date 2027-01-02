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

const MEMORY_UNITS = {
  "": 1,
  Ki: 1024,
  Mi: 1024 ** 2,
  Gi: 1024 ** 3,
  Ti: 1024 ** 4,
  Pi: 1024 ** 5,
  Ei: 1024 ** 6,
  k: 1e3,
  K: 1e3,
  M: 1e6,
  G: 1e9,
  T: 1e12,
  P: 1e15,
  E: 1e18,
};

function trimDecimals(val, digits = 1) {
  return Number(val.toFixed(digits)).toString();
}

/**
 * Format a Kubernetes memory quantity (e.g. "19380904Ki", "512Mi", "4Gi")
 * into a human-readable IEC unit string (e.g. "18.5 GiB", "512 MiB", "4 GiB").
 * Returns the original value if empty or unparseable.
 */
export function formatK8sMemory(raw) {
  if (raw == null) return "";
  const s = String(raw).trim();
  if (!s || s === "-") return s;
  const m = s.match(/^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]{0,2})$/);
  if (!m) return s;
  const num = Number(m[1]);
  const mult = MEMORY_UNITS[m[2]];
  if (!Number.isFinite(num) || !mult) return s;
  const bytes = num * mult;
  if (bytes < 1024) return `${trimDecimals(bytes, 0)} B`;
  const units = ["KiB", "MiB", "GiB", "TiB", "PiB", "EiB"];
  let value = bytes;
  let idx = -1;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${trimDecimals(value, 1)} ${units[idx]}`;
}

/**
 * Format a Kubernetes CPU quantity (e.g. "2000m", "500m", "4")
 * into a human-readable vCPU string (e.g. "2 vCPU", "0.5 vCPU", "4 vCPU").
 * Returns the original value if empty or unparseable.
 */
export function formatK8sCPU(raw) {
  if (raw == null) return "";
  const s = String(raw).trim();
  if (!s || s === "-") return s;
  const m = s.match(/^([0-9]+(?:\.[0-9]+)?)\s*([num]?)$/);
  if (!m) return s;
  const num = Number(m[1]);
  if (!Number.isFinite(num)) return s;
  let cores = num;
  if (m[2] === "m") cores = num / 1e3;
  else if (m[2] === "u") cores = num / 1e6;
  else if (m[2] === "n") cores = num / 1e9;
  const digits = cores < 0.1 && cores > 0 ? 3 : 2;
  return `${trimDecimals(cores, digits)} vCPU`;
}

/** Format a byte count with IEC units (e.g. 52428800 -> "50 MiB"). */
export function formatBytes(bytes) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let value = Number(bytes) || 0;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${trimDecimals(value)} ${units[unit]}`;
}
