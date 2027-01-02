import { useMemo, useState } from "react";
import {
  ArrowRight,
  CheckCircle2,
  Globe,
  Power,
  Settings2,
  Trash2,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";
import {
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
import {
  IntegrationWizardSheet,
  buildIntegrationCatalog,
} from "./integrations-wizard";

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
          <div className="mb-4 rounded-lg border border-border/80 bg-muted/35 px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
            <strong className="font-medium text-foreground">About Cloudflare here:</strong> the DNS
            label below is metadata only — Verto does{" "}
            <strong className="font-medium text-foreground">not</strong> manage Cloudflare Tunnels
            or create DNS records. To protect environment URLs with SSO or Email OTP, configure{" "}
            <strong className="font-medium text-foreground">Cloudflare Access (Zero Trust)</strong>{" "}
            in{" "}
            <a href="/settings/integrations" className="font-medium text-primary underline underline-offset-2">
              Integrations
            </a>
            .
          </div>
          {domains.length === 0 ? (
            <Empty icon={Globe}>No domains registered yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>host</TableHead>
                  <TableHead>dns record label</TableHead>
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
                      <Badge
                        variant="outline"
                        className="font-mono text-[11px]"
                        title={
                          d.Provider === "cloudflare"
                            ? "Label only — Verto does not manage Cloudflare Tunnels or DNS records automatically."
                            : "Manually managed DNS record."
                        }
                      >
                        {d.Provider === "cloudflare"
                          ? "Cloudflare DNS (label only)"
                          : "manual DNS record"}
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
            <Field label="DNS record label" htmlFor="provider" className="sm:w-56">
              <SelectBox
                id="provider"
                name="provider"
                defaultValue="manual"
                options={[
                  { value: "manual", label: "manual DNS record" },
                  { value: "cloudflare", label: "Cloudflare DNS (label only)" },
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

export function IntegrationsPage({ settings = [], origin = "", integrationMeta = [] }) {
  const [activeId, setActiveId] = useState(null);
  const [confirmDisableId, setConfirmDisableId] = useState(null);

  const catalog = useMemo(() => buildIntegrationCatalog(origin), [origin]);

  const settingsByKey = useMemo(() => {
    const map = {};
    for (const s of settings) {
      map[s.Key] = s;
    }
    return map;
  }, [settings]);

  const metaById = useMemo(() => {
    const map = {};
    for (const m of integrationMeta) {
      map[m.id] = m;
    }
    return map;
  }, [integrationMeta]);

  const cards = useMemo(() => {
    return catalog.map((item) => {
      const advancedSteps = item.steps.flatMap((s) => s.advancedFields || []);
      const fieldSteps = [
        ...item.steps.filter((s) => Boolean(s.key)),
        ...advancedSteps,
      ];
      const requiredSteps = fieldSteps.filter((s) => s.required);
      const setCount = fieldSteps.filter((s) => Boolean(settingsByKey[s.key]?.Set)).length;
      const requiredSet = requiredSteps.filter((s) => Boolean(settingsByKey[s.key]?.Set)).length;
      const meta = metaById[item.id];
      const active = meta ? Boolean(meta.active) : requiredSet === requiredSteps.length;
      const dbConfigured = meta ? Boolean(meta.dbConfigured) : setCount > 0;
      const partial = !active && setCount > 0;
      const envFallback = active && !dbConfigured;
      return {
        ...item,
        fieldSteps,
        requiredSteps,
        setCount,
        requiredSet,
        active,
        partial,
        dbConfigured,
        envFallback,
      };
    });
  }, [catalog, settingsByKey, metaById]);

  const activeCount = cards.filter((c) => c.active).length;
  const selectedIntegration = cards.find((c) => c.id === activeId) || null;

  return (
    <Layout>
      <PageBreadcrumb items={[{ label: "Workspaces", href: "/" }]} current="Integrations" />

      <div className="space-y-6">
        {/* Header & live summary */}
        <div className="flex flex-col gap-3 rounded-xl border border-border bg-card p-5 shadow-xs sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-lg font-semibold tracking-tight text-foreground">
                Integrations
              </h2>
              <Badge tone={activeCount > 0 ? "ok" : ""}>
                {activeCount} of {cards.length} active
              </Badge>
            </div>
            <p className="mt-1 max-w-2xl text-[13px] leading-relaxed text-muted-foreground">
              Connect external services with a guided step-by-step setup. Changes take effect
              immediately with no restart and override bootstrap environment variables.
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
            <CheckCircle2 className="size-4 text-emerald-600" />
            <span>Secrets are write-only</span>
          </div>
        </div>

        {/* Integration card catalog */}
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {cards.map((card) => {
            const Icon = card.icon;
            const confirmingDisable = confirmDisableId === card.id;

            return (
              <Card
                key={card.id}
                className={cn(
                  "flex h-full flex-col transition-shadow hover:shadow-sm",
                  card.active ? "ring-emerald-200/80" : "",
                )}
              >
                <CardHeader className="pb-3">
                  <div className="flex items-start justify-between gap-3">
                    <div className="flex min-w-0 items-center gap-3">
                      <span
                        className={cn(
                          "flex size-10 shrink-0 items-center justify-center rounded-xl ring-1",
                          card.iconWrap,
                        )}
                      >
                        <Icon className="size-5" />
                      </span>
                      <div className="min-w-0">
                        <CardTitle className="truncate text-[15px]">{card.name}</CardTitle>
                        <span className="text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
                          {card.category}
                        </span>
                      </div>
                    </div>

                    <div className="flex shrink-0 flex-col items-end gap-1">
                      {card.active ? (
                        <Badge tone="ok" className="gap-1">
                          <span className="size-1.5 rounded-full bg-emerald-500" />
                          Active
                        </Badge>
                      ) : card.partial ? (
                        <Badge tone="warn" className="gap-1">
                          <span className="size-1.5 rounded-full bg-amber-500" />
                          Partial
                        </Badge>
                      ) : (
                        <Badge variant="secondary">Not configured</Badge>
                      )}
                      {card.envFallback ? (
                        <span className="font-mono text-[10px] text-muted-foreground">
                          via env
                        </span>
                      ) : null}
                    </div>
                  </div>
                </CardHeader>

                <CardContent className="flex flex-1 flex-col gap-4">
                  <CardDescription className="text-[13px] leading-relaxed">
                    {card.description}
                  </CardDescription>

                  {/* Compact field readiness checklist (values/secrets never leaked) */}
                  <div className="mt-auto space-y-2 rounded-lg border border-border/70 bg-muted/35 p-3">
                    <div className="flex items-center justify-between text-[11px] font-medium text-muted-foreground">
                      <span>Configuration</span>
                      <span className="font-mono">
                        {card.requiredSet}/{card.requiredSteps.length} required
                      </span>
                    </div>
                    <div className="space-y-1.5">
                      {card.fieldSteps.map((s) => {
                        const isSet = Boolean(settingsByKey[s.key]?.Set);
                        return (
                          <div
                            key={s.key}
                            className="flex items-center justify-between gap-2 text-xs"
                          >
                            <span className="flex min-w-0 items-center gap-2 truncate text-foreground/85">
                              <span
                                className={cn(
                                  "size-1.5 shrink-0 rounded-full",
                                  isSet ? "bg-emerald-500" : "bg-muted-foreground/35",
                                )}
                              />
                              <span className="truncate">{s.shortLabel}</span>
                              {!s.required ? (
                                <span className="text-[10px] text-muted-foreground">opt</span>
                              ) : null}
                            </span>
                            <span
                              className={cn(
                                "shrink-0 font-mono text-[10.5px]",
                                isSet ? "text-emerald-700" : "text-muted-foreground",
                              )}
                            >
                              {isSet ? "set" : "unset"}
                            </span>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                </CardContent>

                <CardFooter className="flex-wrap items-center justify-between gap-2 bg-muted/25 py-3.5">
                  {confirmingDisable ? (
                    <div className="flex w-full items-center justify-between gap-2">
                      <span className="text-xs font-medium text-destructive">
                        Remove saved settings?
                      </span>
                      <div className="flex items-center gap-1.5">
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          onClick={() => setConfirmDisableId(null)}
                        >
                          Cancel
                        </Button>
                        <form method="post" action="/settings/integrations/disable">
                          <input type="hidden" name="integration" value={card.id} />
                          <Button type="submit" variant="destructive" size="xs">
                            Disable
                          </Button>
                        </form>
                      </div>
                    </div>
                  ) : (
                    <>
                      <Button
                        type="button"
                        variant={card.active ? "outline" : "default"}
                        size="sm"
                        onClick={() => {
                          setConfirmDisableId(null);
                          setActiveId(card.id);
                        }}
                        className="gap-1.5"
                      >
                        {card.active ? (
                          <>
                            <Settings2 className="size-3.5" />
                            Manage
                          </>
                        ) : card.partial ? (
                          <>
                            Continue setup
                            <ArrowRight className="size-3.5" />
                          </>
                        ) : (
                          <>
                            Activate
                            <ArrowRight className="size-3.5" />
                          </>
                        )}
                      </Button>

                      {card.dbConfigured ? (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => setConfirmDisableId(card.id)}
                          className="gap-1 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                        >
                          <Power className="size-3.5" />
                          Disable
                        </Button>
                      ) : (
                        <span className="text-[11px] text-muted-foreground">
                          {card.steps.length} guided {card.steps.length === 1 ? "step" : "steps"}
                        </span>
                      )}
                    </>
                  )}
                </CardFooter>
              </Card>
            );
          })}
        </div>

        <Sub>
          Cloudflare Access (Zero Trust) powers every environment&apos;s Access card (not
          Cloudflare Tunnels or DNS); Sentry (GlitchTip compatible) provisions a project per
          environment and injects its DSN as <Code>SENTRY_DSN</Code>; VictoriaMetrics powers the
          environment metrics panel.
        </Sub>
      </div>

      <IntegrationWizardSheet
        integration={selectedIntegration}
        settingsByKey={settingsByKey}
        open={Boolean(selectedIntegration)}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) setActiveId(null);
        }}
        isActive={Boolean(selectedIntegration?.active)}
      />
    </Layout>
  );
}
