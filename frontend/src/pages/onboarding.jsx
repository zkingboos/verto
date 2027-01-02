import { useState } from "react";
import { Head } from "@inertiajs/react";
import { ArrowLeft, ArrowRight, Check, ChevronDown, DatabaseBackup, ExternalLink, Rocket } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { Badge, ButtonLink, CopyBox, ErrBanner, Field, GitHubMark, LogoMark, OkBanner } from "../components";
import { RestoreBackupCard } from "./backups";
import { RegistrationChoices } from "./users";

const STEPS = [
  { key: "welcome", title: "Welcome", hint: "New or restored" },
  { key: "github", title: "GitHub sign-in", hint: "URL and OAuth app" },
  { key: "admin", title: "Administrator", hint: "Your account" },
  { key: "policy", title: "Access policy", hint: "Who can join" },
];

function StepRail({ step }) {
  const current = STEPS.findIndex((s) => s.key === step);
  return (
    <ol className="flex gap-2 md:flex-col md:gap-1" aria-label="Setup progress">
      {STEPS.map((s, i) => {
        const done = i < current;
        const active = i === current;
        return (
          <li
            key={s.key}
            aria-current={active ? "step" : undefined}
            className={cn("flex flex-1 items-center gap-3 rounded-lg p-2 md:flex-none", active && "bg-white/[0.07]")}
          >
            <span
              className={cn(
                "flex size-7 shrink-0 items-center justify-center rounded-full border text-xs font-semibold",
                done && "border-transparent bg-emerald-500 text-white",
                active && "border-transparent bg-primary text-primary-foreground",
                !done && !active && "border-white/20 text-white/60",
              )}
            >
              {done ? <Check className="size-3.5" aria-label="done" /> : i + 1}
            </span>
            <span className="hidden min-w-0 md:block">
              <span className={cn("block text-sm font-medium", active || done ? "text-white" : "text-white/60")}>
                {s.title}
              </span>
              <span className="block text-xs text-white/50">{s.hint}</span>
            </span>
          </li>
        );
      })}
    </ol>
  );
}

function StepHeading({ title, children }) {
  return (
    <div className="grid gap-1.5">
      <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
      <p className="text-sm leading-relaxed text-muted-foreground">{children}</p>
    </div>
  );
}

function StartOption({ icon: Icon, title, children, badge, ...props }) {
  const Comp = props.href ? "a" : "button";
  return (
    <Comp
      {...(props.href ? {} : { type: "button" })}
      {...props}
      className="group flex flex-col items-start gap-3 rounded-xl border border-border bg-card p-5 text-left outline-none transition-colors hover:border-primary/50 hover:bg-primary/5 focus-visible:ring-3 focus-visible:ring-ring/50 disabled:pointer-events-none disabled:opacity-60 aria-expanded:border-primary"
    >
      <span className="flex size-10 items-center justify-center rounded-lg bg-primary/10 text-primary">
        <Icon className="size-5" />
      </span>
      <span className="grid gap-1">
        <span className="flex flex-wrap items-center gap-2 font-medium">
          {title}
          {badge ? <Badge>{badge}</Badge> : null}
        </span>
        <span className="text-xs leading-relaxed text-muted-foreground">{children}</span>
      </span>
    </Comp>
  );
}

function UnlockStep() {
  return (
    <>
      <StepHeading title="Enter the setup token">
        This instance has no administrator yet. To prove that you run it, copy the setup token from the
        server log.
      </StepHeading>
      <form method="post" action="/onboarding/unlock" className="grid grid-cols-1 gap-5">
        <Field
          label="Setup token"
          htmlFor="setup_token"
          hint="Look for the line starting with SETUP REQUIRED. It is printed again at every restart until setup is done."
        >
          <Input
            id="setup_token"
            name="setup_token"
            type="password"
            required
            autoFocus
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
        <div>
          <Button type="submit">
            Continue
            <ArrowRight />
          </Button>
        </div>
      </form>
    </>
  );
}

function WelcomeStep({ restore }) {
  const [restoring, setRestoring] = useState(false);
  return (
    <>
      <StepHeading title="Set up Verto">
        Connect GitHub and create the first administrator, or bring back an existing instance.
      </StepHeading>
      <div className="grid gap-3 sm:grid-cols-2">
        <StartOption href="/onboarding?step=github" icon={Rocket} title="New instance setup">
          Connect GitHub sign-in and create the first administrator.
        </StartOption>
        <StartOption
          icon={DatabaseBackup}
          title="Restore from backup"
          badge={restore.available ? "" : "Not available"}
          disabled={!restore.available}
          aria-expanded={restoring}
          onClick={() => setRestoring(!restoring)}
        >
          {restore.available
            ? "Bring back workspaces, settings and users from a Verto backup."
            : restore.hasData
              ? "This instance already holds data. Finish the setup, then restore under Backups."
              : "This build does not include the backup engine."}
        </StartOption>
      </div>
      {restoring ? (
        <RestoreBackupCard
          action={restore.action}
          maxUploadBytes={restore.maxUploadBytes}
          confirm={false}
          title="Restore from a backup"
          description="Afterwards, sign in with an account that exists in the backup."
        />
      ) : null}
    </>
  );
}

function FromEnv() {
  return <Badge>set by environment</Badge>;
}

function callbackURL(publicURL) {
  const base = publicURL.trim().replace(/\/+$/, "");
  return base ? base + "/oauth/callback" : "";
}

function GitHubStep({ github, setupCompleted }) {
  const [publicURL, setPublicURL] = useState(github.publicURL || "");
  const callback = github.callbackOverride || callbackURL(publicURL);
  const [showApp, setShowApp] = useState(Boolean(github.appID) && !github.appFromEnv);
  return (
    <>
      <StepHeading title="Connect GitHub sign-in">
        People sign in to Verto with their GitHub account, through an OAuth app that you own.
      </StepHeading>
      <form method="post" action="/onboarding/github" className="grid grid-cols-1 gap-6">
        <Field
          label={
            <span className="flex items-center gap-2">Public URL {github.publicURLFromEnv ? <FromEnv /> : null}</span>
          }
          htmlFor="public_url"
          hint="The address people use to open Verto, without a path."
        >
          <Input
            id="public_url"
            name="public_url"
            type="url"
            required
            value={publicURL}
            onChange={(e) => setPublicURL(e.target.value)}
            readOnly={github.publicURLFromEnv}
            placeholder="https://verto.example.com"
          />
        </Field>

        {github.oauthFromEnv ? (
          <div className="grid gap-3 rounded-xl border border-border p-4 text-sm">
            <span className="flex items-center gap-2 font-medium">
              GitHub OAuth app <FromEnv />
            </span>
            <p className="text-xs text-muted-foreground">
              The client ID and secret come from this server&apos;s environment variables. Check that the
              OAuth app uses this callback URL:
            </p>
            <CopyBox label="Authorization callback URL" value={callback} />
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 rounded-xl border border-border p-4">
            <ol className="grid grid-cols-1 gap-4 text-sm [counter-reset:n]">
              <li className="grid grid-cols-1 gap-2">
                <span>
                  <b>1.</b> Open GitHub and register a new OAuth app, in your account or organization.
                </span>
                <div>
                  <Button asChild variant="outline" size="sm">
                    <a href="https://github.com/settings/applications/new" target="_blank" rel="noreferrer">
                      <GitHubMark />
                      New OAuth app
                      <ExternalLink />
                    </a>
                  </Button>
                </div>
              </li>
              <li className="grid grid-cols-1 gap-2">
                <span>
                  <b>2.</b> Use any name, and paste these two addresses:
                </span>
                <CopyBox label="Homepage URL" value={publicURL} />
                <CopyBox label="Authorization callback URL" value={callback} />
              </li>
              <li className="grid grid-cols-1 gap-3">
                <span>
                  <b>3.</b> Press “Register application”, then “Generate a new client secret”, and copy both
                  values here.
                </span>
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Client ID" htmlFor="client_id">
                    <Input
                      id="client_id"
                      name="client_id"
                      required
                      defaultValue={github.clientID}
                      autoComplete="off"
                      spellCheck={false}
                    />
                  </Field>
                  <Field
                    label="Client secret"
                    htmlFor="client_secret"
                    hint={github.clientSecretSet ? "A secret is saved. Leave empty to keep it." : ""}
                  >
                    <Input
                      id="client_secret"
                      name="client_secret"
                      type="password"
                      required={!github.clientSecretSet}
                      placeholder={github.clientSecretSet ? "••••••••" : ""}
                      autoComplete="off"
                    />
                  </Field>
                </div>
              </li>
            </ol>
          </div>
        )}

        {github.appFromEnv ? (
          <p className="flex items-center gap-2 text-sm text-muted-foreground">
            GitHub repository access <FromEnv />
          </p>
        ) : (
          <div className="rounded-xl border border-border">
            <button
              type="button"
              aria-expanded={showApp}
              onClick={() => setShowApp(!showApp)}
              className="flex w-full items-center justify-between gap-3 rounded-xl p-4 text-left text-sm outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
            >
              <span>
                <span className="font-medium">GitHub App for private repositories</span>{" "}
                <span className="text-muted-foreground">(optional)</span>
              </span>
              <ChevronDown className={cn("size-4 shrink-0 transition-transform", showApp && "rotate-180")} />
            </button>
            {/* Stays mounted so that collapsing it never drops saved values. */}
            <div className={cn("grid gap-4 border-t p-4", !showApp && "hidden")}>
              <p className="text-xs leading-relaxed text-muted-foreground">
                Lets Verto read deploy recipes from private repositories. It needs read-only access to
                repository contents. Clear the App ID to remove it.
              </p>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="App ID" htmlFor="app_id">
                  <Input id="app_id" name="app_id" inputMode="numeric" defaultValue={github.appID} autoComplete="off" />
                </Field>
                <Field label="Installation ID" htmlFor="app_installation_id" hint="Found automatically when empty.">
                  <Input
                    id="app_installation_id"
                    name="app_installation_id"
                    inputMode="numeric"
                    defaultValue={github.appInstallationID}
                    autoComplete="off"
                  />
                </Field>
              </div>
              <Field
                label="Private key (PEM)"
                htmlFor="app_private_key"
                hint={github.appPrivateKeySet ? "A key is saved. Leave empty to keep it." : ""}
              >
                <Textarea
                  id="app_private_key"
                  name="app_private_key"
                  rows={4}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder={github.appPrivateKeySet ? "••••••••" : "-----BEGIN RSA PRIVATE KEY-----"}
                  className="font-mono text-xs"
                />
              </Field>
            </div>
          </div>
        )}

        <div className="flex items-center justify-between gap-3">
          <ButtonLink href={setupCompleted ? "/" : "/onboarding"} variant="ghost">
            <ArrowLeft />
            {setupCompleted ? "Back to Verto" : "Back"}
          </ButtonLink>
          <Button type="submit">
            {setupCompleted ? "Save" : "Save and continue"}
            {setupCompleted ? null : <ArrowRight />}
          </Button>
        </div>
      </form>
    </>
  );
}

function AdminStep({ authURL }) {
  return (
    <>
      <StepHeading title="Create the administrator">
        Sign in with the GitHub account that should own this instance. The first account to sign in
        becomes the super admin, and the setup closes for everyone else.
      </StepHeading>
      <Button asChild size="lg" className="w-full sm:w-fit">
        <a href={authURL}>
          <GitHubMark />
          Sign in with GitHub
        </a>
      </Button>
      <p className="text-xs leading-relaxed text-muted-foreground">
        If GitHub reports a wrong redirect URL or client, go back and compare the values with your OAuth
        app.
      </p>
      <div>
        <ButtonLink href="/onboarding?step=github" variant="ghost">
          <ArrowLeft />
          Back
        </ButtonLink>
      </div>
    </>
  );
}

function PolicyStep({ registrationMode }) {
  const [mode, setMode] = useState(registrationMode);
  return (
    <>
      <StepHeading title="Who can join?">
        You are the administrator now. Choose what happens when someone new signs in with GitHub. You
        can change this later under Users.
      </StepHeading>
      <form method="post" action="/onboarding/policy" className="grid grid-cols-1 gap-6">
        <RegistrationChoices mode={mode} onChange={setMode} />
        <div className="flex justify-end">
          <Button type="submit">
            Finish setup
            <ArrowRight />
          </Button>
        </div>
      </form>
    </>
  );
}

export function OnboardingPage({
  step = "welcome",
  setupCompleted = false,
  github = {},
  registrationMode = "invite_only",
  authURL = "/auth/github",
  saved = false,
  errorMessage = "",
  restore = {},
}) {
  return (
    <div className="min-h-screen bg-background md:grid md:grid-cols-[280px_minmax(0,1fr)]">
      <Head title="Set up Verto" />
      <aside className="bg-sidebar p-4 md:min-h-screen md:p-6">
        <div className="mb-4 flex items-center gap-2.5 md:mb-10">
          <LogoMark variant="dark" />
          <span className="text-base font-semibold tracking-tight text-white">Verto</span>
        </div>
        <StepRail step={step === "unlock" ? "welcome" : step} />
      </aside>
      <main className="flex justify-center bg-grid p-4 py-8 md:items-start md:p-10 lg:pt-20">
        <div className="grid w-full max-w-2xl grid-cols-1 content-start gap-6 rounded-2xl bg-card p-6 shadow-lg ring-1 ring-border/80 md:p-8">
          {errorMessage ? <ErrBanner>{errorMessage}</ErrBanner> : null}
          {saved ? <OkBanner>GitHub settings saved.</OkBanner> : null}
          {step === "unlock" ? <UnlockStep /> : null}
          {step === "welcome" ? <WelcomeStep restore={restore} /> : null}
          {step === "github" ? <GitHubStep github={github} setupCompleted={setupCompleted} /> : null}
          {step === "admin" ? <AdminStep authURL={authURL} /> : null}
          {step === "policy" ? <PolicyStep registrationMode={registrationMode} /> : null}
        </div>
      </main>
    </div>
  );
}
