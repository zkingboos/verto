import { useEffect, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  KeyRound,
  Lock,
  Plus,
  RefreshCw,
  RotateCw,
  Search,
  Trash2,
  X,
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
import {
  Badge,
  Code,
  CodeBlock,
  Field,
  Section,
  Sub,
  WarnBanner,
} from "../components";
import { sealingAvailable, sealLabel, sealValue } from "../lib/seal";

async function jsonRequest(url, options = {}) {
  const res = await fetch(url, {
    credentials: "same-origin",
    headers: { Accept: "application/json", ...(options.headers || {}) },
    ...options,
  });
  let body = null;
  try {
    body = await res.json();
  } catch {
    body = null;
  }
  if (!res.ok) {
    const err = new Error((body && body.error) || `Request failed (${res.status})`);
    err.code = body && body.code;
    err.status = res.status;
    throw err;
  }
  return body;
}

function syncBadgeTone(synced, gen, obsGen) {
  if (synced === "True" && obsGen >= gen) return "ok";
  if (synced === "False") return "err";
  return "warn";
}

function prStateTone(state) {
  if (state === "merged") return "ok";
  if (state === "closed") return "err";
  return "roll";
}

export function SealedSecretsSection({ envBase }) {
  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [notice, setNotice] = useState("");

  // Allowlist form
  const [newRepo, setNewRepo] = useState("");

  // Editor state
  const [editing, setEditing] = useState(null); // { secret, key }
  const [mode, setMode] = useState("update"); // "update" | "add"
  const [keyInput, setKeyInput] = useState("");
  const [plaintext, setPlaintext] = useState("");
  const [plan, setPlan] = useState(null);
  const [selectedRepo, setSelectedRepo] = useState("");
  const [selectedFiles, setSelectedFiles] = useState({}); // { [path]: blob_sha }
  const [manualPath, setManualPath] = useState("");
  const [pasteCiphertext, setPasteCiphertext] = useState("");
  const [copied, setCopied] = useState(false);

  const webCryptoOK = sealingAvailable();

  async function load(opts = {}) {
    setErr("");
    try {
      const qs = opts.cert ? "?cert=1" : "";
      const body = await jsonRequest(`${envBase}/sealed-secrets${qs}`);
      setData(body);
      return body;
    } catch (e) {
      setErr(e.message);
      return null;
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    load();
  }, [envBase]);

  async function handleRefresh() {
    setBusy(true);
    setErr("");
    setNotice("");
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/refresh`, { method: "POST" });
      setData(body);
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function handleAddRepo(e) {
    e.preventDefault();
    if (!newRepo.trim()) return;
    setBusy(true);
    setErr("");
    setNotice("");
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/repos`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ repo: newRepo.trim() }),
      });
      setData((prev) => (prev ? { ...prev, repos: body.repos } : prev));
      setNewRepo("");
      setNotice("Repository added to allowlist.");
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteRepo(repo) {
    setBusy(true);
    setErr("");
    setNotice("");
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/repos/delete`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ repo }),
      });
      setData((prev) => (prev ? { ...prev, repos: body.repos } : prev));
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  function openEditor(secret, initialKey = "") {
    setEditing(secret);
    setMode(initialKey ? "update" : secret.keys.length > 0 ? "update" : "add");
    setKeyInput(initialKey || secret.keys[0] || "");
    setPlaintext("");
    setPlan(null);
    setSelectedRepo("");
    setSelectedFiles({});
    setManualPath("");
    setPasteCiphertext("");
    setCopied(false);
    setErr("");
    setNotice("");
  }

  function closeEditor() {
    setEditing(null);
    setPlaintext("");
    setPlan(null);
    setPasteCiphertext("");
    setSelectedFiles({});
  }

  async function handlePlan() {
    const key = keyInput.trim();
    if (!editing || !key) return;
    setBusy(true);
    setErr("");
    setNotice("");
    setPlan(null);
    setSelectedFiles({});
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/plan`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ secret: editing.name, key }),
      });
      setPlan(body);
      const firstWithMatches = (body.plans || []).find((p) => (p.matches || []).length > 0);
      if (firstWithMatches) {
        setSelectedRepo(firstWithMatches.repo);
        const sel = {};
        for (const m of firstWithMatches.matches) {
          sel[m.path] = m.blob_sha;
        }
        setSelectedFiles(sel);
      } else if (body.plans && body.plans.length > 0) {
        setSelectedRepo(body.plans[0].repo);
      }
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function sealInBrowser() {
    if (!editing) throw new Error("No SealedSecret selected.");
    if (!plaintext) throw new Error("Enter a value to seal.");
    const latest = await load({ cert: true });
    if (!latest || !latest.cert || !latest.cert.spki) {
      throw new Error(
        (latest && latest.cert_error) || "Could not fetch the controller's sealing certificate.",
      );
    }
    const refreshed = (latest.secrets || []).find((s) => s.name === editing.name);
    if (!refreshed) {
      throw new Error("SealedSecret no longer exists in this namespace.");
    }
    const scope = refreshed.scope;
    const namespace = refreshed.namespace || editing.namespace;
    const label = sealLabel(scope, namespace, editing.name);
    const ciphertext = await sealValue({
      spki: latest.cert.spki,
      label,
      plaintext,
    });
    return {
      ciphertext,
      scope,
      certFingerprint: latest.cert.fingerprint || "",
    };
  }

  async function handleManualSeal() {
    setBusy(true);
    setErr("");
    setNotice("");
    try {
      const sealed = await sealInBrowser();
      setPasteCiphertext(sealed.ciphertext);
      setPlaintext("");
      setNotice("Sealed in your browser. Copy the ciphertext below and paste it into your repo.");
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function handleApply() {
    const key = keyInput.trim();
    if (!editing || !key) return;
    const targets = Object.entries(selectedFiles).map(([path, blob_sha]) => ({
      path,
      blob_sha: blob_sha || "",
    }));
    if (manualPath.trim()) {
      const clean = manualPath.trim().replace(/^\/+/, "");
      if (!targets.some((t) => t.path === clean)) {
        targets.push({ path: clean, blob_sha: "" });
      }
    }
    if (!selectedRepo) {
      setErr("Choose a repository.");
      return;
    }
    if (targets.length === 0) {
      setErr("Select at least one file (or enter a file path).");
      return;
    }
    setBusy(true);
    setErr("");
    setNotice("");
    let sealed;
    try {
      sealed = await sealInBrowser();
    } catch (e) {
      setErr(e.message);
      setBusy(false);
      return;
    }
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/apply`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          secret: editing.name,
          key,
          ciphertext: sealed.ciphertext,
          scope: sealed.scope,
          cert_fingerprint: sealed.certFingerprint,
          repo: selectedRepo,
          targets,
        }),
      });
      setPlaintext("");
      setNotice(`Pull request opened: ${body.change.pr_url}`);
      setEditing(null);
      setPlan(null);
      await load();
    } catch (e) {
      setErr(e.message);
      if (e.code === "unsafe_insert" || e.code === "ciphertext_not_found") {
        setPasteCiphertext(sealed.ciphertext);
        setPlaintext("");
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleRefreshChange(id) {
    setBusy(true);
    setErr("");
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/changes/${id}/refresh`, {
        method: "POST",
      });
      setData((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          changes: (prev.changes || []).map((c) => (c.id === id ? body.change : c)),
        };
      });
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  async function handleRestart(secretName) {
    setBusy(true);
    setErr("");
    setNotice("");
    try {
      const body = await jsonRequest(`${envBase}/sealed-secrets/restart`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ secret: secretName }),
      });
      const list = body.restarted || [];
      setNotice(
        list.length > 0
          ? `Restarted: ${list.join(", ")}`
          : `No workloads in this namespace reference ${secretName}.`,
      );
    } catch (e) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  }

  function toggleFile(path, blobSHA) {
    setSelectedFiles((prev) => {
      const next = { ...prev };
      if (path in next) delete next[path];
      else next[path] = blobSHA;
      return next;
    });
  }

  async function copyCiphertext() {
    try {
      await navigator.clipboard.writeText(pasteCiphertext);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // ignore clipboard errors
    }
  }

  const secrets = (data && data.secrets) || [];
  const repos = (data && data.repos) || [];
  const changes = (data && data.changes) || [];
  const activePlan =
    plan && (plan.plans || []).find((p) => p.repo === selectedRepo) || null;

  return (
    <Section title="SealedSecrets (GitOps PR)">
      <div className="space-y-4">
        <Sub>
          Change or add keys of a Bitnami SealedSecret by opening a GitHub pull request. Values are
          sealed in your browser using the controller&apos;s public certificate; Verto never sees
          or stores plaintext and never edits cluster Secrets directly.
        </Sub>

        {!webCryptoOK ? (
          <WarnBanner>
            Browser encryption (WebCrypto) is unavailable on this origin. Open Verto over HTTPS (or
            localhost) to seal values safely.
          </WarnBanner>
        ) : null}

        {err ? <WarnBanner>{err}</WarnBanner> : null}
        {notice ? (
          <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
            {notice}
          </div>
        ) : null}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={handleRefresh}
            disabled={busy || loading}
          >
            <RefreshCw className={busy ? "animate-spin" : ""} />
            Refresh SealedSecrets
          </Button>
          {data && data.updated ? <Sub>snapshot {data.updated}</Sub> : null}
          {data && data.error ? <Sub className="text-destructive">{data.error}</Sub> : null}
          {data && data.has_data && !data.available ? (
            <Sub>No SealedSecrets CRD found in this cluster.</Sub>
          ) : null}
        </div>

        {/* Live SealedSecrets table */}
        {loading ? (
          <Sub>Loading SealedSecrets…</Sub>
        ) : secrets.length > 0 ? (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>sealed secret</TableHead>
                <TableHead>scope</TableHead>
                <TableHead>keys</TableHead>
                <TableHead>status</TableHead>
                <TableHead className="text-right">actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {secrets.map((sec) => (
                <TableRow key={sec.name}>
                  <TableCell>
                    <Code>{sec.name}</Code>
                  </TableCell>
                  <TableCell>
                    <Badge variant="outline">{sec.scope}</Badge>
                  </TableCell>
                  <TableCell>
                    {sec.legacy_data ? (
                      <Sub>legacy spec.data</Sub>
                    ) : sec.keys.length > 0 ? (
                      <div className="flex flex-wrap gap-1">
                        {sec.keys.map((k) => (
                          <button
                            key={k}
                            type="button"
                            disabled={!data.can_edit}
                            onClick={() => openEditor(sec, k)}
                            className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] hover:bg-muted disabled:cursor-default"
                            title={data.can_edit ? `Update ${k}` : k}
                          >
                            {k}
                          </button>
                        ))}
                      </div>
                    ) : (
                      <Sub>no keys</Sub>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge tone={syncBadgeTone(sec.synced, sec.generation, sec.observed_generation)}>
                      {sec.synced === "True"
                        ? sec.observed_generation >= sec.generation
                          ? "Synced"
                          : "Syncing"
                        : sec.synced === "False"
                          ? "Failed"
                          : "Unknown"}
                    </Badge>
                    {sec.message ? <div className="mt-0.5 text-[11px] text-muted-foreground">{sec.message}</div> : null}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1.5">
                      {data.can_edit && !sec.legacy_data ? (
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => openEditor(sec)}
                        >
                          <KeyRound />
                          Edit / Add
                        </Button>
                      ) : null}
                      {data.can_restart ? (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => handleRestart(sec.name)}
                          disabled={busy}
                          title="Restart workloads consuming this Secret"
                        >
                          <RotateCw />
                          Restart
                        </Button>
                      ) : null}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        ) : data && data.has_data && data.available ? (
          <Sub>No user-managed SealedSecrets found in this namespace.</Sub>
        ) : null}

        {/* Editor panel */}
        {editing ? (
          <div className="space-y-4 rounded-lg border bg-muted/20 p-4">
            <div className="flex items-start justify-between gap-2">
              <div>
                <div className="text-sm font-medium">
                  Update SealedSecret <Code>{editing.name}</Code>
                </div>
                <Sub>
                  Namespace <Code>{editing.namespace}</Code> · Scope{" "}
                  <Code>{editing.scope}</Code>
                </Sub>
              </div>
              <Button type="button" variant="ghost" size="sm" onClick={closeEditor}>
                <X />
              </Button>
            </div>

            <div className="flex flex-wrap gap-2">
              <Button
                type="button"
                variant={mode === "update" ? "default" : "outline"}
                size="sm"
                onClick={() => {
                  setMode("update");
                  setKeyInput(editing.keys[0] || "");
                  setPlan(null);
                  setPasteCiphertext("");
                }}
                disabled={editing.keys.length === 0}
              >
                Update existing key
              </Button>
              <Button
                type="button"
                variant={mode === "add" ? "default" : "outline"}
                size="sm"
                onClick={() => {
                  setMode("add");
                  setKeyInput("");
                  setPlan(null);
                  setPasteCiphertext("");
                }}
              >
                <Plus />
                Add new key
              </Button>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Key name" htmlFor="ss-key">
                {mode === "update" && editing.keys.length > 0 ? (
                  <select
                    id="ss-key"
                    value={keyInput}
                    onChange={(e) => {
                      setKeyInput(e.target.value);
                      setPlan(null);
                    }}
                    className="flex h-9 w-full rounded-md border bg-background px-3 py-1 font-mono text-xs"
                  >
                    {editing.keys.map((k) => (
                      <option key={k} value={k}>
                        {k}
                      </option>
                    ))}
                  </select>
                ) : (
                  <Input
                    id="ss-key"
                    value={keyInput}
                    onChange={(e) => {
                      setKeyInput(e.target.value);
                      setPlan(null);
                    }}
                    placeholder="MY_NEW_SECRET"
                    className="font-mono text-xs"
                  />
                )}
              </Field>

              <Field label="New value (sealed in browser)" htmlFor="ss-value">
                <Input
                  id="ss-value"
                  type="password"
                  autoComplete="off"
                  value={plaintext}
                  onChange={(e) => setPlaintext(e.target.value)}
                  placeholder="Enter secret value"
                />
              </Field>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={handlePlan}
                disabled={busy || !keyInput.trim() || repos.length === 0 || !data.github_configured}
              >
                <Search />
                Find in allowlisted repos
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={handleManualSeal}
                disabled={busy || !plaintext || !webCryptoOK}
              >
                <Lock />
                Seal only (copy ciphertext)
              </Button>
              {!data.github_configured ? (
                <Sub>GitHub App not configured — use &quot;Seal only&quot; to copy the ciphertext.</Sub>
              ) : repos.length === 0 ? (
                <Sub>Add a repository to the allowlist below to open pull requests.</Sub>
              ) : null}
            </div>

            {plan ? (
              <div className="space-y-3 rounded-md border bg-background p-3">
                <div className="text-xs font-medium">
                  Repository search results ({plan.operation === "add" ? "new key" : "update key"})
                </div>
                {(plan.plans || []).map((rp) => (
                  <div key={rp.repo} className="space-y-1.5 border-t pt-2 first:border-t-0 first:pt-0">
                    <label className="flex items-center gap-2 text-xs font-medium">
                      <input
                        type="radio"
                        name="ss-repo"
                        checked={selectedRepo === rp.repo}
                        onChange={() => {
                          setSelectedRepo(rp.repo);
                          const sel = {};
                          for (const m of rp.matches || []) sel[m.path] = m.blob_sha;
                          setSelectedFiles(sel);
                        }}
                      />
                      <Code>{rp.repo}</Code>
                      {rp.default_branch ? (
                        <Sub>({rp.default_branch})</Sub>
                      ) : null}
                    </label>
                    {rp.error ? (
                      <div className="pl-5 text-xs text-destructive">{rp.error}</div>
                    ) : (rp.matches || []).length > 0 ? (
                      <div className="space-y-1 pl-5">
                        {rp.matches.map((m) => (
                          <label key={m.path} className="flex items-start gap-2 text-xs">
                            <input
                              type="checkbox"
                              checked={selectedRepo === rp.repo && m.path in selectedFiles}
                              onChange={() => {
                                if (selectedRepo !== rp.repo) {
                                  setSelectedRepo(rp.repo);
                                  setSelectedFiles({ [m.path]: m.blob_sha });
                                } else {
                                  toggleFile(m.path, m.blob_sha);
                                }
                              }}
                              className="mt-0.5"
                            />
                            <span>
                              <Code>{m.path}</Code>{" "}
                              <span className="text-muted-foreground">
                                (line {(m.lines || []).join(", ")}
                                {plan.operation === "add" && (m.keys || []).length > 0
                                  ? ` · has ${m.keys.join(", ")}`
                                  : ""}
                                )
                              </span>
                            </span>
                          </label>
                        ))}
                        {rp.matches.length > 1 ? (
                          <Sub className="text-amber-600 dark:text-amber-400">
                            Multiple occurrences found. Uncheck any file you do not want updated.
                          </Sub>
                        ) : null}
                      </div>
                    ) : (
                      <div className="pl-5 text-xs text-muted-foreground">
                        {plan.operation === "add"
                          ? "No existing keys of this SealedSecret found. You can enter a manifest path below or seal only."
                          : "Current ciphertext not found in this repo (it may be out of sync or encrypted at build time)."}
                      </div>
                    )}
                    {rp.truncated ? (
                      <div className="pl-5 text-[11px] text-amber-600 dark:text-amber-400">
                        Search was truncated due to repository size limits.
                      </div>
                    ) : null}
                  </div>
                ))}

                {activePlan && plan.operation === "add" ? (
                  <Field
                    label="Or specify file path for new key (optional)"
                    htmlFor="ss-manual-path"
                  >
                    <Input
                      id="ss-manual-path"
                      value={manualPath}
                      onChange={(e) => setManualPath(e.target.value)}
                      placeholder="k8s/sealed-secret.yaml"
                      className="font-mono text-xs"
                    />
                  </Field>
                ) : null}

                <div className="flex flex-wrap gap-2 pt-1">
                  <Button
                    type="button"
                    size="sm"
                    onClick={handleApply}
                    disabled={
                      busy ||
                      !plaintext ||
                      !webCryptoOK ||
                      !selectedRepo ||
                      (Object.keys(selectedFiles).length === 0 && !manualPath.trim())
                    }
                  >
                    <Lock />
                    Seal &amp; open pull request
                  </Button>
                </div>
              </div>
            ) : null}

            {pasteCiphertext ? (
              <div className="space-y-2 rounded-md border bg-background p-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-xs font-medium">Sealed ciphertext (safe to commit)</div>
                  <Button type="button" variant="outline" size="sm" onClick={copyCiphertext}>
                    {copied ? <Check /> : <Copy />}
                    {copied ? "Copied" : "Copy"}
                  </Button>
                </div>
                <CodeBlock>{pasteCiphertext}</CodeBlock>
              </div>
            ) : null}
          </div>
        ) : null}

        {/* Recent PRs */}
        {changes.length > 0 ? (
          <div className="space-y-2">
            <div className="text-xs font-medium">Recent pull requests</div>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>PR</TableHead>
                  <TableHead>secret / key</TableHead>
                  <TableHead>state</TableHead>
                  <TableHead>cluster</TableHead>
                  <TableHead className="text-right">actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {changes.map((c) => (
                  <TableRow key={c.id}>
                    <TableCell>
                      <a
                        href={c.pr_url}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 font-mono text-xs text-primary hover:underline"
                      >
                        {c.repo}#{c.pr_number}
                        <ExternalLink className="size-3" />
                      </a>
                      <div className="text-[11px] text-muted-foreground">
                        {c.operation} · by {c.actor || "unknown"}
                      </div>
                    </TableCell>
                    <TableCell>
                      <Code>
                        {c.secret_name}/{c.key_name}
                      </Code>
                    </TableCell>
                    <TableCell>
                      <Badge tone={prStateTone(c.state)}>{c.state}</Badge>
                    </TableCell>
                    <TableCell>
                      {c.applied ? (
                        <Badge
                          tone={
                            c.synced === "True" && c.observed_generation >= c.generation
                              ? "ok"
                              : c.synced === "False"
                                ? "err"
                                : "warn"
                          }
                        >
                          {c.synced === "True" && c.observed_generation >= c.generation
                            ? "Synced"
                            : c.synced === "False"
                              ? "Sync failed"
                              : "Applied"}
                        </Badge>
                      ) : c.state === "merged" ? (
                        <Badge tone="warn">Waiting for cluster</Badge>
                      ) : (
                        <Sub>—</Sub>
                      )}
                    </TableCell>
                    <TableCell className="text-right">
                      <div className="flex justify-end gap-1">
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => handleRefreshChange(c.id)}
                          disabled={busy}
                          title="Check PR and cluster sync status"
                        >
                          <RefreshCw />
                        </Button>
                        {data && data.can_restart && (c.applied || c.state === "merged") ? (
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            onClick={() => handleRestart(c.secret_name)}
                            disabled={busy}
                          >
                            <RotateCw />
                            Restart
                          </Button>
                        ) : null}
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : null}

        {/* Repo allowlist */}
        <div className="space-y-2 border-t pt-3">
          <div className="text-xs font-medium">Allowed repositories for SealedSecret PRs</div>
          {repos.length > 0 ? (
            <div className="flex flex-wrap gap-1.5">
              {repos.map((r) => (
                <span
                  key={r}
                  className="inline-flex items-center gap-1 rounded-md border bg-muted/40 px-2 py-0.5 font-mono text-xs"
                >
                  {r}
                  {data && data.can_manage_repos ? (
                    <button
                      type="button"
                      onClick={() => handleDeleteRepo(r)}
                      disabled={busy}
                      className="text-muted-foreground hover:text-destructive"
                      title={`Remove ${r}`}
                    >
                      <Trash2 className="size-3" />
                    </button>
                  ) : null}
                </span>
              ))}
            </div>
          ) : (
            <Sub>No repositories allowlisted yet.</Sub>
          )}
          {data && data.can_manage_repos ? (
            <form onSubmit={handleAddRepo} className="flex max-w-md items-center gap-2 pt-1">
              <Input
                value={newRepo}
                onChange={(e) => setNewRepo(e.target.value)}
                placeholder="owner/repo"
                className="h-8 font-mono text-xs"
              />
              <Button type="submit" variant="outline" size="sm" disabled={busy || !newRepo.trim()}>
                <Plus />
                Add repo
              </Button>
            </form>
          ) : null}
          <Sub>
            Requires the GitHub App to have <Code>Contents: Read and write</Code> and{" "}
            <Code>Pull requests: Read and write</Code> on allowlisted repositories.
          </Sub>
        </div>
      </div>
    </Section>
  );
}
