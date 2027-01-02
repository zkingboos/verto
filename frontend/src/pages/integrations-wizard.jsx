import { useEffect, useState } from "react";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  Bug,
  Check,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  Lock,
  ShieldCheck,
  Sparkles,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import { Badge, Code } from "../components";

function CopyBox({ label, value }) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      // Fallback for restricted/non-secure contexts (e.g. local http).
      const el = document.createElement("textarea");
      el.value = value;
      el.setAttribute("readonly", "");
      el.style.position = "fixed";
      el.style.opacity = "0";
      document.body.appendChild(el);
      el.select();
      try {
        document.execCommand("copy");
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1800);
      } finally {
        document.body.removeChild(el);
      }
    }
  };

  return (
    <div className="rounded-lg border border-border bg-muted/40 p-2.5">
      {label ? (
        <div className="mb-1.5 text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
          {label}
        </div>
      ) : null}
      <div className="flex items-center gap-2">
        <code className="min-w-0 flex-1 truncate rounded bg-background px-2 py-1.5 font-mono text-[12px] text-foreground ring-1 ring-border">
          {value}
        </code>
        <Button
          type="button"
          variant="outline"
          size="xs"
          onClick={handleCopy}
          className="shrink-0 gap-1.5"
        >
          {copied ? (
            <>
              <Check className="size-3 text-emerald-600" />
              Copied
            </>
          ) : (
            <>
              <Copy className="size-3" />
              Copy
            </>
          )}
        </Button>
      </div>
    </div>
  );
}

export function buildIntegrationCatalog(origin = "") {
  const cleanOrigin = (origin || "https://verto.acme.example.com").replace(/\/+$/, "");

  return [
    {
      id: "cloudflare",
      name: "Cloudflare Access (Zero Trust)",
      category: "Security · Zero Trust",
      icon: ShieldCheck,
      iconWrap: "bg-orange-50 text-orange-600 ring-orange-200/80",
      description:
        "Protect environment URLs with Cloudflare Access Zero Trust SSO (GitHub, Google, or email OTP). Not Cloudflare Tunnels or Cloudflare DNS.",
      effect:
        "Adds Zero Trust Access controls to every environment card and creates or updates Cloudflare Access apps automatically.",
      steps: [
        {
          key: "cf_account_id",
          title: "Cloudflare Account ID",
          shortLabel: "Account ID",
          required: true,
          secret: false,
          placeholder: "0123456789abcdef0123456789abcdef",
          what: "Identifies which Cloudflare account owns your Zero Trust Access applications and policies.",
          where: [
            "Open the Cloudflare Dashboard and sign in.",
            "Select any domain (or open Workers & Pages from the sidebar).",
            "Copy the Account ID shown in the right-hand API panel or URL path.",
          ],
          scopes: [],
          copyHint: null,
        },
        {
          key: "cf_api_token",
          title: "Cloudflare API Token",
          shortLabel: "API Token",
          required: true,
          secret: true,
          placeholder: "cf_api_token_...",
          what: "Authenticates Verto to create, update, and delete Access applications and email allow-list policies.",
          where: [
            "Go to Cloudflare Dashboard → My Profile → API Tokens.",
            "Click Create Token → Create Custom Token.",
            "Add the required permission below, scope it to your account, and copy the generated token.",
          ],
          scopes: ["Account · Access: Apps and Policies · Edit"],
          copyHint: () => ({
            label: "API Base URL used by Verto",
            value: "https://api.cloudflare.com/client/v4",
          }),
        },
        {
          key: "cf_idp_github",
          title: "GitHub Identity Provider ID",
          shortLabel: "GitHub IdP",
          required: false,
          secret: false,
          placeholder: "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
          what: "Optional UUID of your GitHub login method in Cloudflare Zero Trust. Required only if you enable GitHub SSO on environments.",
          where: [
            "Open Cloudflare Zero Trust → Settings → Authentication → Login methods.",
            "Click Add new → GitHub and create a GitHub OAuth app using the callback URL pattern below.",
            "Copy the Provider ID UUID from the saved login method (or API response).",
          ],
          scopes: ["Optional — skip for Email OTP only"],
          copyHint: () => ({
            label: "Zero Trust callback URL pattern",
            value: "https://<your-team>.cloudflareaccess.com/cdn-cgi/access/callback",
          }),
        },
        {
          key: "cf_idp_google",
          title: "Google Identity Provider ID",
          shortLabel: "Google IdP",
          required: false,
          secret: false,
          placeholder: "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
          what: "Optional UUID of your Google Workspace login method in Cloudflare Zero Trust. Required only if you enable Google SSO on environments.",
          where: [
            "Open Cloudflare Zero Trust → Settings → Authentication → Login methods.",
            "Click Add new → Google and complete the OAuth client configuration.",
            "Copy the Provider ID UUID from the saved login method.",
          ],
          scopes: ["Optional — skip if not using Google login"],
          copyHint: () => ({
            label: "Verto central origin (for reference)",
            value: cleanOrigin,
          }),
        },
      ],
    },
    {
      id: "glitchtip",
      name: "Sentry",
      category: "Error Tracking · Sentry / GlitchTip compatible",
      icon: Bug,
      iconWrap: "bg-rose-50 text-rose-600 ring-rose-200/80",
      description:
        "Sentry / GlitchTip compatible error tracking. Auto-provision one project per environment and inject its SENTRY_DSN into every deploy.",
      effect:
        "Auto-creates organization/team per workspace when left blank, creates projects via /api/0, and injects SENTRY_DSN into managed deploy secrets.",
      steps: [
        {
          key: "glitchtip_url",
          title: "Instance URL",
          shortLabel: "Instance URL",
          required: true,
          secret: false,
          placeholder: "https://sentry.acme.example.com",
          what: "The base URL of your Sentry or GlitchTip server without a trailing slash.",
          where: [
            "Copy the public or internal HTTPS URL where your Sentry / GlitchTip UI is hosted.",
            "Do not include /api/0 or a trailing slash.",
          ],
          scopes: [],
          copyHint: (draft) => ({
            label: "API endpoint Verto will call",
            value: `${(draft.glitchtip_url || "https://sentry.acme.example.com").replace(/\/+$/, "")}/api/0`,
          }),
        },
        {
          key: "glitchtip_token",
          title: "Auth Token",
          shortLabel: "Auth Token",
          required: true,
          secret: true,
          placeholder: "sntrys_...",
          what: "Master bearer token allowing Verto to auto-create organizations, teams, and projects, and fetch each project's SENTRY_DSN.",
          where: [
            "Open Sentry / GlitchTip → Settings / Profile → Auth Tokens.",
            "Create a token with org:write, team:write, and project:write scopes.",
            "Copy the token immediately; Verto stores it write-only.",
          ],
          scopes: ["org:write", "team:write", "project:write", "org:read", "team:read", "project:read"],
          copyHint: null,
          advancedFields: [
            {
              key: "glitchtip_org",
              title: "Organization Slug",
              shortLabel: "Organization",
              required: false,
              secret: false,
              placeholder: "Leave blank to auto-create per workspace",
              what: "Optional override. Leave blank to auto-create an organization using each Verto workspace slug.",
            },
            {
              key: "glitchtip_team",
              title: "Team Slug",
              shortLabel: "Team",
              required: false,
              secret: false,
              placeholder: "Leave blank to auto-create (default: verto)",
              what: "Optional override. Leave blank to auto-create the default verto team inside the organization.",
            },
          ],
        },
      ],
    },
    {
      id: "victoriametrics",
      name: "VictoriaMetrics",
      category: "Metrics",
      icon: Activity,
      iconWrap: "bg-teal-50 text-teal-700 ring-teal-200/80",
      description:
        "Query live CPU, memory, and HTTP request rate charts for every environment using PromQL.",
      effect:
        "Powers the metrics charts on every environment page via /api/v1/query_range.",
      steps: [
        {
          key: "vm_url",
          title: "VictoriaMetrics Base URL",
          shortLabel: "Endpoint URL",
          required: true,
          secret: false,
          placeholder: "https://metrics.acme.example.com",
          what: "The base HTTP URL of your VictoriaMetrics (or Prometheus-compatible) server without /api/v1.",
          where: [
            "Copy the internal cluster URL (e.g. http://victoriametrics:8428) or private HTTPS endpoint.",
            "Ensure the Verto central server can reach this endpoint directly over the network.",
          ],
          scopes: [],
          copyHint: (draft) => ({
            label: "Query endpoint Verto will call",
            value: `${(draft.vm_url || "https://metrics.acme.example.com").replace(/\/+$/, "")}/api/v1/query_range`,
          }),
        },
        {
          key: null,
          isReview: true,
          title: "Review & Activate",
          shortLabel: "Review",
          required: false,
          what: "Verify the endpoint looks right before activating live environment metrics.",
          where: [
            "CPU chart uses container_cpu_usage_seconds_total filtered by environment namespace.",
            "Memory chart uses container_memory_working_set_bytes filtered by environment namespace.",
            "HTTP chart uses http_requests_total filtered by environment namespace.",
          ],
          scopes: ["Prometheus-compatible HTTP API", "No auth token required"],
          copyHint: (draft) => ({
            label: "Active endpoint preview",
            value: `${(draft.vm_url || "https://metrics.acme.example.com").replace(/\/+$/, "")}/api/v1/query_range`,
          }),
        },
      ],
    },
  ];
}

export function IntegrationWizardSheet({
  integration,
  settingsByKey,
  open,
  onOpenChange,
  isActive,
}) {
  const [stepIndex, setStepIndex] = useState(0);
  const [draft, setDraft] = useState({});
  const [revealSecret, setRevealSecret] = useState({});
  const [stepError, setStepError] = useState("");

  useEffect(() => {
    if (!open || !integration) return;
    const initial = {};
    for (const step of integration.steps) {
      if (step.key) {
        const s = settingsByKey[step.key];
        initial[step.key] = s?.Secret ? "" : s?.Value || "";
      }
      for (const adv of step.advancedFields || []) {
        const s = settingsByKey[adv.key];
        initial[adv.key] = s?.Secret ? "" : s?.Value || "";
      }
    }
    setDraft(initial);
    setRevealSecret({});
    setStepError("");
    setStepIndex(0);
  }, [open, integration, settingsByKey]);

  if (!integration) return null;

  const Icon = integration.icon;
  const totalSteps = integration.steps.length;
  const step = integration.steps[stepIndex];
  const isFirst = stepIndex === 0;
  const isLast = stepIndex === totalSteps - 1;
  const settingMeta = step.key ? settingsByKey[step.key] : null;
  const currentVal = step.key ? draft[step.key] ?? "" : "";
  const alreadySet = Boolean(settingMeta?.Set);
  const stepHasValue = !step.key || currentVal.trim() !== "" || alreadySet;
  const copyInfo = step.copyHint ? step.copyHint(draft) : null;

  const updateValue = (key, val) => {
    setDraft((prev) => ({ ...prev, [key]: val }));
    if (stepError) setStepError("");
  };

  const handleNext = () => {
    if (step.required && !stepHasValue) {
      setStepError(`Please enter ${step.title} before continuing.`);
      return;
    }
    setStepError("");
    if (!isLast) {
      setStepIndex((i) => Math.min(i + 1, totalSteps - 1));
    }
  };

  const handleSkip = () => {
    setStepError("");
    if (!isLast) {
      setStepIndex((i) => Math.min(i + 1, totalSteps - 1));
    }
  };

  const handleBack = () => {
    setStepError("");
    setStepIndex((i) => Math.max(i - 1, 0));
  };

  const handleSubmit = (e) => {
    if (!isLast) {
      e.preventDefault();
      handleNext();
      return;
    }
    if (step.required && !stepHasValue) {
      e.preventDefault();
      setStepError(`Please enter ${step.title} before saving.`);
    }
  };

  const fieldKeys = integration.steps.flatMap((s) => [
    ...(s.key ? [s.key] : []),
    ...(s.advancedFields || []).map((a) => a.key),
  ]);
  const actionLabel = isActive ? "Save changes" : `Activate ${integration.name}`;

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="w-full gap-0 p-0 data-[side=right]:sm:max-w-lg"
      >
        <form
          method="post"
          action="/settings/integrations"
          onSubmit={handleSubmit}
          className="flex h-full flex-col"
        >
          {/* Hidden inputs preserve every step's value across the stepper for standard form POST. */}
          {fieldKeys.map((key) => (
            <input key={key} type="hidden" name={key} value={draft[key] ?? ""} />
          ))}

          <SheetHeader className="border-b border-border/80 bg-muted/30 px-6 py-5">
            <div className="flex items-start gap-3 pr-6">
              <span
                className={cn(
                  "flex size-10 shrink-0 items-center justify-center rounded-xl ring-1",
                  integration.iconWrap,
                )}
              >
                <Icon className="size-5" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <SheetTitle className="text-base font-semibold tracking-tight">
                    {isActive ? `Configure ${integration.name}` : `Activate ${integration.name}`}
                  </SheetTitle>
                  <Badge tone="brand" className="font-mono text-[10.5px]">
                    Step {stepIndex + 1} of {totalSteps}
                  </Badge>
                </div>
                <SheetDescription className="mt-1 text-xs leading-relaxed">
                  {integration.description}
                </SheetDescription>
              </div>
            </div>

            {/* Interactive progress stepper */}
            <div className="mt-4 flex items-center gap-1.5" role="list" aria-label="Setup steps">
              {integration.steps.map((s, idx) => {
                const sMeta = s.key ? settingsByKey[s.key] : null;
                const sVal = s.key ? (draft[s.key] ?? "").trim() : "";
                const completed = s.isReview
                  ? idx < stepIndex
                  : sVal !== "" || Boolean(sMeta?.Set);
                const current = idx === stepIndex;

                return (
                  <button
                    key={s.key || s.title}
                    type="button"
                    role="listitem"
                    aria-current={current ? "step" : undefined}
                    onClick={() => {
                      setStepError("");
                      setStepIndex(idx);
                    }}
                    className={cn(
                      "group flex min-w-0 flex-1 flex-col gap-1.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    )}
                    title={`Jump to step ${idx + 1}: ${s.title}`}
                  >
                    <span
                      className={cn(
                        "h-1.5 w-full rounded-full transition-colors",
                        current
                          ? "bg-primary"
                          : completed
                            ? "bg-emerald-500"
                            : "bg-border group-hover:bg-muted-foreground/40",
                      )}
                    />
                    <span
                      className={cn(
                        "truncate text-[10.5px] font-medium transition-colors",
                        current
                          ? "text-foreground"
                          : completed
                            ? "text-emerald-700"
                            : "text-muted-foreground",
                      )}
                    >
                      {s.shortLabel}
                    </span>
                  </button>
                );
              })}
            </div>
          </SheetHeader>

          {/* Focused single-step body */}
          <div className="flex-1 overflow-y-auto px-6 py-6">
            <div className="space-y-5">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <Label
                    htmlFor={step.key ? `wizard-${step.key}` : undefined}
                    className="text-[15px] font-semibold tracking-tight text-foreground"
                  >
                    {step.title}
                  </Label>
                  {step.isReview ? (
                    <Badge tone="brand" className="gap-1">
                      <Sparkles className="size-3" />
                      Ready
                    </Badge>
                  ) : step.required ? (
                    <Badge variant="outline" className="text-[10.5px] font-medium">
                      required
                    </Badge>
                  ) : (
                    <Badge variant="secondary" className="text-[10.5px] font-medium">
                      optional
                    </Badge>
                  )}
                </div>
                <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">{step.what}</p>
              </div>

              {step.key ? (
                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <Code className="text-[11px]">{step.key}</Code>
                    {step.secret ? (
                      <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                        <Lock className="size-3" />
                        write-only secret
                      </span>
                    ) : null}
                  </div>

                  {step.secret && alreadySet ? (
                    <div className="inline-flex items-center gap-1.5 rounded-md bg-emerald-50 px-2.5 py-1 text-[11.5px] font-medium text-emerald-800 ring-1 ring-emerald-200/70">
                      <KeyRound className="size-3" />
                      Currently stored — leave blank to keep existing value
                    </div>
                  ) : null}

                  <div className="relative">
                    <Input
                      id={`wizard-${step.key}`}
                      type={step.secret && !revealSecret[step.key] ? "password" : "text"}
                      value={currentVal}
                      onChange={(e) => updateValue(step.key, e.target.value)}
                      autoComplete={step.secret ? "new-password" : "off"}
                      placeholder={
                        step.secret && alreadySet
                          ? "Leave blank to keep current secret"
                          : step.placeholder
                      }
                      className={cn(
                        "h-10 font-mono text-[12.5px]",
                        step.secret ? "pr-10" : "",
                        stepError ? "border-destructive focus-visible:ring-destructive/30" : "",
                      )}
                      autoFocus
                    />
                    {step.secret ? (
                      <button
                        type="button"
                        onClick={() =>
                          setRevealSecret((prev) => ({ ...prev, [step.key]: !prev[step.key] }))
                        }
                        aria-label={revealSecret[step.key] ? "Hide secret" : "Show secret"}
                        className="absolute inset-y-0 right-0 flex w-9 items-center justify-center text-muted-foreground hover:text-foreground"
                      >
                        {revealSecret[step.key] ? (
                          <EyeOff className="size-4" />
                        ) : (
                          <Eye className="size-4" />
                        )}
                      </button>
                    ) : null}
                  </div>

                  {stepError ? (
                    <p className="text-xs font-medium text-destructive">{stepError}</p>
                  ) : null}
                </div>
              ) : (
                <div className="rounded-xl border border-border bg-muted/30 p-4">
                  <div className="text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
                    Summary
                  </div>
                  <div className="mt-2.5 space-y-2">
                    {integration.steps
                      .filter((s) => Boolean(s.key))
                      .map((s) => {
                        const val = (draft[s.key] ?? "").trim();
                        const sMeta = settingsByKey[s.key];
                        const has = val !== "" || Boolean(sMeta?.Set);
                        return (
                          <div
                            key={s.key}
                            className="flex items-center justify-between gap-3 text-xs"
                          >
                            <span className="font-medium text-foreground">{s.title}</span>
                            {has ? (
                              <span className="truncate font-mono text-[11.5px] text-emerald-700">
                                {s.secret ? "configured (hidden)" : val || sMeta?.Value}
                              </span>
                            ) : (
                              <span className="text-muted-foreground">not set</span>
                            )}
                          </div>
                        );
                      })}
                  </div>
                </div>
              )}

              {step.advancedFields && step.advancedFields.length > 0 ? (
                <details className="rounded-xl border border-border bg-muted/25 p-4">
                  <summary className="cursor-pointer select-none text-xs font-semibold text-foreground">
                    Advanced overrides (optional)
                    <span className="ml-2 font-normal text-muted-foreground">
                      Leave blank to auto-create per workspace
                    </span>
                  </summary>
                  <div className="mt-4 space-y-4">
                    {step.advancedFields.map((adv) => (
                      <div key={adv.key} className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2">
                          <Label
                            htmlFor={`wizard-${adv.key}`}
                            className="text-xs font-medium text-foreground"
                          >
                            {adv.title}
                          </Label>
                          <div className="flex items-center gap-1.5">
                            <Code className="text-[10.5px]">{adv.key}</Code>
                            <Badge variant="secondary" className="text-[10px] font-medium">
                              optional
                            </Badge>
                          </div>
                        </div>
                        <Input
                          id={`wizard-${adv.key}`}
                          type="text"
                          value={draft[adv.key] ?? ""}
                          onChange={(e) => updateValue(adv.key, e.target.value)}
                          autoComplete="off"
                          placeholder={adv.placeholder}
                          className="h-9 font-mono text-[12px]"
                        />
                        <p className="text-[11.5px] leading-relaxed text-muted-foreground">
                          {adv.what}
                        </p>
                      </div>
                    ))}
                  </div>
                </details>
              ) : null}

              {/* Practical guidance card */}
              <div className="space-y-3 rounded-xl border border-border bg-card p-4 shadow-2xs">
                <div className="text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
                  Where to find this
                </div>
                <ol className="space-y-2 text-[12.5px] leading-relaxed text-foreground/85">
                  {step.where.map((line, i) => (
                    <li key={i} className="flex gap-2.5">
                      <span className="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-muted font-mono text-[10px] font-semibold text-muted-foreground">
                        {i + 1}
                      </span>
                      <span>{line}</span>
                    </li>
                  ))}
                </ol>

                {step.scopes && step.scopes.length > 0 ? (
                  <div className="border-t border-border/70 pt-3">
                    <div className="mb-1.5 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
                      Permissions / scopes
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {step.scopes.map((scope) => (
                        <Badge
                          key={scope}
                          variant="outline"
                          className="bg-muted/50 font-mono text-[10.5px] font-medium text-foreground"
                        >
                          {scope}
                        </Badge>
                      ))}
                    </div>
                  </div>
                ) : null}

                {copyInfo ? (
                  <div className="border-t border-border/70 pt-3">
                    <CopyBox label={copyInfo.label} value={copyInfo.value} />
                  </div>
                ) : null}
              </div>
            </div>
          </div>

          <SheetFooter className="flex-row items-center justify-between gap-2 border-t border-border/80 bg-muted/20 px-6 py-4">
            <Button type="button" variant="outline" onClick={handleBack} disabled={isFirst}>
              <ArrowLeft />
              Back
            </Button>

            <div className="flex items-center gap-2">
              {!isLast && !step.required ? (
                <Button type="button" variant="ghost" onClick={handleSkip}>
                  Skip
                </Button>
              ) : null}
              {!isLast ? (
                <Button type="button" onClick={handleNext}>
                  Next
                  <ArrowRight />
                </Button>
              ) : (
                <Button type="submit">
                  <Check />
                  {actionLabel}
                </Button>
              )}
            </div>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}
