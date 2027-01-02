# Verto

[![CI](https://github.com/zkingboos/verto/actions/workflows/ci.yml/badge.svg)](https://github.com/zkingboos/verto/actions/workflows/ci.yml)

Lightweight deploy tool, ArgoCD-style but much smaller, centered on GitHub. One Go binary with two roles: **`verto serve`** (the central, outside the clusters) and **`verto agent`** (one per cluster, outbound-only). The app's CI builds + pushes the image and makes a `POST` to the central; the target cluster's agent claims the job and applies the manifests via kubectl.

> **Status: Phase 21 (deploy straight from the Kubernetes manifests folder).** The central→queue→agent→apply flow is proven against **two real k3d clusters**, onboarding happens entirely through the UI, **managed provisioning** creates a real Postgres database+role, a Redis ACL user and a Garage S3 bucket with a scoped key per environment (credentials injected as the native `verto-managed` Secret, `%VERTO_*%` placeholders resolved in recipes), recipes/manifests can be read straight from the app repo via the **GitHub Contents API** (GitHub App ephemeral tokens, ETag/304 caching), each environment gets **Cloudflare Access** protection (configurable in the UI), a **GlitchTip** project with its DSN injected into deploys, a **VictoriaMetrics** panel, per-environment **variables** saved from the UI and injected into the `verto-managed` Secret (with `%VERTO_*%` resolution), **custom domains** with an automatically generated/patched **Ingress** (automatic wildcard hostname + host/path rules, preview/confirm), **environment removal** with typed confirmation and full teardown (Postgres `pg_dump` backup then drop db/role, Redis ACL user, Garage bucket+key, Cloudflare Access app, GlitchTip project), each environment panel also inventories the **Secrets** declared in the recipe (names + keys only, never values) with a link to the latest deployed commit alongside the keys Verto injects into `verto-managed`, **agent RPC** (outbound-only command queue) serves environment health (pods, restarts, deployments, events), container logs (current/previous/follow), live cluster secret names/keys, and read-only cluster snapshots (nodes/workloads/events), **built-in browsers** (PostgreSQL SQL console, Redis keys/values, S3 objects) use each environment's own scoped credentials, the workspace **Shared services** catalog links them, the workspace **Health** tab shows the **dependency map** plus tenant deployments/events, **per-metric expandable charts** open at `/metrics/{key}`, the database enforces **row-level security per workspace** (denormalized `workspace_id` + `workspace_isolation` policies that fail closed, proven by `TestRLSWorkspaceIsolation` against a real restricted role), `NEXT_PUBLIC_*` variables leave the build pipeline as a **generated env.js** (`window.__ENV`) served at runtime from the `verto-runtime-env` ConfigMap — no rebuild on variable change or rollback — onboarding is **GitHub-driven** (the operator's OAuth token lists their realms — login + organizations — and repositories, suggested on the workspace form and picked on the project form), the root **domains registry** holds the default domains and workspace creation only accepts pre-existing values (clusters with a registered agent, domains registered for that cluster — strict drop-downs, validated server-side), each workspace has a switchable **default domain** card, projects are the grouping level inside workspaces (`Workspaces → projects → environments`, one environment covering the whole stack from the recipe manifests), a project deploys **straight from the Kubernetes manifests folder** (`deploy/`, `k8s/` — no recipe file needed) or from a `deploy.yaml` recipe, and the UI is protected by **GitHub OAuth login** with an optional organization allow list. **Planned (documented, not implemented):** Cloudflare DNS SaaS via OAuth2 — automatic wildcard record management for the registry. Full design in [`docs/superpowers/specs/2026-12-30-verto-design.md`](docs/superpowers/specs/2026-12-30-verto-design.md).

## How a deploy runs

```
GitHub Actions (build + test + push image)
        │  POST /api/deploy  (Bearer token per app)
        ▼
┌─────────────────────────────┐
│  CENTRAL (verto serve)      │──► Postgres (queue, workspaces, apps, events)
│  chi + sqlc + goose + templ │
└──────────────┬──────────────┘
               │  outbound long-poll (the agent dials out)
               ▼
┌─────────────────────────────┐
│  AGENT (verto agent)        │  cluster01..N
│  claims job (SKIP LOCKED)   │
│  kubectl apply + set image  │
│  + rollout status           │
│  reports stages             │
└─────────────────────────────┘
```

## Run the local demo

Prerequisites: Docker, Go 1.26+ (`sqlc`/`goose`/`templ` in `~/go/bin` optional, only to regenerate code). The k3d demo additionally needs `k3d` and `kubectl`.

```bash
./scripts/demo.sh
```

It is a shortcut to the `TestDeployFlowEndToEnd` integration test: it boots a
throwaway Postgres (testcontainers), seeds data as a **fixture inside the test**
(the production binary carries no example data), starts the central + a real
agent (in `dry-run`, no cluster) and drives the deploy to `done`, showing the
timeline.

The seed/example data lives in `internal/api/deploy_flow_test.go`. Creating
workspace/app/token by hand comes with onboarding; for now the flow is
exercised by the test.

To see the UI, run the central against a local Postgres and browse to `/`:

```bash
docker compose up -d postgres
go run ./cmd/verto migrate
go run ./cmd/verto serve     # then open http://localhost:8080/
```

### Real apply on k3d (two clusters)

```bash
./scripts/demo-k3d.sh          # add --keep to leave everything running
```

It creates k3d clusters `dev-a`/`dev-b` if missing, starts the central plus one
real agent per cluster (`VERTO_AGENT_KUBECTL_CONTEXT` selects the kubeconfig
context), POSTs a deploy per workspace and waits for both to reach `done` —
real `kubectl apply`, `set image` and `rollout status`, no dry-run. The demo
verifies the deployments/pods in both clusters and prints the timeline.

The agent's `dry_run` mode (used by the integration test) simulates the
rollout; the real kubectl path lives in `internal/agent/agent.go`.

### Onboarding through the UI

With the central running (`verto serve`), everything is created in the browser:

1. **Workspaces** → ＋ Add workspace (name, cluster and base domain chosen
   from drop-downs of **pre-registered values** — see below) — with a
   confirmation step.
2. Inside the workspace → ＋ Add project (name, repo, recipe path, image) —
   a project's environment deploys the whole stack from the recipe (multiple
   pods/services in one namespace).
3. Inside the app → ＋ Add environment (name, auto/manual mode; namespace
   defaults to `<workspace>-<name>`).
4. App → **Deploy tokens** → generate a token (scoped to one environment or
   all) — the plain value is **shown exactly once**; only its hash is stored.
5. **Clusters** → ＋ Register agent — generates the agent token (shown once);
   run the agent with `VERTO_AGENT_TOKEN=<token>` and
   `VERTO_CLUSTER=<cluster name>`.

`TestOnboardingFlowEndToEnd` proves this whole path through the HTTP forms
only (no fixture seeding): create everything, deploy with the UI-generated
token, then revoke it and confirm the POST starts returning 401.

### Domains registry (pre-registered base domains)

Workspaces can only be created with **pre-existing values**:

- **Cluster**: a drop-down of clusters that have a registered agent
  (`ListRegisteredClusters`). Unregistered clusters are rejected server-side.
- **Base domain**: a drop-down of the **domains registry**
  (`managed_domains` table, UI at **Domains**). Register a wildcard/bare host
  (`*.a.example.com`) bound to a cluster after pointing its DNS record —
  manual or Cloudflare (`provider` field, ready for future automation) — at
  the cluster's ingress. Workspace creation validates the pair server-side:
  the cluster must have an agent and the domain must be registered **for that
  cluster**.

`TestOnboardingFlowEndToEnd` covers the registry round-trip (add/remove via
the UI, drop-down options on the workspace form) and both rejections
(unregistered domain, agent-less cluster).

**Workspace default domain.** The root registry holds the **default domains
pool**. Each workspace picks one as its default (the automatic
`<project>-<environment>.<domain>` hostnames); inside the workspace the
**Default domain** card can switch it to any other registry domain bound to
the same cluster — the new host is picked up on the next deploy. Projects are
the grouping level inside workspaces (`Workspaces → projects → environments`),
and one project environment covers the whole stack (multiple pods) from the
recipe manifests.

### Cloudflare DNS SaaS (planned)

Not implemented yet — the `provider` column (`manual` / `cloudflare`) in the
domains registry is the hook. Plan, so external projects (e.g. BarberGrid) can
migrate their DNS flow onto Verto:

- **OAuth2 with Cloudflare**: authorization-code flow against
  `https://dash.cloudflare.com/oauth2/auth` + `https://dash.cloudflare.com/oauth2/token`
  (scopes `zone:read zone:edit`), the same session-cookie pattern as the
  GitHub login. The operator's token lets Verto list their zones and find the
  zone that matches each registered domain.
- **Automatic wildcard records**: registering `*.a.example.com` for cluster X
  would create/patch the wildcard record (A/CNAME) pointing at cluster X's
  ingress IP through the Cloudflare API, and remove it when the registry entry
  is deleted — the "add domain" flow stays exactly the same in the UI, only
  the DNS step becomes automatic.
- **Fallback semantics**: workspaces without their own default domain fall
  back to the registry's defaults, so a new workspace is reachable as soon as
  its record exists.

### Managed provisioning

Configure the admin endpoints once on the central (empty = provisioner
disabled):

```bash
VERTO_PG_ADMIN_DSN="postgres://admin:***@pg-host:5432/postgres"  # CREATEDB+CREATEROLE
VERTO_REDIS_ADMIN_URL="redis-host:6379"
VERTO_GARAGE_ADMIN_URL="http://garage-admin:3903"                # Garage Admin API v2
VERTO_GARAGE_ADMIN_TOKEN="***"                                   # admin bearer token
VERTO_S3_ENDPOINT="https://s3.example.com"                       # S3 API apps use
VERTO_S3_REGION="garage"
# optional: hosts apps actually use (default: the admin endpoints' host;
# S3 endpoint defaults to http://<Garage admin host>:3900, region to "garage")
VERTO_PG_PUBLIC_HOST=... VERTO_REDIS_PUBLIC_HOST=...
```

When an environment is created, the central provisions (idempotently):

- **Postgres**: database + login role named `<workspace>_<app>_<env>`;
- **Redis**: ACL user scoped to the `<name>:*` key prefix;
- **S3/Garage**: bucket `<workspace>-<app>-<env>` and access key
  `<bucket>-app` with read/write (not owner) on that bucket only (Garage
  Admin API **v2** is required, e.g. Garage v2.6).

Credentials are generated by the central, stored in `managed_resources` and
injected into every deploy as the native `verto-managed` Secret
(`DATABASE_URL`, `REDIS_URL`, and for S3 `S3_BUCKET`, `S3_ACCESS_KEY_ID`,
`S3_SECRET_ACCESS_KEY`, `S3_ENDPOINT`, `S3_REGION`). Recipes can reference
`%VERTO_DATABASE%`, `%VERTO_REDIS%`, `%VERTO_S3_BUCKET%`,
`%VERTO_S3_ENDPOINT%`, `%VERTO_S3_REGION%`, `%VERTO_S3_ACCESS_KEY_ID%` and
`%VERTO_S3_SECRET_ACCESS_KEY%`, resolved at deploy time. If the S3 key was
deleted out-of-band, the next provision/reconcile recreates it and updates the
stored credential. The environment page lists the provisioned resources.

Prove it locally with `./scripts/demo-provision.sh` (docker compose Postgres +
Redis + Garage v2), or see `TestProvisionedDeployInjectsSecret`, which
provisions against real testcontainers Postgres/Redis (and a fake Garage),
verifies the role and ACL user actually authenticate (and that the ACL user
cannot write outside its prefix), then claims a deploy and asserts the job
carries the Secret with resolved connection strings. `TestS3ProvisioningAgainstRealGarage`
boots a real single-node Garage container and checks the bucket, scoped
read/write key and credential repair end to end.

### Recipes via the GitHub Contents API

By default (dev) recipes are read from disk (`VERTO_RECIPE_ROOT`, `file://`).
In production configure the GitHub App instead — the central reads
`deploy.yaml` and the manifest directory from the app repo at the deployed
commit (`ref=<sha>`), with no clone and no disk, caching contents and
revalidating with `If-None-Match` (304 = no re-download):

```bash
VERTO_GITHUB_APP_ID=123456 \
VERTO_GITHUB_APP_PRIVATE_KEY_FILE=/etc/verto/github-app.pem  # RSA PKCS#1 or PKCS#8
# optional: pin an installation; empty resolves it per repo via /repos/{repo}/installation
VERTO_GITHUB_INSTALLATION_ID=...
# dev alternative to a GitHub App (static token, no JWT exchange)
VERTO_GITHUB_TOKEN=...
VERTO_GITHUB_API_URL=https://api.github.com   # override for tests/GH Enterprise
```

The app exchanges a short-lived RS256 JWT for ephemeral installation tokens
(cached until shortly before expiry) and authenticates every Contents API call
with them. `TestGitHubSourceLoadWithETag` and `TestGitHubAppTokenSource` cover
the Contents API round trip, ETag/304 revalidation and the JWT/token exchange
against an `httptest` server.

**Recipe path = manifests folder or recipe file.** The project form's recipe
path accepts both:

- a **plain Kubernetes manifests directory** (`deploy/`, `k8s/` — the default
  in the form): every `.yaml`/`.yml` file in it is applied, no `deploy.yaml`
  needed (name/image come from the project row);
- a **recipe file** (`deploy.yaml`) with `app`/`image`/`manifests`/optional
  `depends_on`, whose manifests directory is resolved relative to it.

Both work with the disk source and the GitHub source
(`TestFileSourceManifestsDirectory`, `TestGitHubSourceManifestsDirectory`).

### GitHub Action: `uses: zkingboos/verto`

The repo is also a reusable composite action (`action.yml` at the root), so
any workflow deploys with one step — build + push + POST, nothing else:

```yaml
deploy:
  runs-on: ubuntu-latest
  needs: build
  steps:
    - uses: actions/checkout@v5
    - uses: zkingboos/verto@main   # pin a tag (v0.1.0+) for production
      with:
        central: https://verto.example.com
        token: ${{ secrets.VERTO_TOKEN }}   # Verto UI → project → Deploy tokens
        environment: staging
        image: registry.example.com/acme/backend:${{ github.sha }}
```

By default it waits until the deploy reaches `done` (failing the step on
`failed`/`superseded` or timeout); `wait: false` fires the deploy and returns.
Outputs: `deploy-id`, `state` and `url` (central UI page). Extras: `sha`,
`actor`, `timeout-seconds`, `poll-seconds`. The entrypoint
(`scripts/action-deploy.sh`, bash + curl only) is covered by CI
(`internal/action`) against fake centrals: success, failed state, timeout,
no-wait mode and bad token.

### Per-environment integrations

All integrations are configured once on the central; an unset variable simply
disables that integration (the UI keeps working and says so).

```bash
# Cloudflare Access (Zero Trust) — one self-hosted Access app + allow policy per environment
VERTO_CF_ACCOUNT_ID=...
VERTO_CF_API_TOKEN=...
VERTO_CF_API_URL=https://api.cloudflare.com/client/v4   # override for tests
VERTO_CF_IDP_GITHUB=...   # Cloudflare Identity Provider id for GitHub login
VERTO_CF_IDP_GOOGLE=...   # Cloudflare Identity Provider id for Google login

# GlitchTip (Sentry-compatible) — one project per environment, DSN injected into deploys
VERTO_GLITCHTIP_URL=https://glitchtip.example.com
VERTO_GLITCHTIP_TOKEN=...
VERTO_GLITCHTIP_ORG=acme
VERTO_GLITCHTIP_TEAM=verto

# VictoriaMetrics (Prometheus-compatible query API) for the environment metrics panel
VERTO_VM_URL=http://victoria-metrics:8428
```

- **Cloudflare Access**: each environment's page has an **Access** card and a
  configure form (preview → confirm) to choose `public` (no protection,
  deletes the Access app), `otp` (Cloudflare one-time PIN), `github` or
  `google` (requires the matching `VERTO_CF_IDP_*` id). The allow list takes
  comma-separated emails and domains (`alice@example.com, @example.org`). The
  hostname is derived as `<app>-<env>.<workspace base domain>` (wildcard
  prefix stripped). The Cloudflare app id, AUD and policy id are stored on
  `access_policies` and reused on later changes.
- **GlitchTip**: when an environment is created (and lazily when its page is
  opened), the central creates a project named `<workspace>-<app>-<env>` under
  the configured team (reusing an existing project of the same name) and reads
  its DSN from the project keys. The DSN is stored in
  `environment_integrations` and injected into every deploy as
  `SENTRY_DSN` in the `verto-managed` Secret and as the
  `%VERTO_SENTRY_DSN%` placeholder in recipes.
- **Metrics**: the environment page shows CPU cores, memory working set and
  HTTP request rate cards (last 30 minutes, 30s step) queried from
  VictoriaMetrics via `/api/v1/query_range`, rendered as inline SVG
  sparklines. Without `VERTO_VM_URL` the card explains it is not configured.

`TestIntegrationFlowEndToEnd` exercises the whole path with fake Cloudflare
Access, GlitchTip and VictoriaMetrics servers: environment creation provisions
the GlitchTip project, the UI access form/preview/confirm flow creates, updates
and deletes the Cloudflare app/policy, metrics render on the environment page,
and the claimed deploy job carries `SENTRY_DSN` and resolved
`%VERTO_SENTRY_DSN%`.

### GitHub OAuth login for the UI

The browser UI is protected by GitHub OAuth when these are set on the central
(empty = open UI, dev only):

```bash
VERTO_GITHUB_OAUTH_CLIENT_ID=...
VERTO_GITHUB_OAUTH_CLIENT_SECRET=...
VERTO_AUTH_SECRET=...                        # HMAC key for session/state cookies (e.g. openssl rand -hex 32)
VERTO_GITHUB_OAUTH_REDIRECT_URL=https://verto.example.com/oauth/callback  # optional; derived from request when empty
VERTO_GITHUB_OAUTH_URL=https://github.com    # override for tests/GH Enterprise
VERTO_GITHUB_ALLOWED_ORGS=acme,partner       # comma-separated org logins; empty = any GitHub user
```

- Unauthenticated UI requests redirect to `/login`; **Sign in with GitHub**
  starts the OAuth authorization-code flow (`read:user read:org` scope) with
  a signed, single-use state cookie (10 min TTL).
- `/oauth/callback` exchanges the code, fetches `/user` and `/user/orgs`, and
  checks the org allow list (when configured). Allowed users are upserted into
  `users` and receive an HMAC-signed `verto_session` cookie (7 days, HttpOnly,
  SameSite=Lax, `Secure` behind HTTPS). The sidebar shows the signed-in login
  with a **Log out** button (`POST /logout`).
- `/api/*`, `/healthz` and `/assets/*` stay outside the session middleware;
  the agent and deploy APIs keep using their Bearer tokens.
- `TestAuthFlowEndToEnd` covers the full flow (redirect, state CSRF check,
  token exchange, org allow list, upsert, session cookie, tampered cookie,
  logout, open-redirect fallback, dev open mode) against a fake GitHub
  server.

### GitHub-driven onboarding (realms + repositories)

The operator's OAuth access token is kept inside the signed `verto_session`
cookie, so the central can drive onboarding from their GitHub account:

- **Realms from GitHub** (`GET /github/owners`): the account's login plus its
  organizations. The new-workspace form suggests them (datalist) as the
  workspace name — a workspace maps to a GitHub realm.
- **Repositories from GitHub** (`GET /github/repos`): the account's repos
  (owned, collaborator, organization member; latest pushed first, single page
  of 100). The new-app form shows a **From GitHub** picker that fills the
  name, `owner/repo` and recipe path fields.
- Without a GitHub session (open UI / local demo) the endpoints answer `401`
  JSON and the forms fall back to manual entry — `file://` recipes keep
  working, and connecting a real repo later is only a matter of logging in or
  setting the recipe-source tokens.
- `TestAuthFlowEndToEnd` also asserts both endpoints (JSON shape, picker
  markup, 401 for a tokenless session) against the fake GitHub server.

### Environment variables

Each environment has a plain variable table (`environment_variables`, key +
value) editable from the environment page:

- Keys must match `^[A-Za-z_][A-Za-z0-9_]*$`. Keys managed by the central
  (`DATABASE_URL`, `REDIS_URL`, `S3_*`, `SENTRY_DSN`) and the `VERTO_` prefix
  are reserved and rejected with HTTP 400.
- Values may reference `%VERTO_*%` placeholders (e.g. `%VERTO_DATABASE%`);
  they are resolved at deploy time and shown resolved (`value → resolved`) on
  the environment page.
- At deploy time the central merges the variables into the `verto-managed`
  Secret (`stringData`) alongside the provisioned credentials. Variables
  only exist in the Secret for that deploy; nothing is mounted or pushed to
  the cluster until a deploy is claimed by the agent.
- `TestEnvVarsFlowEndToEnd` covers validation, save, page preview, deploy job
  Secret contents and delete; `TestSecretManifestWithVariables` /
  `TestValidateVariableKey` cover the provision helpers.

### Environment domains and Ingress

Every environment answers automatically on `<app>-<env>.<workspace base domain>`
(wildcard prefix dropped). Custom domains add a host and optional path prefix:

- Environment page **Domains** card lists the automatic host and custom
  entries; **Add domain** → preview → confirm creates one, and **remove** goes
  through a confirmation page. Hosts must be lowercase DNS names (no scheme,
  port or wildcard); paths must start with `/`. Duplicates and the automatic
  host/path are rejected with HTTP 400.
- At deploy time the central finds the first `kind: Service` in the recipe
  manifests (`internal/deploy/ingress.go`) and appends a
  `networking.k8s.io/v1` Ingress named `verto-<app>-<env>` routing the
  automatic hostname `/` (plus merged custom host/path rules) to that
  Service's first port. The agent applies it with the rest of the manifests.
- DNS/TLS for custom domains stay with the cluster ingress/Cloudflare (Verto
  only creates/patches the Ingress). `TestDomainsFlowEndToEnd` covers the UI
  preview/confirm/remove flow and the generated Ingress across deploys;
  `internal/deploy/ingress_test.go` covers hostname derivation, Service
  detection and Ingress rendering.

### Environment removal and teardown

The environment page has a **Remove environment** card leading to a
confirmation page that summarizes everything that will be destroyed. The form
requires typing the environment name; a wrong value returns HTTP 400 without
touching anything. On confirmation Verto:

- backs up the environment's Postgres database with `pg_dump --format=custom`
  into `VERTO_BACKUP_DIR` (default `backups/`, file
  `<resource>-<UTC timestamp>.dump`) — if the backup fails the database is
  **not** dropped and the environment is not removed;
- drops the Postgres database (terminating remaining connections) and role;
- deletes the Redis ACL user (`ACL DELUSER`);
- deletes the Garage/S3 bucket and its scoped key;
- deletes the Cloudflare Access application (when one was created) and the
  GlitchTip project;
- deletes the environment row, cascading variables, domains, managed
  resources, access policy, integrations and deploy history.

Teardown steps are idempotent, so a partially failed removal can be retried
and resumes where it left off. `TestEnvironmentRemovalFlowEndToEnd` exercises
the whole flow against real Postgres/Redis and fake Garage/Cloudflare/GlitchTip
(including the pg_dump backup file and the wrong-confirmation rejection).

### Secrets inventory

The environment panel has a **Secrets** card built from the recipe manifests:
every `Secret` and `SealedSecret` is listed with its **name and key names
only** (multiple documents with the same kind+name are merged and keys sorted).
Values are never read, stored or displayed — app secrets stay as
SealedSecrets in git, and `kubeseal`/SealedSecrets remain the source of truth.
The card also shows the keys Verto injects at deploy time into the
`verto-managed` Secret (provisioned credentials, `SENTRY_DSN` and the
environment variables), and links to the latest deployed commit on GitHub.
`TestSecretsInventoryFlowEndToEnd` asserts the keys are rendered and the
manifest secret values never appear in the page.

### Agent RPC: health, logs, clusters and live secrets

The agent only connects **outward**, so the central queues read-only commands
in `agent_commands` and the agent long-polls `POST /api/agent/commands/claim`
in its own goroutine (independent from the deploy job poll). Commands are
executed with `kubectl` inside the cluster and the result/error is posted to
`POST /api/agent/commands/{id}/result`; only the agent of the command's cluster
may claim or complete it, and stale claimed commands are reclaimed after two
minutes.

- **Health** (`health`, namespace payload): `kubectl get pods/deployments/events -n <ns> -o json`.
  The environment panel's **Health** card shows pods (phase, ready, restarts,
  node, age), deployments and recent events; pods link to their own pod page.
- **Logs** (`logs`, namespace/pod/container/previous/tail payload): one pod
  page per pod with container selector, **current** and **previous (crash)**
  container logs, and **follow** (page refresh every 5s re-tail · 200 lines).
  Logs are read asynchronously—never through kubectl `--follow`, which would
  block the agent command loop.
- **Live secrets** (`secrets`, namespace payload): `kubectl get secrets -n <ns> -o json`
  filtered to names, types and key names (never values; service-account token
  secrets are skipped). The environment **Secrets** card shows the latest live
  snapshot next to the recipe inventory from Phase 12.
- **Cluster snapshot** (`cluster`): nodes (ready, role, version, capacity),
  Deployments and recent events, shown on the **Clusters** page behind a
  "Sync cluster snapshot" button. Workloads/events are filtered to namespaces
  belonging to environments of workspaces bound to that cluster, preserving
  workspace isolation.

`TestAgentRPCFlowEndToEnd` drives the full queue with a fake agent polling the
claim endpoint; `internal/agent/commands_test.go` tests the kubectl JSON
parsing and log argument handling with a fake `kubectl` script. Failed
commands are kept with `status = 'error'` and their error shown in the panel.

### Built-in browsers and shared services

Provisioned resources can be inspected straight from the UI; every browser
connects with the environment's own credentials (never the admin endpoint) and
is only available when the matching resource was provisioned:

- **PostgreSQL** (`/workspaces/{w}/apps/{a}/environments/{e}/browse/postgres`):
  a SQL console that runs statements as the environment's role on its own
  database, rendering columns, up to 200 rows, and the command tag. Errors
  (for example syntax errors) are shown inline.
- **Redis** (`.../browse/redis`): SCAN (cursor-paged) with pattern match,
  type and TTL per key, plus a value viewer for strings, hashes, lists, sets,
  sorted sets and streams (values truncated at 4 KiB). The environment's ACL
  user restricts it to the `<prefix>:*` namespace.
- **S3** (`.../browse/s3`): lists objects by prefix and previews an object
  (text up to 64 KiB, or a hex preview for binary objects) using a
  standard-library AWS Signature V4 (path-style) request with the
  environment's scoped key.
- **Shared services** (`/workspaces/{w}/shared`): catalog of every managed
  PostgreSQL/Redis/S3 resource across the workspace's apps and environments,
  linking to the environment page and each browser.

The environment page's **Provisioned data** table links each resource to its
browser. `TestBrowserFlowEndToEnd` provisions real Postgres/Redis and a fake
S3 endpoint, then drives all three browsers and the shared catalog through the
UI, asserting the Postgres role is the environment's (not admin), Redis never
sees keys outside its prefix, and S3 requests carry SigV4 credentials;
`internal/browser/s3_test.go` covers the listing/preview/signing unit paths.

### Dependency map and tenant Health

Each recipe may declare `depends_on` in `deploy.yaml` (another app name or a
shared service alias such as `postgres`/`PostgreSQL`, `redis`, `s3`). Verto
also **infers** shared service dependencies from `%VERTO_DATABASE%`,
`%VERTO_REDIS%` and `%VERTO_S3_*%` placeholders found in the recipe manifests
or in the app's environment variables for any environment.

`/workspaces/{w}/health` renders the tenant-scoped **Dependency map** as an
SVG graph (apps on the left, shared services on the right) plus an explicit
edge list (for example `pwa → api`, `pwa → Redis`, `api → PostgreSQL`), and
below it the workspace's recent deployments (registered/CI deploys across all
apps/environments) and deploy events. Only apps and resources belonging to the
workspace are shown; other workspaces never appear. The workspace page links
both Health and Shared services.

`TestWorkspaceHealthDependencyMap` exercises the page with a real Postgres
container, explicit `depends_on` and inferred placeholders in manifests and
environment variables; `internal/deploy/deps_test.go` covers recipe parsing
and inference.

### Expandable per-metric charts

Every metric card on the environment panel links to its own page
(`/workspaces/{w}/apps/{a}/environments/{e}/metrics/{key}`) with a range
selector (`30m`, `1h`, `6h`, `24h`, each with its own step), a large SVG chart
and `min`/`max`/`avg`/`latest`/sample-count labels plus the PromQL query used.
The metric keys are the built-in queries (`cpu`, `memory`, `http_requests`)
from `metrics.DefaultQueries(namespace)`; each keeps its own PromQL query and
unit. Unknown keys return 404, invalid ranges fall back to `30m`, and a
central without `VERTO_VM_URL` shows the configuration hint instead of
failing.

`TestMetricDetailExpandableChart` drives the UI against a fake VictoriaMetrics
server and asserts the range-specific `step`, the rendered chart stats and the
range buttons; `internal/metrics/metrics_test.go` covers range parsing,
query lookup and chart building.

### Row-level security per workspace

Migration `0009_rls_workspace.sql` adds a denormalized `workspace_id` to every
tenant table (`environments`, `deploy_tokens`, `deploys`, `deploy_events`,
`managed_resources`, `environment_variables`, `environment_domains`,
`access_policies`, `environment_integrations`), backfills it from the parent
row, keeps it filled on every insert with `BEFORE INSERT` triggers (existing
inserts keep working), indexes it, and enables **Postgres row-level security**
with a `workspace_isolation` policy: a row is visible/writable only when its
`workspace_id` matches `verto_current_workspace()` (the `verto.workspace_id`
transaction-local GUC; `workspaces` is compared by `id` instead). With no scope
set, the policy **fails closed** — zero rows visible, writes rejected. The
migration also creates a `NOLOGIN verto_tenant` group role with grants on the
tenant tables, so a restricted runtime login role (`GRANT verto_tenant TO
verto_app`) can run fully scoped. The RLS GUC helpers live in
`db/query/rls.sql` (infrastructure, not domain SQL) and
`store.WithWorkspaceScope(ctx, db, workspaceID, fn)` opens a transaction, sets
the scope and runs the callback through it — a policy violation aborts the
whole transaction, which is why each expected-failing write in
`TestRLSWorkspaceIsolation` runs in its own scoped transaction.

The central keeps running in **owner mode** today (the owner role/superuser
bypasses RLS), so existing behavior is unchanged; the follow-up path is to run
per-request work inside `WithWorkspaceScope` with a `verto_tenant`-derived
login. `TestRLSWorkspaceIsolation` proves the isolation itself: against a real
Postgres it creates a login role granted `verto_tenant`, seeds two workspaces
with rows, scopes a connection to workspace A and asserts it can read/write
workspace A's rows, cannot insert/update into workspace B (`row-level security`
WITH CHECK violations), and that cross-workspace deletes and selects match zero
rows.

### Runtime env.js for NEXT_PUBLIC_* variables

Next.js-style client variables are **runtime, not build-time**: keys starting
with `NEXT_PUBLIC_` are written to a generated `env.js`
(`window.__ENV = Object.freeze({...});`, JSON-escaped, keys sorted) and carried
to the cluster in the `verto-runtime-env` ConfigMap, injected into every deploy
job next to `verto-managed-secret.yaml`. A recipe mounts the ConfigMap at the
app's public directory and the app layout loads `/env.js` before the bundle;
the environment variables panel marks these keys with a `runtime` badge.
Changing a `NEXT_PUBLIC_*` value — or rolling back — is a redeploy of the
ConfigMap, never a rebuild of the image, and non-public keys never leak into
the file (`TestEnvVarsFlowEndToEnd` asserts the ConfigMap content, the badge
and the absence of non-public keys; `TestRuntimeEnvManifest`/`TestRuntimeEnvJS`
cover the generation).

## Code layout

```
cmd/verto/          binary: serve | agent | migrate
internal/
  config/           configuration via environment
  deploy/           queue: token, recipe (file://), service (claim SKIP LOCKED), job
  store/            code generated by sqlc (db/query/*.sql → internal/store)
  api/              chi: POST /api/deploy, GET /api/deploy/{id}, agent poll/events, migrate
  provision/        managed per-environment provisioning (Postgres role/db, Redis ACL user, Garage/S3 bucket+key) + runtime env.js ConfigMap
  integrations/     per-environment Cloudflare Access apps/policies + GlitchTip projects/DSN
  metrics/          VictoriaMetrics / Prometheus query_range client + sparkline
  auth/             GitHub OAuth flow, org allow list, signed session/state cookies
  web/              templ UI: layout, workspaces, apps, environments (health/domains/access/integrations/variables/secrets/metrics/removal/pods/browsers), workspace Health dependency map, clusters, deploy, shared services
  agentrpc/         agent command types + central queue/result helpers
  browser/          built-in PostgreSQL SQL console, Redis key/value and S3 object browsers
  agent/            long-poll + kubectl apply/set image/rollout + dry-run
db/
  schema.sql        canonical schema (read by sqlc)
  migrations/       goose (embedded in the binary, runs at boot)
  query/            sqlc queries
examples/dev/       example recipe + manifests (dev)
examples/k3d/       example recipe for the k3d demo (public image)
scripts/            demo.sh (integration test) + demo-k3d.sh (two real clusters)
docs/               design + UI mock
```

## Doctrine

- **Zero raw SQL in Go**: every query goes through `sqlc` (`db/query/*.sql` → `sqlc generate`). Migrations via `goose`.
- **Plain kubectl, no Helm**: the recipe is raw YAML manifests.
- **Agent outbound only**: no inbound port on the cluster.
- **Server-rendered UI (templ)**, no Node/WASM, fetch-in-time polling.

## Next phases

Phases 0–21 are implemented (the original roadmap plus environment variables,
domains + Ingress, environment removal with data teardown, secrets inventory,
agent RPC health/logs/clusters, built-in browsers + shared services,
dependency map + tenant Health tab, expandable per-metric charts,
row-level security per workspace, runtime env.js for `NEXT_PUBLIC_*`,
GitHub-driven onboarding with realms/repositories, the domains registry with
strict pre-registered drop-downs + workspace default-domain switcher, and
deploying straight from the Kubernetes manifests folder). The documented next
step is the Cloudflare DNS SaaS automation. GitHub Actions CI runs
fmt/vet/generated-drift/tests on every push and PR; changes land through
reviewed pull requests.
