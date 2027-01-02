import { Link } from "@inertiajs/react";
import {
  Actions,
  Badge,
  Btn,
  Card,
  Code,
  Crumb,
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

export function NewTokenForm({ wsName, appName, envs = [] }) {
  return (
    <Layout>
      <Crumb>
        <Link href={"/workspaces/" + wsName + "/apps/" + appName}>‹ {appName}</Link> /{" "}
        <b>New deploy token</b>
      </Crumb>
      <form
        method="post"
        action={"/workspaces/" + wsName + "/apps/" + appName + "/tokens"}
        className="max-w-lg rounded-xl border border-line bg-white p-5 shadow-sm"
      >
        <h3 className="mb-2.5 text-[15px] font-semibold">Create deploy token</h3>
        <Field label="Scope" htmlFor="environment_id">
          <select id="environment_id" name="environment_id" className={inputClass} defaultValue="">
            <option value="">all environments of this app</option>
            {envs.map((env) => (
              <option key={env.ID} value={env.ID}>
                {env.Name}
              </option>
            ))}
          </select>
        </Field>
        <Actions>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
          >
            Generate token
          </button>
        </Actions>
      </form>
    </Layout>
  );
}

export function TokensPage({ wsName, appName, tokens = [] }) {
  const base = "/workspaces/" + wsName + "/apps/" + appName;
  return (
    <Layout>
      <Crumb>
        <Link href={base}>‹ {appName}</Link> / <b>Deploy tokens</b>
      </Crumb>
      <Card>
        <h3 className="mb-2.5 text-[15px] font-semibold">Deploy tokens</h3>
        {tokens.length === 0 ? <Empty>No tokens yet.</Empty> : null}
        <Table>
          <thead>
            <tr>
              <TH>hash (first 12)</TH>
              <TH>scope</TH>
              <TH>created</TH>
              <TH>status</TH>
              <TH></TH>
            </tr>
          </thead>
          <tbody>
            {tokens.map((t) => (
              <TRow key={t.ID}>
                <TD>
                  <Code>{t.HashPrefix}…</Code>
                </TD>
                <TD>{t.Scope}</TD>
                <TD>{t.Created}</TD>
                <TD>
                  {t.Revoked ? <Badge>revoked</Badge> : <Badge tone="auto">active</Badge>}
                </TD>
                <TD>
                  {!t.Revoked ? (
                    <form method="post" action={base + "/tokens/" + t.ID + "/revoke"}>
                      <button
                        type="submit"
                        className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                      >
                        Revoke
                      </button>
                    </form>
                  ) : null}
                </TD>
              </TRow>
            ))}
          </tbody>
        </Table>
        <Actions>
          <Btn primary small href={base + "/tokens/new"}>
            ＋ New token
          </Btn>
        </Actions>
      </Card>
    </Layout>
  );
}

export function SecretPage({ title, secret, backURL, backLabel }) {
  return (
    <Layout>
      <Card className="max-w-xl">
        <h3 className="mb-1.5 text-[15px] font-semibold">
          ⚠ Copy this now — it will not be shown again
        </h3>
        <div className="mb-3 text-xs text-dim">
          Only the hash is stored. If you lose it, revoke and generate a new one.
        </div>
        <pre className="overflow-x-auto rounded-lg bg-[#16181d] px-3.5 py-3 font-mono text-[13px] break-all text-[#d7dce3]">
          <code>{secret}</code>
        </pre>
        <Actions>
          <Btn primary href={backURL}>
            {backLabel}
          </Btn>
        </Actions>
      </Card>
    </Layout>
  );
}
