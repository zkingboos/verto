import { useEffect, useState } from "react";
import { DatabaseBackup } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Field } from "../components";

// RestorePanel is the slot for "Restore from backup" in onboarding Step 1. The
// backup engine plugs in on the server (api.Server.OnboardingRestore) and
// receives this form as multipart: `backup` (file) and `passphrase`.
export function RestorePanel({ action }) {
  const [busy, setBusy] = useState(false);
  // Forms submit through Inertia, so a failed restore leaves this page mounted:
  // re-enable the button once the request ends.
  useEffect(() => {
    const done = () => setBusy(false);
    document.addEventListener("inertia:finish", done);
    return () => document.removeEventListener("inertia:finish", done);
  }, []);
  return (
    <form
      method="post"
      action={action}
      encType="multipart/form-data"
      onSubmit={() => setBusy(true)}
      className="grid gap-4 rounded-xl border border-border bg-muted/20 p-4"
    >
      <Field label="Backup file" htmlFor="backup" hint="A backup downloaded from another Verto instance or from S3.">
        <Input id="backup" name="backup" type="file" required />
      </Field>
      <Field label="Passphrase" htmlFor="passphrase" hint="Only needed for encrypted backups.">
        <Input id="passphrase" name="passphrase" type="password" autoComplete="off" />
      </Field>
      <div>
        <Button type="submit" disabled={busy}>
          <DatabaseBackup />
          {busy ? "Restoring…" : "Restore this backup"}
        </Button>
      </div>
    </form>
  );
}
