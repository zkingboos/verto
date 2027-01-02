# Verto — design document

**Date:** 2026-12-30 · **Status:** under review (builder check done; 3 decisions with the owner)
**Repo:** zkingboos/verto · **Stack:** Go · **UI mock:** `docs/mock/verto-ui-mock.html`

## Intent and why

Verto is a deploy tool **lightweight, ArgoCD-style, but much smaller**, centered on GitHub. The owner currently suffers from:

1. **Network/credential ceremony per project** — every deploy needs a runner reaching the apiserver: Tailscale ACL (`tag:ci`), kubeconfig in a per-repo secret, a dedicated workflow per app. That's why deploys ended up in a monolithic infra repo.
2. **ArgoCD's weight** — ~1.5 GB+ of RAM (controller + repo-server + redis + dex + server) on k3s with no headroom, and its own model (Applications, sync waves, hooks) that would require learning a new technology just to keep deploys running.
3. **Lack of per-app separation** — deploy recipes piled up in the infra repo instead of belonging to each application.

Verto solves all three: **onboarding a new app = installing the GitHub App (once, per org) + writing a pure-kubectl `deploy.yaml`**; **an agent per cluster that connects outward** (zero inbound ports, zero ACL, zero kubeconfig in Actions); **a central outside the managed clusters** (the recovery tool must not die with the cluster it recovers).

## Goals / Non-goals / Anti-goals

**Goals (v1)**
- Onboard a new app in minutes, without a new mandatory Actions, without a kubeconfig secret, without an ACL. Maximum automation with minimum configuration.
- Real multi-cluster (cluster01–04, and new ones) with one agent per cluster.
- **Workspaces (light multi-tenant): workspace = company → bound to 1 cluster**, with its own namespace(s). Apps inside the workspace, each with N creatable environments (production, testing, …); **the UI only shows the resources of the open workspace** — no service from another namespace appears — and **shared services** (e.g. CloudNativePG, Redis) are visible and flagged as `shared`; **wildcard domain per environment** (inherited from the workspace); **URL generated automatically per deployment** — the frontend points to the backend URL's POST without triggering a backend deploy.
- First-class environments: `staging` (auto on merge) and `production` (manual, approve on the GitHub Environment) — and any others the owner creates.
- Git-native rollback: revert the PR → build → POST → redeploy. No special mechanism.
- Web panel fetch-in-time (5s polling) — apps, clusters, secrets inventory. Does not need to be 100% real-time.
- Minimal footprint: one binary (`verto serve` central / `verto agent` cluster), tens of MB of RAM.
- Deploy only with green unit tests (mandatory gate for staging).

**Non-goals (v1)**
- Manage secret **values** (kubeseal remains the home; the panel shows only inventory + commit history).
- Helm/templating of manifests — **pure kubectl, no Helm** (owner's rule).
- Continuous sync loop GitOps/ArgoCD-style (Verto is push-driven by deploy events).
- WebSocket, real-time metrics, observability dashboards.
- Fine-grained multi-tenant RBAC — GitHub OAuth login; single operator = admin (isolation per workspace is structural: own namespace + RLS in the central's database, not per-user roles).
- Cloudflare automation via API (DNS/proxy stays manual as today; optional in v2).
- Deploy from the GitHub App webhook as the main flow (stays as an option for untouchable repos; the main flow is the Actions POST).
- "Move deployment between clusters" as a dedicated feature — switching the environment's realm/cluster **is** the move; the new job applies at the destination and the owner removes the old one whenever they want.

**Anti-goals (what would make this a failure)**
- Becoming a "smaller but complete ArgoCD" (config explosion, CRDs, new controllers).
- Requiring any inbound port on the managed clusters.
- Raw SQL in Go code outside migrations/sqlc queries (the owner's doctrine).

## Constraints and closed decisions

| Decision | Value | Source |
|---|---|---|
| Language | Go, keffa-style modular architecture (domain/app/infra/api/worker), chi as router | owner ("just Go", keffa mold) + my call (chi) |
| Database / queries | `db/migrations/*.sql` (goose, embedded in the binary, `goose up` at boot with advisory lock) + `db/query/*.sql` → `sqlc generate`. **Zero raw SQL in Go** | owner ("use sqlc for the migrations") + owner's doctrine |
| UI | Server-side rendering with `templ` (or `html/template`), own CSS, zero Node/WASM, 5s polling | owner (frontend inside the backend, fetch-in-time) |
| Secrets | Stay **kubeseal/SealedSecrets in git**; Verto does not touch values; history = commits | owner |
| Production approve | **GitHub Environment** (like today in deploy.yml) — the production POST only happens inside the job, after the click | owner |
| POST authentication | Bearer token **per app**, scoped to that app+environment, revocable in the UI, in the header (never in the URL). No manual HMAC for the POST (the token already authenticates); GitHub's native HMAC `X-Hub-Signature-256` only if the webhook is used | owner (token per app) + my refinement |
| Central | **Outside the managed clusters** — small VM (central + Postgres + systemd). Stateless inside (2 instances pointing at the same Postgres scale later) | my recommendation, accepted |
| Backup | Postgres on the VM with **WAL shipping → Garage (the owner's S3) + PITR**; restore = bring up Postgres pointing at the same backup, anywhere | aligned (Garage is the owner's cdn) |
| Agent connectivity | **Outbound only** (long-poll HTTPS to the central). No inbound port in the cluster | owner's requirement |
| Central multi-replica | Active-active without election: Postgres is the truth; jobs claimed with `FOR UPDATE SKIP LOCKED`; webhook deduped by delivery ID (unique constraint) | design |
| Images | Verto never downloads an image — kubelet pulls from `registry.example.com`; agent guarantees `imagePullSecret` at bootstrap (or `registries.yaml` on k3s, alternative) | design |
| Local dev | **k3d** (k3s in Docker) approved; testcontainers with **tmpfs in RAM**; **s3mock** (not MinIO) for S3 | owner |
| Tests | Unit tests **mandatory** to pass to staging; integration with testcontainers (Postgres tmpfs, k3s module, s3mock tmpfs); Contents API tested with `httptest` | owner |
| Name | **Verto** — Latin "I transform"; no collision with Linux/k8s commands | owner |
| Cluster view | Optional module, read-only: nodes, workloads per namespace, rollouts, events. 5–15s polling | owner |
| Realms and environments | One **realm per cluster**; environment = app × realm (creatable: production, testing, …); per-realm wildcard domain; each deployment's URL generated automatically (`<deploy>.<wildcard>`) | owner (mock feedback, 2026-12-30) |
| Multi-tenant | **Workspace** (company) → bound to 1 cluster + own namespaces (`<workspace>-<environment>`); apps per workspace; UI isolated per workspace; shared services (CNPG, Redis) flagged | owner (2026-12-31) |
| Visual UI | **Cloudflare** style: dark sidebar, light content, white cards, orange accent; mobile-first (owner uses the phone) | owner (2026-12-31) |
| Health & logs | v1: health per deployment (ready pods, restarts, CPU/RAM, probes, events) + **container logs** — current **and previous**, old revisions, follow — via agent | owner (2026-12-31) |
| Workspace database/cache | v1: **loose, catalogued** as a shared service (Verto lists, monitors and injects the connection string as a secret); **1-click recipes** (CloudNativePG/Redis generated by the central) = v2 | my recommendation (brainstorming) — **pending the owner** |
| RLS | Central's Postgres with **Row-Level Security per `workspace_id`**: every query scoped; not even a filter bug leaks data from another workspace | owner's direction (2026-12-31); details with the builder |
| Agent dual-mode | The agent serves as **RPC (health/logs/exec) and operator at the same time** — when the central loses connection to the cluster, the agent keeps operating and syncs when it comes back | owner's direction (2026-12-31) — "think later", but already in the design; v2+ |
| Secrets and domains | Live **inside the app**, not at the namespace/workspace level; the workspace keeps only the base wildcard and shared services | owner (2026-12-31, mock round 2) |
| Environment = values | The recipe is **one**; between environments only the **variable values** change; promotion **only via GitHub** — the UI redirects, does not implement promote | owner (2026-12-31, mock round 2) |
| Next.js variables | **Runtime, not build-time**: env.js pattern (file generated at container boot from the pod's env, read by the bundle before the JS) — `NEXT_PUBLIC_*` leaves Actions (decentralized environment) and rollback stops requiring a rebuild | owner + pattern recommended by me |
| Managed provisioning | Per environment: **Postgres** (database + user), **Redis** (ACL user + password, prefixed keys), **Garage/S3** (bucket + scoped keys); placeholders `%VERTO_*%` resolved at deploy; **deleting the environment deletes the data** (prior backup); service admin credentials configured **once** in the central | owner ("I have to configure it internally") · phases: v1 Postgres + Redis, v2 Garage — **my recommendation, pending the owner** |
| Environments in the UI | **Each environment is its own panel** (workspace → app → environment), not a mixed column/batch; the environment panel has: overview, domains, access, variables, secrets, provisioned data, metrics, deployments and removal | owner (2026-12-31, mock round 4) |
| Domains per environment | Configured **per environment**, with **confirmation before applying** (DNS + TLS); they do not require a subdomain — custom domain per environment (e.g. staging and production on distinct domains); rules per host **and/or path** (e.g.: `/api` → backend, or `app.domain`) | owner |
| Per-environment access | Critical environments: **Cloudflare Access** (API: app + policy; GitHub/Google/OTP/passkey login via IdP); calm environments: **OTP by email** or public; Cloudflare API token configured once in the central (Integrations) | owner |
| Automatic integrations | GlitchTip/Sentry, S3 (Garage) and VictoriaMetrics are **provisioned automatically** at workspace/environment creation (with confirmation) — **no manual activation tab**; Verto configures what the project needs | owner (2026-12-31, mock round 5) |
| Domains outside GitHub | `deploy.yml` stays **with only build + push + POST**; the domain belongs to **the environment in Verto** (Ingress created/patched at apply). Wildcard generates the URL **with no configuration**; custom domain = 1 field + confirmation (manual DNS in Cloudflare today; creation via API = optional v2) | owner (question) + my answer |
| Domains registry + Cloudflare DNS SaaS (owner, 2027-01-02) | Root-level **registry of default domains** (`managed_domains`: host; the former manual/cloudflare provider label was removed in migration 0022) — workspace creation only accepts registered hosts, and each workspace picks its default from the pool (switchable inside the workspace; automatic hostnames follow it on the next deploy). A domain is **not bound to a cluster** and can be used by workspaces in any cluster; the automatic hostname carries the cluster (`<app>-<env>-<cluster>.<domain>`). Grouping: **Workspaces → projects → environments** (one environment = the whole project, multiple pods via the recipe). **Planned (documented, not implemented): Cloudflare DNS SaaS via OAuth2** (`dash.cloudflare.com/oauth2`, scopes `zone:read zone:edit`) — Verto would find the zone per registered domain, auto-create/patch the wildcard record pointing at the cluster ingress and remove it on unregister, so external projects can migrate their DNS flow to Verto | owner |
| Redis isolation | Per-environment **ACL user** with password and key prefix (`~<name>:*`), always on DB 0 — **never** logical databases. Logical DBs (`SELECT 0–15`) have no per-database users/permissions (any authenticated client can read any index), are capped at 16 in Redis and Valkey alike, and only DB 0 exists in cluster mode (Redis Cluster and Valkey cluster). ACL key patterns are enforced server-side per command in standalone and cluster mode; current v1 grants `+@all`, so excluding admin/dangerous commands (e.g. `-@admin -flushall -flushdb -swapdb`) is a pending hardening before the prefix is a hard boundary | owner (2027-01-02) |
| Single shared services | **One** Postgres, **one** Redis and **one** S3 per workspace — not a new service per pod/app; per-environment provisioning (database+user, ACL user, bucket) happens **inside the same service** | owner |
| Metrics per metric | Charts **expandable per metric** (each with its own query/config — e.g. response time per query), via VictoriaMetrics (VM's Prometheus API) | owner |
| Built-in browsers | **Browser** for PostgreSQL (SQL console), Redis (keys/values) and S3 (buckets/objects) — using the credentials already configured in the central | owner |
| Dependency map | Graph "pwa → api → PostgreSQL/Redis" via `depends_on` in the recipe **or inferred** from variables pointing to other services; viewable in the tenant | owner |
| Confirmations | **Every creation (workspace, app, environment) and every removal asks for confirmation** (summary of what will be done + confirm button); environment removal deletes provisioned data (with prior backup) | owner |

## Architecture

```
                 ┌────────────────────────────────┐
                 │            GITHUB              │
                 │  App org-wide · 1 webhook      │
                 │  Actions: build+push image     │
                 │  prod: Environment → approve   │
                 └────┬─────────────────────┬─────┘
        webhook       │                     │  POST + Bearer token
        (optional)    │                     │  (token per app)
                      ▼                     ▼
┌───────────────────────────────────────────────────────────┐
│         VM OUTSIDE THE CLUSTERS    ◄─── Cloudflare        │
│                                                           │
│   ┌───────────────────┐         ┌───────────────────┐     │
│   │  CENTRAL (Go)     │◄───────►│  POSTGRES (tool)  │     │
│   │  API + UI, 1 bin  │         │  jobs/apps/audit  │     │
│   └────────┬──────────┘         └────────┬──────────┘     │
│            │ systemd (HA v1)             │ WAL + backup   │
└────────────┼─────────────────────────────┼────────────────┘
             │                             ▼
             │                      ┌────────────┐
             │                      │   GARAGE   │  restoration
             │                      │  (your S3) │  PITR
             │                      └────────────┘
             │ long-poll outbound — zero inbound port in the cluster
             ▼
┌─────────────── CLUSTERS K3S (1..N) ───────────────────────┐
│  ┌─────────┐   ┌─────────┐           ┌─────────┐          │
│  │  AGENT  │   │  AGENT  │    ...    │  AGENT  │          │
│  └────┬────┘   └────┬────┘           └────┬────┘          │
│       │ pure kubectl (apply / set image)  │               │
│       ▼                                   │               │
│  apps staging/prod, ingress per environment              │
│  ingress ◄── Cloudflare   kubelet pulls ───┘              │
│                            └─► registry.example.com         │
└───────────────────────────────────────────────────────────┘
```

### Deploy flow (staging, automatic)

1. Push to `main` → the repo's Actions builds and pushes the image (`registry.example.com/acme/app:SHA`), with **mandatory unit tests** before it (`needs: test`).
2. Last step of the job: `curl` POST to the central with `Authorization: Bearer <app-token>` (with `--retry 5 --retry-all-errors` for short outages), payload: `{repo, env, image, sha, run_url, actor}`.
3. Central validates token→app→scope, records the job in Postgres (`202 Accepted`). **The job is only confirmed after persisting** — if the central is offline, the step fails and the run goes red for re-run (nothing is lost, it stays in the Actions history).
4. The target cluster's agent (via the environment's realm), already connected (long-poll), picks up the job and applies it: `kubectl apply -f` of the recipe's manifests + `set image` + `rollout status`.
5. Agent reports stages back (pulled → applying → rollout 1/2 → healthy); central persists; UI shows via polling.
6. Rollback = revert the PR → build → POST → redeploy. Nothing special.

### Production flow

Same flow, but the POST happens inside a job marked `environment: production` — that is, **only after the approve on GitHub** (owner's decision). The central has no approval logic in v1.

### How deploy works in practice (what you configure)

**You write 3 things in the app repo:**

1. **`deploy.yaml`** (at the root or in `deploy/`) — the recipe:
   ```yaml
   app: backend
   image: registry.example.com/acme/backend
   manifests: deploy/          # directory with pure kubectl YAMLs
   environments:
     staging:
       workspace: company-a
       mode: auto
     production:
       workspace: company-a
       mode: manual
   ```

2. **`deploy/`** — pure kubectl manifests (Deployment, Service, etc.). No Helm, no templates. Minimal example:
   ```yaml
   # deploy/deployment.yaml
   apiVersion: apps/v1
   kind: Deployment
   metadata:
     name: api
   spec:
     replicas: 2
     template:
       spec:
         containers:
         - name: api
           image: registry.example.com/acme/backend:latest  # Verto replaces with the SHA
           ports:
           - containerPort: 8080
   ---
   # deploy/service.yaml
   apiVersion: v1
   kind: Service
   metadata:
     name: api
   spec:
     selector:
       app: api
     ports:
     - port: 80
       targetPort: 8080
   ```

3. **`.github/workflows/deploy.yml`** — the workflow that builds, tests, pushes the image and POSTs to Verto:
   ```yaml
   name: deploy
   on:
     push:
       branches: [main]
   jobs:
     test:
       runs-on: ubuntu-latest
       steps:
       - uses: actions/checkout@v4
       - run: go test ./...
     build-and-deploy:
       needs: test
       runs-on: ubuntu-latest
       steps:
       - uses: actions/checkout@v4
       - run: docker build -t registry.example.com/acme/backend:${{ github.sha }} .
       - run: docker push registry.example.com/acme/backend:${{ github.sha }}
       - run: |
           curl -X POST https://verto.example.com/api/deploy \
             -H "Authorization: Bearer ${{ secrets.VERTO_TOKEN }}" \
             -d '{"env":"staging","image":"registry.example.com/acme/backend:${{ github.sha }}","sha":"${{ github.sha }}"}'
   ```

**Verto does the rest automatically:**

- Reads the `deploy.yaml` via Contents API (no clone, no disk)
- Applies the manifests from the `deploy/` directory to the right cluster
- Replaces the `:latest` image with the commit SHA
- Creates/patches the Ingress with the generated wildcard URL (or the custom domain you configured)
- Injects the environment variables (`%VERTO_DATABASE%` → real connection string, etc.)
- Provisions database, Redis and bucket automatically (if the app declares a dependency)
- Reports progress back (build → webhook → queue → agent → rollout → healthy)

**What you do NOT need to configure:**

- Ingress (Verto creates it automatically with the wildcard URL)
- Database/Redis/S3 secrets (Verto provisions and injects them)
- DNS (you create the record in Cloudflare once; the wildcard URL works without config)
- kubeconfig in Actions (the agent connects outward, zero inbound ports)
- Per-deploy network ACL (the agent is already connected)

**Onboarding a new app (step by step):**

1. Create the workspace in the UI (name, cluster, wildcard)
2. Create the app in the UI (name, repo, recipe path)
3. Write the `deploy.yaml` and the manifests in the repo
4. Write the GitHub Actions `deploy.yml`
5. Generate the token in the UI and configure it as a repo secret (`VERTO_TOKEN`)
6. Push → the workflow builds, tests, pushes the image and POSTs
7. Verto applies it to the cluster and shows the progress in the UI

**Promotion between environments:** only via GitHub — you do the merge/release and the workflow POSTs to the right environment. Verto does not implement "promote"; it just applies whatever the POST sends.

### Recovery with an offline server (3 layers)

- **Central offline at POST time:** curl fails → re-run the workflow (stays in the history). Short retry built into curl.
- **Job accepted, agent offline:** job stays `pending` in Postgres; agent reconnects with backoff and drains the queue. Idempotent apply (set image) — re-running does not break.
- **Central down for hours:** clusters keep running what is already live; when it comes back, the queue is drained. GitHub's webhook (if used) is redelivered by GitHub; dedupe by delivery ID covers re-sends.

### GitHub App

- Installed **once per org** with "All repositories" — covers new repos automatically; there is a single webhook per installation (org-wide). During the migration, a second installation on the personal account to read recipes from the infra repo.
- Permissions: `contents:read` (read `deploy.yaml` via the **Contents API** — no clone, no disk; ETag/`If-None-Match` for cheap 304s), optional webhooks.
- Authentication to the GitHub API via **ephemeral installation tokens** (no stored PATs).
- Human login: **GitHub OAuth** (same App); any user of the org = admin (single operator in v1).

### Recipe (`deploy.yaml`) — pure kubectl, no Helm

Small file in the app repo (configurable path: `repo + path`, default `<repo>/deploy.yaml` at the root). Verto reads it via Contents API at deploy time and applies it. Concepts: **app → N environments → each environment = realm + namespace + mode (auto/manual)**; each deployment listed in the manifests automatically gets the URL `<deploy>.<realm-wildcard>` (Ingress created/patched by Verto).

Sketch (the exact format is left to the builder, but the minimum is):

```yaml
app: backend
repo: acme/backend      # where deploy.yaml lives (default: the repo itself)
image: registry.example.com/acme/backend
manifests: deploy/                        # directory with pure kubectl YAMLs
environments:
  staging:
    workspace: company-a                  # workspace = cluster01 + wildcard *.acme.example.com
    namespace: company-a-staging          # default: <workspace>-<environment>
    mode: auto                            # deploy on POST
  production:
    workspace: company-a
    namespace: company-a-production
    mode: manual                          # POST only after approve on GitHub
```

During the migration, the recipe can point to the infra repo (repo+path configurable) and each app migrates to its own repo at whatever pace the owner wants. The infra repo goes back to being only cluster infrastructure (base ingress, monitoring, CNPG).

## Data model (sketch — details with the builder)

- `workspaces` (name, cluster, base domain wildcard) — the isolation unit; default namespace derived (`<workspace>-<environment>`)
- `apps` (workspace_id, name, repo, recipe path, base image)
- `environments` (app_id, name, workspace_id, namespace, mode) — creatable by the owner
- `shared_services` (workspace_id, type: database/cache/…, source: `loose` | `recipe`, status) — CNPG, Redis etc., visible only in the workspace
- **RLS** on every table scoped by `workspace_id` — the central never crosses workspaces, not even by a filter bug
- `deploy_tokens` (app_id, token hash, scope, created/revoked)
- `deploys` (app_id, env, sha, image, state: pending→claimed→running→done/failed, run_url, actor, timestamps) — queue with `FOR UPDATE SKIP LOCKED`
- `deploy_events` (deploy_id, stage, detail, ts) — feeds the UI timeline
- `agents` (cluster/realm, version, last_seen, retained queue)
- `deployments` + `pods` (**live** inventory per environment, read from the cluster via the agent — feeds Health, deployment/pod panels and logs; the live state is the source of truth, the recipe is the intent)
- `env_values` (environment_id, key, value) — the recipe is one; the environment is the set of values
- `managed_resources` (environment_id, type: pg_db/redis_user/s3_bucket, ref, secret_ref) — resources created by Verto per environment; tearing down the environment removes them (with a prior backup)
- `integrations` (workspace_id, type: victoria_metrics/glitchtip/cloudflare_access, config) — provisioned automatically at creation (no manual activation)
- `access_policies` (environment_id, provider: cf_access/otp/public, policy_id, idp) — per-environment protection via Cloudflare Access API
- `dependencies` (app/environment, depends_on) — `depends_on` in the recipe or inferred from variables; feeds the dependency map
- `webhook_deliveries` (unique delivery_id — dedupe)
- `audit_log` (configuration changes; sensitive reads when they exist)
- `users` (GitHub id, login)

## Security

- Bearer token **per app**, mapped server-side: only changes that app/environment's deploy; revocable in the UI; stored as the repo's Actions secret at onboard.
- Token **per cluster/realm** for the agent (long-poll + status); the agent only acts in its own cluster (in-cluster kubeconfig, ServiceAccount with RBAC: read-only cluster-wide for the clusters view + write restricted to the recipes' namespaces).
- Central exposed via Cloudflare (proxy + TLS) behind GitHub login; the agent API on a separate route authenticated by token.
- Secrets: never pass through Verto. Panel = inventory + commit link; "reveal" of a value read from the cluster is explicitly out of scope for v1.
- **Exception — managed provisioning:** credentials that Verto itself generates (database user/password, Redis ACL, Garage keys) are created by the central, stored in the central's Postgres (RLS per workspace) and injected as a **native Secret** in the environment's namespace — they do not go through kubeseal because they are not authorized by a human. SealedSecrets remain the home of the app's real secrets.
- **Redis multi-tenancy:** one Redis **ACL user** per environment (password + `~<name>:*` key prefix, DB 0), not logical databases: DB indexes (`SELECT 0–15`) are client-chosen with no per-index auth (any user reads any index), the 16-DB cap is identical in Redis and Valkey, and cluster mode supports only DB 0. ACL prefix rules are checked by the server on every keyed command and work in both standalone and cluster mode. This isolates keys, not servers, and v1 grants `+@all` — which includes admin/dangerous commands (`ACL SETUSER`, `FLUSHALL`, `CONFIG`) — so excluding them (`-@admin -flushall -flushdb -swapdb`) is required to make the prefix a hard boundary.
- No kubeconfig in an Actions secret, no per-deploy network ACL — the design eliminates the whole class of problem.
- **User access (critical environments):** Cloudflare Zero Trust **Access** via API (token configured once in the central) — Verto creates the Access app and the policies per environment; login via IdP **GitHub/Google** (Cloudflare's own OAuth), **OTP by email** or passkey; calm environments can use OTP or be public. Without Access: no new ports — Cloudflare is already in front of everything.
- **Metrics:** VictoriaMetrics is compatible with the **Prometheus HTTP API** (`/api/v1/query_range`, PromQL) — Verto queries it directly, with no Prometheus in the middle (Grafana also connects).
- **Errors:** GlitchTip (Sentry protocol compatible) — DSN injected per environment via env; opt-in per workspace.
- **Confirmations:** every creation (workspace/app/environment/domain) and every removal (environment and its data) requires explicit confirmation in the UI before applying.
- **Built-in browsers** (PostgreSQL, Redis, S3) use the credentials already configured in the central; in PostgreSQL, the browser uses the environment's user (not the superuser) — writes only where the policy allows.

## UI (mock: `docs/mock/verto-ui-mock.html`)

**Cloudflare** style (owner's choice): dark sidebar, light content, white cards, orange accent; mobile-first. Server-rendered (templ), 5s polling, zero WebSocket. **Everything per tenant — secrets, domains, health and logs have no global overview; they only exist inside the open workspace.** Navigation:

1. **Global (sidebar):** Workspaces · Clusters (agents + add new operator) · Login (GitHub OAuth).
2. **Workspace (tenant tabs):** **Apps** (minimal cards — only name and number of environments; **no information before the click**) · **Health** (dependency map + tenant deployments + events) · **Shared** (one Postgres, one Redis, one S3 per workspace — each opens its own panel). **No integrations tab** — GlitchTip, S3 and VictoriaMetrics are provisioned automatically at creation.
3. **App (own panel, opens on click):** list of **environments** (each opens its own panel) + environment creation **with confirmation** (summary: cluster, namespaces, provisioned data).
4. **Environment (own panel):** overview (SHA, URL, live deploy timeline, **promotion only via GitHub** — redirects); **domains** (1 field + confirmation; automatic wildcard, custom optional); **access** (Cloudflare Access GitHub/Google | OTP by email | public); **variables** (values for this environment; `%VERTO_*%` resolved; `NEXT_PUBLIC_*` runtime via env.js); **secrets**; **provisioned data** (database, Redis, bucket — removed together); **metrics with a chart per metric** (VictoriaMetrics/PromQL — e.g. response time per query); clickable deployments; **removal with confirmation** (deletes data, prior backup).
5. **Deployment (own configuration):** image, replicas/strategy, resources, ports, probes, injected secrets, URL; clickable pods; old revisions with logs.
6. **Pod (own panel):** node/ip/age/restarts/resources, **container logs (current and previous/crash, live follow)** and events — all via agent (RPC).
7. **Shared service (own panel):** configuration + metrics + per-environment provisioning (database+user / ACL user / bucket) + **built-in browser** (PostgreSQL: SQL console; Redis: keys and values; S3: buckets and objects).

## Tests (mandatory gate)

- **Unit: always**, gate for staging — the deploy job only runs with a green `needs: test`; Verto's own CI too.
- **Integration (testcontainers, everything with tmpfs in RAM):**
  - `modules/postgres` (tmpfs) — migrations, sqlc queries, job contention `SKIP LOCKED`;
  - `modules/k3s` — a real agent: apply, set image, rollout, status (fallback: long-lived k3d if the module gets heavy);
  - **s3mock** (tmpfs, Adobe — the owner's choice instead of MinIO) — S3 WAL/backup path;
  - `httptest.Server` — Contents API client (including ETag/304).
- **Local dev (phases):**
  - Phase 0: `docker compose` (Postgres) + `go run` central/agent on the host + k3d `dev` cluster + `simulate-deploy.sh` (curl with Bearer). Pluggable `RecipeSource`: `file://` in dev, Contents API in prod.
  - Phase 1: generated images, agent inside **two** k3d clusters (`dev-a`, `dev-b`), central on the host — proves outbound, long-poll, queue and multi-cluster.
  - Phase 2: real GitHub App + cloudflared tunnel (public webhook without exposing a port).
  - Production: small VM (central + Postgres + systemd) outside the clusters; agents on cluster01–04.

## Builder check resolutions (2026-12-30)

Context correction: **there is no ArgoCD installed today** (the hardware can't handle it) — there is nothing to remove; the current flow is pure Actions. No dual-running: each app's `deploy.yml` is rewritten at onboard (build + test + POST), once.

- **Per-environment concurrency:** FIFO queue per (app, environment). A new POST marks previous pending jobs of the same pair as `superseded`; a running rollout finishes before the next apply.
- **Secrets inventory:** source = **cluster** (agent reads names + keys, read-only — always faithful to what is live). Commit link when the recipe knows repo/path (Commits API by path); otherwise, the resource's timestamp.
- **Clusters view:** included in v1. Agent with **read-only cluster-wide** RBAC (get/list of nodes, pods, deployments, events) + write restricted to the recipes' namespaces.
- **Bootstrap:** installing the agent = 1 command with a token issued in the UI; `registry.example.com` credential provided at cluster registration (imagePullSecret created by the agent, or manual `registries.yaml`); missing recipe namespace/SA are created by the agent.
- **GitHub App:** created in Phase 2 by the owner (needs org admin); private key `.pem` on the VM (file 600, outside git); installations: the client's org + personal account (recipes from the infra repo during the migration).
- **Deploy paths through the UI (proposal — awaiting the owner):** rollback/retry = redeploy of a SHA that **already ran** in that environment (image already exists in the registry; no re-approve); a new SHA in production = **only** via POST after approve in the GitHub Environment.
- **Central VM/host/bucket in production:** owner's decision, does not block Phases 0–2 (Phase 0/1 is local k3d).

## What's left for the builder to decide

- Exact package names/structure (`cmd/central`, `cmd/agent`, `internal/...`), Go version, long-poll timeouts, the final format of `deploy.yaml` (a superset of the sketch above) and how the recipe renders/patches Deployment+Service+Ingress.
- Exact signature of the API routes (deploy, agent poll/status, auth, admin), goose migration #1, dev docker compose layout.
- Details of the agent's RBAC/ServiceAccount and the `imagePullSecret` bootstrap.

## Owner decisions log (chronological order)

1. Secrets stay kubeseal/git — history for free via commits.
2. The real pain is the GitHub↔cluster ceremony + lack of hardware for ArgoCD + apps piled up in the infra repo.
3. Pointable recipe (`repo + path`), not hardcoded.
4. No Helm — pure kubectl manifests.
5. Deploy via **Actions POST** (with a per-app token, in the header) as the main flow; webhook as an option.
6. Production approve stays in GitHub (Environment).
7. Read repos via Contents API (no clone/disk).
8. Database: Postgres on a VM **outside the clusters** + WAL→Garage with PITR (not CNPG, not external SaaS).
9. Images: kubelet pulls from `registry.example.com`; Verto only guarantees authentication (imagePullSecret/registries.yaml).
10. Go + sqlc (goose migrations) — the owner's doctrine; chi + templ were my call.
11. Local first: k3d (k3s in Docker) approved; testcontainers with tmpfs; **s3mock** instead of MinIO; unit tests mandatory for staging.
12. Name: **Verto** (after 7 rejected rounds — learned rules: no dictionary words that collide with Linux/k8s commands, no mythology, no functional PT; a unique name that becomes a brand).
13. UI mock approved as a visual reference (served via Tailscale during the design).
14. Mock feedback (2026-12-30): realms per cluster, customizable environments (testing, …), per-realm domain wildcard with automatic URL per deployment, GitHub login screen; "static mock" banner and explanatory notes removed (ponytail).
15. Builder check: 8 questions — 5 resolved in the document (my call), 2 with the owner (deploy paths through the UI; v1 pilot) and 1 that can wait for the production phase (central VM/host/bucket).
16. Mock feedback (2026-12-31): hierarchy **Workspace → apps → environments** (workspace bound to 1 cluster, own namespaces, UI does not show services from other namespaces), **shared services** (CloudNativePG, Redis) visible and flagged, Clusters tab with **"add new operator"**, **Cloudflare-style** visual, **Health** and **Logs** tabs (current and previous container, old revisions).
17. Directions recorded (2026-12-31): agent **dual-mode RPC + operator** (survives a connection drop with the cluster) and **RLS per workspace** in the central's Postgres — "think later", but already in the design. Workspaces' database/Redis: I recommend v1 **loose-catalogued** and 1-click recipes in v2 (**awaiting the owner**).
18. Mock feedback (2026-12-31, round 2): app **shows no information before the click** — the application's own panel; **secrets, domains and health only exist inside the tenant** (no global overview); **each service/pod opens its own configuration panel** (deployment: applied recipe; pod: info + current/previous logs; shared service: config + pods).
19. Mock feedback (2026-12-31, round 3): secrets and domains **inside the app** (not in the namespace); **environment = variable values** (single recipe) with promotion **only via GitHub** (UI redirects); Next.js variables at **runtime** (out of Actions, rollback without rebuild); **managed provisioning** per environment — Postgres (database+user), Redis (ACL user), Garage (bucket+keys) — with `%VERTO_DATABASE%` resolved at deploy, teardown deleting the data and service admin credentials configured once in the central.
20. Mock feedback (2026-12-31, round 4): **per-environment access** (Cloudflare Access for critical ones — API + IdP GitHub/Google/OTP; OTP or public for calm ones); **environments as own panels** (not mixed); **per-environment domains with confirmation** (custom, not just subdomain — staging and production on distinct domains; host/path rules, e.g.: `/api` → backend); **environment removal deletes data with confirmation** (same for Redis/S3); **dependency map** (pwa → api → PG/Redis, via `depends_on` or inferred); **metrics via VictoriaMetrics** (VM's Prometheus API — PromQL); **GlitchTip/Sentry** (DSN per environment); **opt-in integrations** (nothing active by default — Verto configures what the project needs); **confirmation on every creation** (workspace/app/environment).
21. Mock feedback (2026-12-31, round 5): integrations (GlitchTip, S3, VictoriaMetrics) are **automatic** — no activation tab; **the domain lives outside GitHub** (in the Verto environment; the workflow only build+push+POST), configured with 1 field + confirmation; **a single shared service per workspace** (PG, Redis, S3 — not one per pod); **metrics with an expandable chart per metric** (e.g. response time per query); **built-in browsers** for PostgreSQL (SQL console), Redis (keys) and S3 (objects).

22. Redis multi-tenancy (2027-01-02): per-environment **ACL user with key prefix** (`~<name>:*`, DB 0) — logical databases (0–15, same limit in Valkey; DB 0 only in cluster mode; no per-database auth) do not isolate tenants and are not used. Documented in the Security section and README's Managed provisioning.
