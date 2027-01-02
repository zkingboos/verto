import { Link } from "@inertiajs/react";
import {
  Actions,
  Badge,
  Card,
  Code,
  Crumb,
  Empty,
  Layout,
  Sub,
  TD,
  TH,
  TRow,
  Table,
  inputClass,
} from "../components";

export function DomainsPage({ domains = [] }) {
  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <b>Domains</b>
      </Crumb>
      <Card className="mb-4">
        <h3 className="mb-1 text-[15px] font-semibold">Registered base domains</h3>
        <div className="mb-2.5 text-xs text-dim">
          Wildcard (or bare) hosts pointed at a cluster&apos;s ingress — new workspaces can only use
          these. The same domain can serve any cluster (automatic hostnames include the cluster).
        </div>
        {domains.length === 0 ? (
          <Empty>No domains registered yet.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <TH>host</TH>
                <TH>dns</TH>
                <TH>added</TH>
                <TH></TH>
              </tr>
            </thead>
            <tbody>
              {domains.map((d) => (
                <TRow key={d.ID}>
                  <TD>
                    <Code>{d.Host}</Code>
                  </TD>
                  <TD>{d.Provider}</TD>
                  <TD>{d.Added}</TD>
                  <TD>
                    <form
                      method="post"
                      action="/settings/domains/delete"
                      className="inline"
                      onSubmit={(e) => {
                        if (
                          !window.confirm(
                            "Remove this domain from the registry? Existing workspaces keep working, but no new workspace can use it.",
                          )
                        ) {
                          e.preventDefault();
                        }
                      }}
                    >
                      <input type="hidden" name="id" value={d.ID} />
                      <button
                        type="submit"
                        className="inline-flex items-center justify-center rounded-md border border-line bg-white px-2.5 py-1.5 text-xs font-medium text-ink transition hover:bg-canvas"
                      >
                        Remove
                      </button>
                    </form>
                  </TD>
                </TRow>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      <Card>
        <h3 className="mb-1 text-[15px] font-semibold">Register a domain</h3>
        <div className="mb-2.5 text-xs text-dim">
          Create the DNS record first (e.g. a wildcard <Code>*.a.example.com</Code> A/CNAME pointing
          at the ingress), then register it here.
        </div>
        <form
          method="post"
          action="/settings/domains"
          className="flex flex-wrap items-end gap-2.5"
        >
          <div className="mb-0 min-w-60 flex-1">
            <label htmlFor="host" className="mb-1.5 block text-sm font-medium text-ink">
              Host
            </label>
            <input
              id="host"
              name="host"
              required
              placeholder="*.a.example.com"
              autoComplete="off"
              className={inputClass}
            />
          </div>
          <div className="mb-0 min-w-36">
            <label htmlFor="provider" className="mb-1.5 block text-sm font-medium text-ink">
              DNS provider
            </label>
            <select
              id="provider"
              name="provider"
              autoComplete="off"
              defaultValue="manual"
              className={inputClass}
            >
              <option value="manual">manual record</option>
              <option value="cloudflare">cloudflare</option>
            </select>
          </div>
          <button
            type="submit"
            className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
          >
            Register domain
          </button>
        </form>
      </Card>
    </Layout>
  );
}

export function IntegrationsPage({ settings = [] }) {
  return (
    <Layout>
      <Crumb>
        <Link href="/">‹ Workspaces</Link> / <b>Integrations</b>
      </Crumb>
      <Card className="mb-4">
        <h3 className="mb-1 text-[15px] font-semibold">Integration settings</h3>
        <div className="mb-2.5 text-xs text-dim">
          Saved values take effect immediately (no restart) and take precedence over the bootstrap
          environment variables. Secrets are write-only: leave a field empty to keep the current
          value.
        </div>
        <form method="post" action="/settings/integrations">
          <Table>
            <thead>
              <tr>
                <TH>setting</TH>
                <TH>value</TH>
                <TH>status</TH>
              </tr>
            </thead>
            <tbody>
              {settings.map((s) => (
                <TRow key={s.Key}>
                  <TD>
                    <Code>{s.Key}</Code>
                    <Sub>{s.Label}</Sub>
                  </TD>
                  <TD>
                    {s.Secret ? (
                      <input
                        type="password"
                        name={s.Key}
                        autoComplete="new-password"
                        placeholder={s.Set ? "(keep current)" : "not set"}
                        className={inputClass + " min-w-64"}
                      />
                    ) : (
                      <input
                        type="text"
                        name={s.Key}
                        defaultValue={s.Value}
                        autoComplete="off"
                        placeholder="not set"
                        className={inputClass + " min-w-64"}
                      />
                    )}
                  </TD>
                  <TD>{s.Set ? <Badge>configured</Badge> : <Badge>not set</Badge>}</TD>
                </TRow>
              ))}
            </tbody>
          </Table>
          <Actions className="mt-2.5">
            <button
              type="submit"
              className="inline-flex items-center justify-center rounded-md border border-brand bg-brand px-3.5 py-2 text-sm font-medium text-white transition hover:border-brand-dark hover:bg-brand-dark"
            >
              Save settings
            </button>
          </Actions>
        </form>
      </Card>
      <Sub>
        Cloudflare Access uses these on every environment&apos;s Access card; GlitchTip projects are
        provisioned per environment with the DSN injected as <Code>SENTRY_DSN</Code>; the metrics
        panel queries VictoriaMetrics.
      </Sub>
    </Layout>
  );
}
