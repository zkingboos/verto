# Verto

[![CI](https://github.com/zkingboos/verto/actions/workflows/ci.yml/badge.svg)](https://github.com/zkingboos/verto/actions/workflows/ci.yml)

Lightweight deploy tool, ArgoCD-style but much smaller, centered on GitHub. One Go binary with two roles: **`verto serve`** (the central, outside the clusters) and **`verto agent`** (one per cluster, outbound-only). The app's CI builds + pushes the image and makes a `POST` to the central; the target cluster's agent claims the job and applies the manifests via kubectl.

> **Status: Phase 6 (recipe via GitHub Contents API).** The central→queue→agent→apply flow is proven against **two real k3d clusters**, onboarding happens entirely through the UI, **managed provisioning** creates a real Postgres database+role, a Redis ACL user and a Garage S3 bucket with a scoped key per environment (credentials injected as the native `verto-managed` Secret, `%VERTO_*%` placeholders resolved in recipes), and recipes/manifests can be read straight from the app repo via the **GitHub Contents API** (GitHub App ephemeral tokens, ETag/304 caching). Cloudflare Access, metrics, GlitchTip and GitHub login come in the next phases. Full design in [`docs/superpowers/specs/2026-12-30-verto-design.md`](docs/superpowers/specs/2026-12-30-verto-design.md).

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

1. **Workspaces** → ＋ Add workspace (name, cluster, wildcard domain) — with a
   confirmation step.
2. Inside the workspace → ＋ Add app (name, repo, recipe path, image).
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

## Code layout

```
cmd/verto/          binary: serve | agent | migrate
internal/
  config/           configuration via environment
  deploy/           queue: token, recipe (file://), service (claim SKIP LOCKED), job
  store/            code generated by sqlc (db/query/*.sql → internal/store)
  api/              chi: POST /api/deploy, GET /api/deploy/{id}, agent poll/events, migrate
  provision/        managed per-environment provisioning (Postgres role/db, Redis ACL user, Garage/S3 bucket+key)
  web/              templ UI: layout, workspaces, apps, environments, clusters, deploys
  agent/            long-poll + kubectl apply/set image/rollout + dry-run
db/
  schema.sql        canonical schema (read by sqlc)
  migrations/       goose (embedded in the binary, runs at boot)
  query/            sqlc queries
deploy/example/     example recipe + manifests (dev)
deploy/example-k3d/ example recipe for the k3d demo (public image)
scripts/            demo.sh (integration test) + demo-k3d.sh (two real clusters)
docs/               design + UI mock
```

## Doctrine

- **Zero raw SQL in Go**: every query goes through `sqlc` (`db/query/*.sql` → `sqlc generate`). Migrations via `goose`.
- **Plain kubectl, no Helm**: the recipe is raw YAML manifests.
- **Agent outbound only**: no inbound port on the cluster.
- **Server-rendered UI (templ)**, no Node/WASM, fetch-in-time polling.

## Next phases (already in the design)

1. Cloudflare Access per environment, metrics (VictoriaMetrics), GlitchTip.
2. GitHub OAuth login for the UI (today it has no auth — put it behind Cloudflare Access first).
3. Broader integration tests (testcontainers) — end-to-end flow, onboarding, provisioning and real-Garage S3 tests already exist; GitHub Actions CI runs fmt/vet/generated-drift/tests on every push and PR.
