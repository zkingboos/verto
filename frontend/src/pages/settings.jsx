import { Globe, Trash2 } from "lucide-react";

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
  Actions,
  Badge,
  Code,
  Empty,
  Field,
  Layout,
  PageBreadcrumb,
  Section,
  SelectBox,
  Sub,
} from "../components";

export function DomainsPage({ domains = [] }) {
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="Domains" />

      <div className="space-y-4">
        <Section
          title="Registered base domains"
          description={
            <>
              Wildcard (or bare) hosts pointed at a cluster&apos;s ingress — new workspaces can only
              use these. The same domain can serve any cluster (automatic hostnames include the
              cluster).
            </>
          }
        >
          {domains.length === 0 ? (
            <Empty icon={Globe}>No domains registered yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>host</TableHead>
                  <TableHead>dns</TableHead>
                  <TableHead>added</TableHead>
                  <TableHead className="w-24" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {domains.map((d) => (
                  <TableRow key={d.ID}>
                    <TableCell>
                      <Code>{d.Host}</Code>
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {d.Provider}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{d.Added}</TableCell>
                    <TableCell className="text-right">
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
                        <Button
                          type="submit"
                          variant="ghost"
                          size="xs"
                          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        >
                          <Trash2 />
                          Remove
                        </Button>
                      </form>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </Section>

        <Section
          title="Register a domain"
          description={
            <>
              Create the DNS record first (e.g. a wildcard <Code>*.a.example.com</Code> A/CNAME
              pointing at the ingress), then register it here.
            </>
          }
        >
          <form method="post" action="/settings/domains" className="flex flex-col gap-3 sm:flex-row sm:items-end">
            <Field label="Host" htmlFor="host" className="min-w-60 flex-1">
              <Input
                id="host"
                name="host"
                required
                placeholder="*.a.example.com"
                autoComplete="off"
              />
            </Field>
            <Field label="DNS provider" htmlFor="provider" className="sm:w-44">
              <SelectBox
                id="provider"
                name="provider"
                defaultValue="manual"
                options={[
                  { value: "manual", label: "manual record" },
                  { value: "cloudflare", label: "cloudflare" },
                ]}
              />
            </Field>
            <Button type="submit">Register domain</Button>
          </form>
        </Section>
      </div>
    </Layout>
  );
}

export function IntegrationsPage({ settings = [] }) {
  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="Integrations" />

      <Section
        title="Integration settings"
        description="Saved values take effect immediately (no restart) and take precedence over the bootstrap environment variables. Secrets are write-only: leave a field empty to keep the current value."
      >
        <form method="post" action="/settings/integrations">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>setting</TableHead>
                <TableHead>value</TableHead>
                <TableHead className="w-28">status</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {settings.map((s) => (
                <TableRow key={s.Key}>
                  <TableCell>
                    <div className="grid gap-1">
                      <Code>{s.Key}</Code>
                      <span className="text-xs text-muted-foreground">{s.Label}</span>
                    </div>
                  </TableCell>
                  <TableCell className="min-w-64">
                    {s.Secret ? (
                      <Input
                        type="password"
                        name={s.Key}
                        autoComplete="new-password"
                        placeholder={s.Set ? "(keep current)" : "not set"}
                      />
                    ) : (
                      <Input
                        type="text"
                        name={s.Key}
                        defaultValue={s.Value}
                        autoComplete="off"
                        placeholder="not set"
                      />
                    )}
                  </TableCell>
                  <TableCell>
                    {s.Set ? <Badge tone="ok">configured</Badge> : <Badge>not set</Badge>}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <Actions className="mt-4">
            <Button type="submit">Save settings</Button>
          </Actions>
        </form>
      </Section>

      <div className="mt-4">
        <Sub>
          Cloudflare Access uses these on every environment&apos;s Access card; GlitchTip projects
          are provisioned per environment with the DSN injected as <Code>SENTRY_DSN</Code>; the
          metrics panel queries VictoriaMetrics.
        </Sub>
      </div>
    </Layout>
  );
}
