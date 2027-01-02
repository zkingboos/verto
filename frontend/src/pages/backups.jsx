import { useState } from "react";
import { DatabaseBackup, Download, LoaderCircle, Lock, RotateCcw, Upload } from "lucide-react";

import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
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
  ButtonLink,
  Code,
  Empty,
  ErrBanner,
  Field,
  Layout,
  OkBanner,
  PageBreadcrumb,
  Section,
  SelectBox,
  WarnBanner,
} from "../components";
import { cn } from "@/lib/utils";
import { formatBytes } from "../utils";

const CUSTOM_TARGET = "custom";
const ENCRYPTED_MAGIC = "VERTOENC";

const intervals = [
  { value: "6", label: "Every 6 hours" },
  { value: "12", label: "Every 12 hours" },
  { value: "24", label: "Every day" },
  { value: "168", label: "Every week" },
];

const statusTone = { succeeded: "ok", failed: "err", running: "brand" };

// Posts a form and returns the JSON answer, throwing a readable error.
async function post(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { Accept: "application/json" },
    body,
  });
  const data = await res.json().catch(() => null);
  if (!data) {
    throw new Error("Unexpected answer from the server. Reload the page and try again.");
  }
  if (!res.ok) {
    throw new Error(data.error || "The request failed.");
  }
  return data;
}

// Runs one request at a time, tracking its pending and error state.
function useRequest() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const run = async (url, body) => {
    setPending(true);
    setError("");
    try {
      return await post(url, body);
    } catch (e) {
      setError(e.message);
      return null;
    } finally {
      setPending(false);
    }
  };
  return { pending, error, setError, run };
}

function CheckField({ name, checked, onChange, children }) {
  return (
    <label className="flex items-center gap-2 text-sm font-medium">
      <input
        type="checkbox"
        name={name}
        value="true"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
        className="size-4 accent-primary"
      />
      {children}
    </label>
  );
}

function ConfirmRestoreDialog({ open, onOpenChange, source, pending, error, onConfirm, children }) {
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      <AlertDialogContent>
        <AlertDialogTitle>Restore this backup?</AlertDialogTitle>
        <AlertDialogDescription>
          All workspaces, apps, environments, users and settings are replaced with the content of{" "}
          <span className="font-medium break-all text-foreground">{source}</span>. Anything created
          after that backup is lost. If the restore fails, nothing changes.
        </AlertDialogDescription>
        {children}
        {error ? <ErrBanner>{error}</ErrBanner> : null}
        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={pending}
            onClick={() => onOpenChange(false)}
          >
            Cancel
          </Button>
          <Button type="button" variant="destructive" disabled={pending} onClick={onConfirm}>
            {pending ? <LoaderCircle className="animate-spin" /> : <RotateCcw />}
            {pending ? "Restoring…" : "Replace everything"}
          </Button>
        </div>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/**
 * Upload & restore card, usable on any page.
 *
 * - action: "/settings/backups/restore" (super admins) or "/onboarding/restore"
 *   (setup wizard, only while the instance is empty).
 * - confirm: ask before replacing existing data; turn off on an empty instance.
 */
export function RestoreBackupCard({
  action = "/settings/backups/restore",
  maxUploadBytes = 50 * 1024 * 1024,
  confirm = true,
  title = "Upload & restore",
  description = "Restore the whole instance from one Verto backup file.",
  className,
}) {
  const [file, setFile] = useState(null);
  const [encrypted, setEncrypted] = useState(false);
  const [passphrase, setPassphrase] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [done, setDone] = useState(false);
  const { pending, error, setError, run } = useRequest();

  const pick = async (next) => {
    setFile(null);
    setEncrypted(false);
    setError("");
    if (!next) return;
    if (next.size > maxUploadBytes) {
      setError(`This file is larger than the ${formatBytes(maxUploadBytes)} upload limit.`);
      return;
    }
    const head = await next.slice(0, ENCRYPTED_MAGIC.length).text();
    setEncrypted(head === ENCRYPTED_MAGIC);
    setFile(next);
  };

  const restore = async () => {
    const body = new FormData();
    body.append("passphrase", encrypted ? passphrase : "");
    body.append("backup", file);
    const result = await run(action, body);
    if (!result) return;
    setDone(true);
    setConfirming(false);
    // Full page load: every cached prop belongs to the replaced state.
    window.location.assign(result.redirect || "/");
  };

  return (
    <Section title={title} description={description} className={className}>
      <form
        className="grid gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (confirm) {
            setError("");
            setConfirming(true);
          } else {
            restore();
          }
        }}
      >
        <Field
          label="Backup file"
          htmlFor="restore-file"
          hint={`.verto.tar.gz or .verto.tar.gz.enc, up to ${formatBytes(maxUploadBytes)}`}
        >
          <Input
            id="restore-file"
            type="file"
            accept=".gz,.enc"
            disabled={pending}
            onChange={(e) => pick(e.target.files?.[0])}
          />
        </Field>
        {encrypted ? (
          <Field
            label="Passphrase"
            htmlFor="restore-passphrase"
            hint={
              confirm
                ? "This backup is encrypted. Leave empty to use the passphrase saved in this instance."
                : "This backup is encrypted."
            }
          >
            <Input
              id="restore-passphrase"
              type="password"
              autoComplete="off"
              required={!confirm}
              value={passphrase}
              onChange={(e) => setPassphrase(e.target.value)}
            />
          </Field>
        ) : null}
        {error && !confirming ? <ErrBanner>{error}</ErrBanner> : null}
        {done ? <OkBanner>Backup restored. Reloading…</OkBanner> : null}
        <div>
          <Button type="submit" variant="outline" disabled={!file || pending || done}>
            {pending ? <LoaderCircle className="animate-spin" /> : <Upload />}
            {pending ? "Restoring…" : "Upload & restore"}
          </Button>
        </div>
      </form>
      <ConfirmRestoreDialog
        open={confirming}
        onOpenChange={setConfirming}
        source={file?.name}
        pending={pending}
        error={error}
        onConfirm={restore}
      />
    </Section>
  );
}

function SettingsForm({ config, providers }) {
  const [target, setTarget] = useState(config.provider_id || CUSTOM_TARGET);
  const [enabled, setEnabled] = useState(config.enabled);
  const [encrypt, setEncrypt] = useState(config.encryption_enabled);
  const { pending, error, run } = useRequest();

  const interval = String(config.interval_hours);
  const intervalOptions = intervals.some((i) => i.value === interval)
    ? intervals
    : [...intervals, { value: interval, label: `Every ${interval} hours` }];

  const save = async (e) => {
    e.preventDefault();
    const body = new URLSearchParams(new FormData(e.currentTarget));
    body.set("provider_id", target === CUSTOM_TARGET ? "" : target);
    if (await run("/settings/backups", body)) {
      window.location.assign("/settings/backups?saved=1");
    }
  };

  return (
    <Section
      title="Target and schedule"
      description="Works with any S3-compatible storage: AWS S3, Cloudflare R2, Garage, MinIO."
    >
      <form className="grid gap-5" onSubmit={save}>
        <div className="grid items-start gap-4 sm:grid-cols-2">
          <Field label="S3 target" htmlFor="backup-target" className="sm:col-span-2">
            <SelectBox
              id="backup-target"
              value={target}
              onValueChange={setTarget}
              options={[
                { value: CUSTOM_TARGET, label: "Custom S3 settings" },
                ...providers.map((p) => ({
                  value: p.id,
                  label: p.usable ? p.name : `${p.name} (no S3 access key)`,
                  disabled: !p.usable,
                })),
              ]}
            />
          </Field>
          {target === CUSTOM_TARGET ? (
            <>
              <Field label="Endpoint" htmlFor="backup-endpoint">
                <Input
                  id="backup-endpoint"
                  name="endpoint"
                  type="url"
                  defaultValue={config.endpoint}
                  placeholder="https://backups.acme.example.com"
                />
              </Field>
              <Field label="Region" htmlFor="backup-region" hint="Empty uses us-east-1.">
                <Input
                  id="backup-region"
                  name="region"
                  defaultValue={config.region}
                  placeholder="us-east-1"
                />
              </Field>
              <Field label="Access key id" htmlFor="backup-access-key">
                <Input
                  id="backup-access-key"
                  name="access_key"
                  autoComplete="off"
                  placeholder={config.has_access_key ? "saved, leave empty to keep" : ""}
                />
              </Field>
              <Field label="Secret access key" htmlFor="backup-secret-key">
                <Input
                  id="backup-secret-key"
                  name="secret_key"
                  type="password"
                  autoComplete="new-password"
                  placeholder={config.has_secret_key ? "saved, leave empty to keep" : ""}
                />
              </Field>
            </>
          ) : null}
          <Field label="Bucket" htmlFor="backup-bucket">
            <Input
              id="backup-bucket"
              name="bucket"
              defaultValue={config.bucket}
              placeholder="verto-backups"
            />
          </Field>
          <Field label="Prefix (optional)" htmlFor="backup-prefix">
            <Input
              id="backup-prefix"
              name="prefix"
              defaultValue={config.prefix}
              placeholder="central"
            />
          </Field>
        </div>

        <div className="grid items-start gap-4 border-t border-border/70 pt-5 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <CheckField name="enabled" checked={enabled} onChange={setEnabled}>
              Run backups on a schedule
            </CheckField>
          </div>
          <Field label="Interval" htmlFor="backup-interval">
            <SelectBox
              id="backup-interval"
              name="interval_hours"
              defaultValue={interval}
              options={intervalOptions}
            />
          </Field>
          <Field
            label="Backups to keep"
            htmlFor="backup-retention"
            hint="Older backups are deleted from S3. Scheduled runs without changes upload nothing and do not count."
          >
            <Input
              id="backup-retention"
              name="retention_count"
              type="number"
              min="1"
              max="1000"
              required
              defaultValue={config.retention_count}
            />
          </Field>
        </div>

        <div className="grid gap-4 border-t border-border/70 pt-5">
          <CheckField name="encryption_enabled" checked={encrypt} onChange={setEncrypt}>
            Encrypt backups with a passphrase
          </CheckField>
          {encrypt ? (
            <Field
              label="Passphrase"
              htmlFor="backup-passphrase"
              hint="At least 12 characters. Keep a copy elsewhere: without it, encrypted backups cannot be restored on a new instance."
            >
              <Input
                id="backup-passphrase"
                name="passphrase"
                type="password"
                autoComplete="new-password"
                minLength={12}
                required={!config.has_passphrase}
                placeholder={config.has_passphrase ? "saved, leave empty to keep" : ""}
              />
            </Field>
          ) : (
            <WarnBanner>
              Backups contain every credential stored in Verto. Without encryption, anyone who can
              read the bucket can read them.
            </WarnBanner>
          )}
        </div>

        {error ? <ErrBanner>{error}</ErrBanner> : null}
        <div>
          <Button type="submit" disabled={pending}>
            {pending ? "Saving…" : "Save settings"}
          </Button>
        </div>
      </form>
    </Section>
  );
}

function RunStatus({ run }) {
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-1.5">
        <Badge tone={statusTone[run.status]}>{run.status}</Badge>
        {run.encrypted ? (
          <Lock className="size-3.5 text-muted-foreground" aria-label="encrypted" />
        ) : null}
      </div>
      {run.status === "skipped" ? (
        <p className="mt-1 text-xs text-muted-foreground">
          No changes, nothing uploaded
          {run.duplicate_of ? `. Same as the backup from ${run.duplicate_of}` : ""}
        </p>
      ) : null}
      {run.error ? (
        <p className="mt-1 max-w-sm text-xs break-words whitespace-normal text-destructive">
          {run.error}
        </p>
      ) : null}
    </div>
  );
}

function Checksum({ value }) {
  return (
    <span title={`SHA-256 ${value}`}>
      <Code>{value.slice(0, 12)}</Code>
    </span>
  );
}

function RunActions({ run, onRestore, size = "xs", className }) {
  if (run.available) {
    return (
      <div className={cn("flex gap-1.5", className)}>
        <Button asChild variant="outline" size={size}>
          <a href={`/settings/backups/runs/${run.id}/download`}>
            <Download />
            Download
          </a>
        </Button>
        <Button type="button" variant="outline" size={size} onClick={() => onRestore(run)}>
          <RotateCcw />
          Restore from S3
        </Button>
      </div>
    );
  }
  if (run.status !== "succeeded") return null;
  return (
    <span className="text-xs text-muted-foreground">
      {run.pruned ? "removed by retention" : "stored in another target"}
    </span>
  );
}

function History({ runs }) {
  const [selected, setSelected] = useState(null);
  const [passphrase, setPassphrase] = useState("");
  const { pending, error, setError, run } = useRequest();

  const restore = async () => {
    const result = await run(
      `/settings/backups/runs/${selected.id}/restore`,
      new URLSearchParams({ passphrase }),
    );
    if (result) window.location.assign(result.redirect || "/");
  };

  const select = (r) => {
    setPassphrase("");
    setError("");
    setSelected(r);
  };

  if (runs.length === 0) {
    return <Empty icon={DatabaseBackup}>No backups yet.</Empty>;
  }
  return (
    <>
      {/* Six columns do not fit on a phone: one block per backup instead. */}
      <ul className="divide-y divide-border/70 md:hidden">
        {runs.map((r) => (
          <li key={r.id} className="grid gap-2 py-3 first:pt-0 last:pb-0">
            <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-sm">
              <span className="font-medium" title={r.started_at}>
                {r.started}
              </span>
              <span className="text-xs text-muted-foreground">
                {r.trigger}
                {r.status === "succeeded" ? ` · ${formatBytes(r.size_bytes)}` : ""}
              </span>
            </div>
            <div className="flex flex-wrap items-start justify-between gap-2">
              <RunStatus run={r} />
              {r.sha256 ? <Checksum value={r.sha256} /> : null}
            </div>
            <RunActions run={r} onRestore={select} size="sm" className="*:flex-1" />
          </li>
        ))}
      </ul>
      <div className="hidden md:block">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>started</TableHead>
              <TableHead>status</TableHead>
              <TableHead>trigger</TableHead>
              <TableHead>size</TableHead>
              <TableHead>sha-256</TableHead>
              <TableHead />
            </TableRow>
          </TableHeader>
          <TableBody>
            {runs.map((r) => (
              <TableRow key={r.id}>
                <TableCell title={r.started_at}>{r.started}</TableCell>
                <TableCell>
                  <RunStatus run={r} />
                </TableCell>
                <TableCell className="text-muted-foreground">{r.trigger}</TableCell>
                <TableCell className="whitespace-nowrap">{r.status === "succeeded" ? formatBytes(r.size_bytes) : "—"}</TableCell>
                <TableCell>{r.sha256 ? <Checksum value={r.sha256} /> : "—"}</TableCell>
                <TableCell className="text-right">
                  <RunActions run={r} onRestore={select} className="justify-end" />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <ConfirmRestoreDialog
        open={Boolean(selected)}
        onOpenChange={(open) => !open && setSelected(null)}
        source={selected?.key}
        pending={pending}
        error={error}
        onConfirm={restore}
      >
        {selected?.encrypted ? (
          <Field
            label="Passphrase"
            htmlFor="run-passphrase"
            hint="Leave empty to use the saved passphrase."
          >
            <Input
              id="run-passphrase"
              type="password"
              autoComplete="off"
              value={passphrase}
              onChange={(e) => setPassphrase(e.target.value)}
            />
          </Field>
        ) : null}
      </ConfirmRestoreDialog>
    </>
  );
}

// Without sign-in everyone who reaches Verto is an administrator.
function SignInRequired({ canSetUp }) {
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="Backups" />
      <Empty icon={Lock} className="py-16">
        <p className="mb-1 text-base font-semibold text-foreground">Set up sign-in to use backups</p>
        <p className="mx-auto max-w-md">
          This instance has no sign-in, so anyone who can reach it could download every stored
          credential or replace everything.{" "}
          {canSetUp ? (
            "Connect GitHub sign-in and create the first administrator to unlock backups."
          ) : (
            <>
              Remove <Code>VERTO_AUTH_MODE=open</Code>, restart Verto and sign in to unlock backups.
            </>
          )}
        </p>
        {canSetUp ? (
          <ButtonLink href="/onboarding" size="sm" className="mt-4">
            Set up sign-in
          </ButtonLink>
        ) : null}
      </Empty>
    </Layout>
  );
}

export function BackupsPage({ signInRequired = false, canSetUpSignIn = false, ...props }) {
  return signInRequired ? <SignInRequired canSetUp={canSetUpSignIn} /> : <Backups {...props} />;
}

function Backups({ config, providers = [], runs = [], maxUploadBytes }) {
  const { pending, error, run } = useRequest();
  const running = runs.some((r) => r.status === "running");
  const configured = Boolean(config.bucket) && Boolean(config.provider_id || config.has_secret_key);
  const saved = new URLSearchParams(window.location.search).get("saved") === "1";

  const backupNow = async () => {
    if (await run("/settings/backups/run", new URLSearchParams())) {
      window.location.assign("/settings/backups");
    }
  };

  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="Backups" />
      <div className="space-y-4">
        {saved ? <OkBanner>Backup settings saved.</OkBanner> : null}
        <Section
          title="Backup history"
          headerClassName="max-sm:flex max-sm:flex-col max-sm:items-start"
          description="Each backup is one file with workspaces, apps, environments, users and settings. Data inside your apps' own databases is not included."
          action={
            <Button type="button" onClick={backupNow} disabled={pending || running || !configured}>
              {pending || running ? <LoaderCircle className="animate-spin" /> : <DatabaseBackup />}
              {running ? "Backing up…" : "Backup now"}
            </Button>
          }
        >
          {error ? <ErrBanner className="mb-4">{error}</ErrBanner> : null}
          <History runs={runs} />
        </Section>
        <SettingsForm config={config} providers={providers} />
        <RestoreBackupCard maxUploadBytes={maxUploadBytes} />
      </div>
    </Layout>
  );
}
