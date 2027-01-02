<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/verto-mark-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/logo/verto-mark.svg" />
    <img alt="Verto" src="docs/logo/verto-mark.svg" width="72" height="72" />
  </picture>
</p>

# Verto

[![CI](https://github.com/zkingboos/verto/actions/workflows/ci.yml/badge.svg)](https://github.com/zkingboos/verto/actions/workflows/ci.yml)

Lightweight deploy tool, ArgoCD-style but much smaller, centered on GitHub. One Go binary with two roles: **`verto serve`** (the central, outside the clusters) and **`verto agent`** (one per cluster, outbound-only). The app's CI builds + pushes the image and makes a `POST` to the central; the target cluster's agent claims the job and applies the manifests via kubectl.

> **Status:** Phases 0–23 implemented — history and current state live in
> [`docs/STATUS.md`](docs/STATUS.md) and the [roadmap issue](https://github.com/zkingboos/verto/issues/27);
> changes land through reviewed pull requests. Full design in
> [`docs/superpowers/specs/2026-12-30-verto-design.md`](docs/superpowers/specs/2026-12-30-verto-design.md).

## How a deploy runs

```
GitHub Actions (build + test + push image)
        │  POST /api/deploy  (GitHub OIDC token, or static deploy token)
        ▼
┌─────────────────────────────┐
│  CENTRAL (verto serve)      │──► Postgres (queue, workspaces, apps, events)
│  chi+sqlc+goose+Inertia UI  │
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

## Configuration

All configuration is environment variables on the process (central or agent),
grouped by feature in [`.env.example`](.env.example) with commented defaults —
use it as the deploy checklist. Nothing is required to boot: GitHub sign-in is
set up in the browser on first access, and unset variables disable the matching
feature (each provisioner, each integration) and the UI says so.

## Run the local demo

Prerequisites: Docker, Go 1.26+ (`sqlc`/`goose` in `~/go/bin` optional, only to regenerate code); [Bun](https://bun.sh) 1.3+ only to rebuild the frontend (`cd frontend && bun install && bun run build`) (the built assets are committed and embedded in the binary). The k3d demo additionally needs `k3d` and `kubectl`.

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
4. App → **Deploy tokens** → add an **OIDC trust rule** for the app's GitHub
   repository (keyless, recommended — see [GitHub Action](#github-action-uses-zkingboosverto)),
   and/or generate a **static token** (scoped to one environment or all) — the
   plain value is **shown exactly once**; only its hash is stored.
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
  (`*.a.example.com`) after pointing its DNS record — manual or Cloudflare
  (`provider` field, ready for future automation) — at the ingress. A domain
  is **not bound to a cluster**: the same registered domain can be used by
  workspaces in any cluster, and the automatic hostname carries the cluster
  (`<project>-<environment>-<cluster>.<domain>`) so hosts stay unique across
  clusters. Workspace creation validates server-side: the cluster must have
  an agent and the domain must be registered.

`TestOnboardingFlowEndToEnd` covers the registry round-trip (add/remove via
the UI, drop-down options on the workspace form), both rejections
(unregistered domain, agent-less cluster) and the same domain being accepted
for a second cluster.

**Workspace default domain.** The root registry holds the **default domains
pool**. Each workspace picks one as its default (the automatic
`<project>-<environment>-<cluster>.<domain>` hostnames); inside the workspace
the **Default domain** card can switch it to any other registry domain — the
new host is picked up on the next deploy. Projects are
the grouping level inside workspaces (`Workspaces → projects → environments`),
and one project environment covers the whole stack (multiple pods) from the
recipe manifests.

### Cloudflare DNS SaaS (planned)

Not implemented yet — the `provider` column (`manual` / `cloudflare`) in the
domains registry is the hook. Plan, so external projects can
migrate their DNS flow onto Verto:

- **OAuth2 with Cloudflare**: authorization-code flow against
  `https://dash.cloudflare.com/oauth2/auth` + `https://dash.cloudflare.com/oauth2/token`
  (scopes `zone:read zone:edit`), the same session-cookie pattern as the
  GitHub login. The operator's token lets Verto list their zones and find the
  zone that matches each registered domain.
- **Automatic wildcard records**: registering `*.a.example.com` would
  create/patch the wildcard record (A/CNAME) pointing at the cluster's ingress
  IP through the Cloudflare API, and remove it when the registry entry is
  deleted — the "add domain" flow stays exactly the same in the UI, only the
  DNS step becomes automatic.
- **Fallback semantics**: workspaces without their own default domain fall
  back to the registry's defaults, so a new workspace is reachable as soon as
  its record exists.

### Managed provisioning

Configure the admin endpoints once on the central (empty = provisioner
disabled) — the variables and their defaults are in [`.env.example`](.env.example)
under **managed provisioning**.

When an environment is created, the central provisions (idempotently):

- **Postgres**: database + login role named `<workspace>_<app>_<env>`;
- **Redis**: ACL user scoped to the `<name>:*` key and channel prefix, without
  admin/destructive commands (see below);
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

**Redis isolation: ACL users, key prefix by default.** Each environment gets
its own Redis ACL user (`<workspace>_<app>_<env>`, password) scoped to its key
prefix `~<name>:*` and connects to database 0. Verto deliberately does **not**
use plain Redis logical databases (`SELECT 0`…`15`) as the tenancy boundary,
because on Redis (any version) and Valkey before 9.1:

- logical databases have no users or permissions of their own — any
  authenticated client can `SELECT` any index and read/write another tenant's
  keys;
- there are only 16 of them by default;
- cluster mode only supports database 0 (both Redis Cluster and Valkey
  cluster), so a database-per-tenant scheme cannot move to a cluster;
- the ACL key pattern is enforced server-side on every keyed command and works
  identically in standalone and cluster mode. This is key-level isolation on a
  shared instance (keys must stay under the `<name>:` prefix), not a separate
  server.

What an environment's Redis user can and cannot do (enforced by the ACL,
proved against a real server by `TestRedisAppUserCannotEscapeOrWipe`):

- **Scoped**: keys `~<name>:*` and pub/sub channels `&<name>:*`. Reading or
  writing another environment's keys, or publishing/subscribing on its
  channels, returns `NOPERM`. Lua scripts run under the same permissions.
- **Removed**: the admin and destructive surface, `-@admin -@dangerous`.
  That is `ACL SETUSER/DELUSER/...` (an app cannot widen its own pattern),
  `FLUSHALL`, `FLUSHDB`, `SWAPDB`, `CONFIG`, `DEBUG`, `SHUTDOWN`, `SAVE`,
  `REPLICAOF`, `MODULE`, `MIGRATE`, `RESTORE`, `MONITOR`, `SLOWLOG`, `KEYS`,
  `SORT`, `CLIENT LIST/KILL/PAUSE/TRACKING`; plus server-global `FUNCTION *`,
  `SCRIPT FLUSH/KILL/DEBUG`, `RANDOMKEY` and `PUBSUB CHANNELS/NUMPAT`.
- **Kept**: everything BullMQ, Sidekiq, ioredis and Django clients use:
  `INFO` (ioredis' ready check, BullMQ's version check), `CLIENT SETNAME`/
  `SETINFO`, `SELECT`, `HELLO`, `SCAN`, streams, blocking pops, transactions,
  `EVAL`/`EVALSHA`, `SUBSCRIBE` on the environment's own channels.
- **Not hidden**: `SCAN` and `PUBSUB NUMSUB` are not filtered by ACL patterns
  on Redis or Valkey, so an app can list the *names* of other environments'
  keys (never read their values) and count subscribers on a channel name it
  guesses. They cannot be denied without breaking Sidekiq and django-redis.
  Use a separate server per tenant if key names are sensitive.
- **Not prevented**: resource exhaustion (memory, a Lua script that never
  returns) by a tenant on a shared instance.

#### Opt-in: one logical database per environment (Valkey 9.1+)

Valkey 9.1 added database-level ACLs (`ACL SETUSER ... db=<id>`, documented at
<https://valkey.io/topics/acl/>), which removes the objections above for
servers that have it. With it, an environment's user is bound to one logical
database: keys are **not prefixed**, and every command outside that database
(`SELECT`, `MOVE`, `COPY ... DB`, `SWAPDB`, `FLUSHALL`, Lua `redis.call`
included) is refused; `SCAN` and `DBSIZE` only ever see the environment's own
database. Proved against a real Valkey 9.1 by
`TestValkeyDatabaseIsolation` and `TestRedisDatabaseIsolationLifecycle`.

- **Enable it** per service provider (*Isolation for new environments* on the
  Redis provider in **Services**, stored as `config.redis_isolation`) or for the
  central admin Redis with `VERTO_REDIS_ISOLATION=database`. It applies to
  environments created afterwards. `REDIS_URL` for these ends in `/<database>`
  (a client that does not `SELECT` lands in database 0 and is refused).
- **Unsupported servers are refused, never downgraded.** Before writing a user
  Verto probes the server with a real `db=` rule and, after writing, logs in as
  the user and checks that `SELECT` on another database is denied. Valkey 9.0
  and older, and every Redis, fail with an error naming the requirement; no
  resource row and no user are created. Likewise for a `default` user without a
  password (the binding would be meaningless) and for a database that already
  holds keys.
- **Indexes** `1 … databases-1` are allocated lowest-free per server and stored
  per environment (`managed_resources.redis_db`, unique per server). Database 0
  stays with prefix-mode environments, whose users are pinned to `db=0` on a
  server that hosts database-mode environments, so they cannot write into
  someone's index. The server's `databases` setting is the ceiling (default 16);
  at the limit provisioning fails with "no free logical database" and leaves
  nothing behind; raise `databases` in the server configuration. An index found
  non-empty is skipped, not reused. Deleting an environment flushes its database
  so the index is handed out clean.
- **Existing environments stay in prefix mode** whatever the setting, until
  someone switches them on the environment page (*Provisioned data*, requires
  `project:update`):
  - *To database*: **no data is moved.** The environment gets a new, empty
    database, and its user loses access to database 0. The keys it wrote under
    its prefix stay in database 0, unreachable to it. Running pods lose Redis
    access immediately and need a redeploy to pick up the new `REDIS_URL`.
  - *Back to prefix* (additionally requires `project:delete`): the user is
    rewritten with prefix rules, then **every key in its database is deleted**
    (`FLUSHDB`) so the index can be reused. The old prefixed keys in database 0
    become reachable again.
  The page shows this text and requires ticking a confirmation; the server
  rejects a switch without it.
- **Channels stay name-prefixed.** Pub/sub channels are server-wide in Redis and
  Valkey, not per database, so an app using `PUBLISH`/`SUBSCRIBE` must name
  channels `<environment-name>:...` (the user is confined to `&<name>:*`).
- **Still visible in both modes**: `PUBSUB NUMSUB` on a guessed channel name and
  `INFO keyspace` (per-database key counts).
- `CLIENT TRACKING` is denied in both modes. On Valkey 9.1.5 a `BCAST`
  subscriber receives invalidation pushes for keys written in databases its ACL
  forbids, a live feed of other tenants' key names (reproduced in
  `TestValkeyDatabaseIsolation`). Apps that use client-side caching must turn
  it off.
- The bundled `docker-compose.yml` and `examples/in-cluster-services/redis.yaml`
  now run Valkey 9.1 (`valkey/valkey:9.1-alpine`); key-prefix mode, the default,
  works on Redis 7+ and Valkey 7.2+.

These rules are applied when an environment is created **and re-applied** to
every already-provisioned user when central starts (then hourly, retried with
backoff while an in-cluster agent is offline), through whichever path created
the user: the central admin Redis, an external service provider, or the
in-cluster agent. Users created by an older Verto with `+@all` are replaced in
place (`ACL SETUSER ... reset ...` is atomic; open connections keep working
under the narrower rules). Agents must run the same Verto version as central
for in-cluster users to get the new rules. Requires Redis 7.0+ or Valkey 7.2+;
older servers fail provisioning loudly rather than leaving `+@all`.

**The admin connection must be password-protected, and Verto refuses
otherwise.** ACLs only isolate anything if the server's `default` user is
locked: with the stock passwordless default, an app can connect without
credentials (or `AUTH default x`) and is the admin. So before writing any user
(new environment, reconcile, or the in-cluster agent) Verto checks that an
unauthenticated client is turned away, and if not it fails with an error that
says how to fix it, *without touching anything*: no user is created, users that
already exist are left exactly as they are (not re-applied, not removed), and
removing environments keeps working. Fix it by setting a password on the server
(`redis-server --requirepass <password>`, or `ACL SETUSER default on
>password`) and putting it in the admin URL
(`VERTO_REDIS_ADMIN_URL=redis://:<password>@host:6379`, or the provider's admin
URL). The bundled `docker-compose.yml` and the in-cluster example already set
one. Until fixed, environment creation logs the error and records no Redis
resource, and the hourly reconcile logs it for every affected environment.

Prove it locally with `./scripts/demo-provision.sh` (docker compose Postgres +
Redis + Garage v2), or see `TestProvisionedDeployInjectsSecret`, which
provisions against real testcontainers Postgres/Redis (and a fake Garage),
verifies the role and ACL user actually authenticate (and that the ACL user
cannot write outside its prefix), then claims a deploy and asserts the job
carries the Secret with resolved connection strings. `TestS3ProvisioningAgainstRealGarage`
boots a real single-node Garage container and checks the bucket, scoped
read/write key and credential repair end to end.

### Control-plane backups

**Backups** (`/settings/backups`, super admins only) stores scheduled logical backups of Verto's own state
(workspaces, apps, environments, variables, credentials, users, settings,
deploy history) in any S3-compatible bucket. No `pg_dump`, WAL archiving or
sidecar is involved: the central reads every table in one repeatable-read
transaction and writes one file. The databases *of your apps* are not included.

- **Sign-in first**: without sign-in (`VERTO_AUTH_MODE=open`, or an older
  instance that never ran the setup) everyone who reaches Verto is an
  administrator, so backups stay locked until it is configured.
- **Target**: an existing external `s3` service provider with an access key, or
  dedicated endpoint/region/bucket/keys. Any replica may run the schedule; a
  Postgres advisory lock keeps it to one run per interval, and a failed run is
  retried after 15 minutes. Backups beyond the retention count are deleted from
  S3 (only objects recorded in the history, never anything else in the bucket).
  Private addresses work, for a self-hosted Garage or MinIO. Link-local and cloud
  metadata addresses are blocked, and redirects are not followed.
- **Deduplication**: a scheduled run uploads nothing when the content is the
  same as the newest stored backup, and the history shows it as `skipped`. The
  comparison hashes the plaintext rows, so it also works with encryption, and
  ignores the agents' last check-in and sign-in times. Skipped runs do not count
  towards retention, which always keeps the newest backup. A changed setting, an
  object missing from the bucket or "Backup now" always uploads.
- **Format**: `.verto.tar.gz` is a regular tarball with one PostgreSQL `COPY`
  text file per table and a manifest with the schema version and SHA-256 sums.
  With a passphrase it is sealed with AES-256-GCM (Argon2id key) as
  `.verto.tar.gz.enc`. **Backups hold every credential Verto stores**: enable
  encryption, and keep the passphrase somewhere other than Verto.
- **Restore** (from S3 or by upload) verifies the whole file first and then
  replaces everything in one transaction, so a bad file changes nothing. A
  backup from a newer schema is refused, and so is one without an active super
  admin, which would leave nobody able to manage the instance. Deploys that were in flight come back
  as `failed` instead of running again. The backup settings and history belong
  to the instance and are neither stored in a backup nor changed by a restore.
  The same goes for the audit log and redeemed access tickets. The setup token
  is never stored in a backup, and a restore discards it.
- **Disaster recovery**: on an empty instance enter the setup token at
  `/onboarding` and choose "Restore from backup", before signing in. Then sign
  in with an account from the backup. The upload answers `403` once an
  administrator, user, workspace or agent exists. If the GitHub OAuth app of the
  old instance came from environment variables, set them here too: they are not
  in the backup.

Uploads are limited to 50 MiB (`VERTO_BACKUP_MAX_UPLOAD_MB`). When a migration
adds a table, list it in `internal/backup/tables.go`;
`TestEveryTableIsClassified` fails until you do.

### Recipes via the GitHub Contents API

By default (dev) recipes are read from disk (`VERTO_RECIPE_ROOT`, `file://`).
In production configure the GitHub App instead — the central reads
`deploy.yaml` and the manifest directory from the app repo at the deployed
commit (`ref=<sha>`), with no clone and no disk, caching contents and
revalidating with `If-None-Match` (304 = no re-download):

The source is configured with the **recipes from GitHub** variables in
[`.env.example`](.env.example) (GitHub App with ephemeral installation tokens,
or a static token as a dev alternative; an API URL override covers tests and
GitHub Enterprise).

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
any workflow deploys with one step — build + push + POST, nothing else.
The action authenticates to `POST /api/deploy` with a **GitHub Actions OIDC
token** when no `token:` input is given, and with a **static deploy token**
when one is.

**Zero-config keyless authentication via GitHub Actions OIDC (recommended):**
bind each environment to its Git branch (e.g. `staging` -> `staging`, `prod` ->
`main`) and optional image template (e.g.
`registry.acme.example.com/acme/api:{{sha}}`), add an OIDC trust rule under
**Verto UI → project → Deploy tokens** (repository e.g. `acme/api`), set
`VERTO_PUBLIC_URL` (or `VERTO_OIDC_AUDIENCE`) on the central, and grant
`id-token: write` in your workflow. One input — no static secrets, no branch
conditionals:

```yaml
deploy:
  runs-on: ubuntu-latest
  needs: build
  permissions:
    contents: read
    id-token: write
  steps:
    - uses: zkingboos/verto@main   # pin a tag (v0.1.0+) for production
      with:
        central: https://verto.acme.example.com
```

Verto resolves the app from the verified OIDC `repository` claim, resolves the
target environment from the verified `ref` (`refs/heads/<branch>` → matching
environment `branch`), and records the verified GitHub actor and workflow run
on the deploy. It expands `{{sha}}`, `{{short_sha}}`, and `{{branch}}`
in the environment's `image_template` when `image:` is omitted (`{{branch}}`
is the bare branch name). Separate
frontend and backend repositories (`acme/web` and `acme/api`) can share the
exact same 1-input workflow snippet with zero extra config — each repo maps to
its own Verto app and branch-bound environments.

Explicit `app:`, `environment:`, and `image:` inputs remain fully supported as
overrides (100% backwards compatible):

```yaml
    - uses: zkingboos/verto@main
      with:
        central: https://verto.acme.example.com
        environment: staging       # optional override (defaults to branch binding)
        # app: api                 # optional: only needed if multiple apps trust the same repo
        # image: registry.acme.example.com/acme/api:${{ github.sha }}
```

**Static deploy token (fallback):** OIDC only works for workflows that run on
GitHub Actions and whose runner can reach a central that GitHub-issued tokens
can be verified against. The static token exists for everything else: CI
systems that are not GitHub Actions (GitLab, Jenkins, a laptop or cron job
calling `POST /api/deploy`), repositories you cannot or do not want to
write an OIDC trust rule for, and GitHub Enterprise Server setups whose OIDC
issuer the central is not configured to trust. It is a long-lived secret
(`Authorization: Bearer <token>`), so prefer OIDC whenever you can; if you use
a token, scope it to one environment and revoke it when it leaks or is no
longer needed. Generate it under **Verto UI → project → Deploy tokens**, store
it as a secret (e.g. `VERTO_TOKEN`), and pass it with `environment:` — branch
resolution is OIDC-only, so a token deploy must name its environment:

```yaml
deploy:
  runs-on: ubuntu-latest
  needs: build
  steps:
    - uses: actions/checkout@v5
    - uses: zkingboos/verto@main
      with:
        central: https://verto.acme.example.com
        token: ${{ secrets.VERTO_TOKEN }}
        environment: staging
```

By default it waits until the deploy reaches `done` (failing the step on
`failed`/`superseded` or timeout); `wait: false` fires the deploy and returns.
Outputs: `deploy-id`, `state`, `url` (central UI page) and
`environment-url` (the automatic public hostname
`<project>-<environment>-<cluster>.<base domain>`). Other inputs: `app`,
`audience`, `environment`, `image`, `sha`, `actor`, `wait`, `timeout-seconds`,
`poll-seconds` (see [`action.yml`](action.yml)).

**Who deployed.** The **Deploys** table on each environment page (and the
deploy detail page) shows who performed every deploy: the signed-in UI user, the
verified GitHub Actions identity (repository, actor and a link to the workflow
run), or the static deploy token used (short token id; its `actor` is
self-reported by the caller and marked as such). For OIDC deploys the repository, run link and
actor are taken from the verified token claims (the `actor` input is only a
fallback when the claim is empty). Run links are only shown when they are
`http(s)` URLs. The entrypoint
(`scripts/action-deploy.sh`, bash + curl only) is covered by CI
(`internal/action`) against fake centrals: success, failed state, timeout,
no-wait mode and bad token.

**Testing.** `.github/workflows/action-smoke.yml` runs the whole action
end-to-end, fully containerized: a dedicated Postgres container (port 15432),
a real central and a dry-run agent, workspace seeded through the UI forms,
deploy **through `uses: ./`** and `done` asserted in the queue database. It
runs in GitHub Actions on every push/PR touching the action, and locally in
an isolated Docker container with [act](https://github.com/nektos/act):

```bash
act -W .github/workflows/action-smoke.yml \
    -P ubuntu-latest=catthehacker/ubuntu:act-latest \
    --network host
```

`actionlint` checks the workflow statically. The job container shares the
host network, so the dedicated ports (15432/18080) keep smoke runs isolated
from everything else; a pre-step frees them from leftovers.

### Per-environment integrations

Integrations are configured **interactively** on the **Integrations** page
(`/settings/integrations`): saved values take effect immediately (no restart)
and take precedence over the bootstrap environment variables in
[`.env.example`](.env.example). Secrets are write-only (shown as
`configured`/`not set`, never echoed back); an unset integration simply
disables that card (the UI keeps working and says so).

Each integration has its own variables in [`.env.example`](.env.example)
under **per-environment integrations** (Cloudflare Access account/token +
optional identity provider ids, Sentry (GlitchTip-compatible) URL/token/org/team, VictoriaMetrics
URL); an unset group simply disables that card in the UI.

- **Cloudflare Access**: each environment's page has an **Access** card and a
  configure form (preview → confirm) to choose `public` (no protection,
  deletes the Access app), `otp` (Cloudflare one-time PIN), `github` or
  `google` (requires the matching `VERTO_CF_IDP_*` id). For protection without
  Cloudflare see [Verto Access](#verto-access-protect-an-environment-without-cloudflare). The allow list takes
  comma-separated emails and domains (`alice@example.com, @example.org`). The
  hostname is derived as `<app>-<env>-<cluster>.<workspace base domain>`
  (wildcard prefix stripped). The Cloudflare app id, AUD and policy id are stored on
  `access_policies` and reused on later changes.
- **Sentry** (GlitchTip-compatible, `VERTO_GLITCHTIP_*` variables): when an environment is created (and lazily when its page is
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
Access, Sentry/GlitchTip and VictoriaMetrics servers: environment creation provisions
the Sentry project, the UI access form/preview/confirm flow creates, updates
and deletes the Cloudflare app/policy, metrics render on the environment page,
and the claimed deploy job carries `SENTRY_DSN` and resolved
`%VERTO_SENTRY_DSN%`.

### First access: the onboarding wizard

A new instance sends every visitor to `/onboarding` until it has an
administrator:

0. **Setup token**: the server prints `SETUP REQUIRED: ... setup token: <token>`
   to its log at every start until setup is done (`kubectl logs`, `docker logs`,
   `journalctl`). Every step below needs it, the restore and the first sign-in
   included, so only someone who operates the server can claim the instance. It
   is created automatically, shared by all replicas and deleted once the
   administrator exists.
1. **Welcome**: set up a new instance, or restore a
   [backup](#control-plane-backups) into an empty one.
2. **GitHub sign-in**: public URL and OAuth app, with the callback URL to copy,
   plus an optional GitHub App for private recipe repositories.
3. **Administrator**: the first GitHub account to sign in becomes the super
   admin. The check and the write share one locked transaction, so exactly one
   account wins, also with several replicas.
4. **Access policy**: invite only (default) or self-signup.

Settings live in `central_settings`. Environment variables
([`.env.example`](.env.example)) override them, and secrets are write-only: the
page only says whether one is saved. `VERTO_AUTH_MODE` is `auto` by default;
`open` turns authentication off and is meant for local development and tests.
Instances that predate the wizard keep working: existing users become super
admins, and an instance without sign-in that already holds data stays open until
someone completes `/onboarding`.

### GitHub OAuth login for the UI

- Unauthenticated UI requests redirect to `/login`; **Sign in with GitHub**
  starts the OAuth authorization-code flow (`read:user read:org` scope) with
  a signed, single-use state cookie (10 min TTL).
- `/oauth/callback` exchanges the code, fetches `/user` and `/user/orgs`, and
  checks `VERTO_GITHUB_ALLOWED_ORGS` (when set). That list is an additional
  gate: an allowed account still needs an invitation in invite-only mode.
- Accepted users receive an HMAC-signed `verto_session` cookie (7 days,
  HttpOnly, SameSite=Lax, `Secure` behind HTTPS). Permissions and the account's
  status are read on every request, so changes apply immediately.
- State-changing UI requests from another origin are rejected, including from
  sibling subdomains.
- `/api/*`, `/healthz` and `/assets/*` stay outside the session middleware;
  the agent and deploy APIs keep using their Bearer tokens. `GET
  /api/deploy/{id}` tells anonymous callers only the state; the project's deploy
  token or a session with `project:deploys_read` gets the details.
- `TestAuthFlowEndToEnd` and `internal/api/first_access_flow_test.go` cover the
  flow against a fake GitHub server.

### Users and permissions (RBAC)

`/settings/users` invites people by GitHub username and edits their access.
Permissions come from an explicit catalog (`internal/rbac`) with four trees
below `*`: `workspace`, `project`, `cluster` and `settings`. A grant applies to
the whole instance, one workspace or one project, and a parent covers all of its
children on that scope. A frontend developer with `project:read` and
`project:pod_logs_read` on one project sees that project and its pod logs;
everything else answers 403.

- `internal/web/permissions.go` maps every UI route to the permission it needs.
  A route missing there is denied to everyone but super admins, and
  `TestEveryRouteIsDeclared` fails.
- Pages only receive the data the user may read; hiding controls in the browser
  is a convenience on top.
- Nobody can grant more than they hold, and the last active super admin cannot
  be removed or disabled.
- An invitation belongs to the GitHub account id, so a recycled username cannot
  claim it. If GitHub cannot confirm the account, no invitation is created.

#### Upgrading: review the promoted users

Migration 0017 makes **every account that ever signed in** a super admin,
because all of them had full access before. People who have since left are
included. Review the list right after the upgrade:

1. Sign in and open `/settings/users`. Promoted accounts show **Super admin**;
   a last sign-in of `—` means they have not signed in since the upgrade.
2. **Disable** whoever should have no access. It applies to their next request,
   also for sessions that are still open.
3. For everyone else who is not an administrator, choose **Remove super admin**,
   then **Edit access**. Without grants they see nothing.

To review before upgrading, list the accounts and delete the ones that should
not be promoted (they then need an invitation to come back):

```sql
SELECT github_id, login, created_at, updated_at FROM users ORDER BY created_at;
```

### Audit log

`/settings/audit` (permission `settings:audit_read`) lists every POST, PUT,
PATCH and DELETE, allowed or rejected, with actor, action, resource, status, IP
and user agent. Reads are ignored unless a handler marks them (Redis and S3
browsing are marked), and idle agent polls are skipped. Request fields are
recorded from an allowlist; any other field appears by name with its value
redacted. Query strings, cookies and other headers are never recorded.

Callers without access (anonymous, unauthorized OIDC tokens, accounts without
grants) are limited to 10 entries per minute and address and 60 in total per
replica, without their field names. Entries expire after
`VERTO_AUDIT_RETENTION_DAYS` (default 180, `0` keeps them forever); those of
callers without access after at most 30 days.

### Verto Access: protect an environment without Cloudflare

Each environment has an access mode: **Public**, **Verto Access (GitHub +
RBAC)** or **Cloudflare Access**. With Verto Access the reverse proxy asks `GET
/api/access/verify` about every request (Traefik ForwardAuth, Nginx
`auth_request`). The access form shows both snippets, filled in and ready to
copy. **Protection starts only once the proxy uses one of them.**

| Situation | Answer |
|---|---|
| public environment | 200 |
| signed in with the required permission (default `project:read`) | 200 with `X-Verto-User` |
| signed in without it, or unknown hostname | 403 |
| not signed in | 302 to the login, or 401 with `?redirect=off` |

- The proxy must send its own `X-Forwarded-Host`, `-Proto` and `-Uri`; the
  hostname has to belong to a registered environment.
- `return_to` only accepts hostnames of environments in this mode, so the login
  cannot be used as an open redirect.
- Signing in happens on the central's hostname. A single-use, one-minute, host-bound ticket
  then sets a cookie valid for that environment only (8 hours); the central's
  session never reaches a hosted app. Permissions are still checked on every
  request.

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

Every environment answers automatically on
`<app>-<env>-<cluster>.<workspace base domain>` (wildcard prefix dropped). Custom domains add a host and optional path prefix:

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
  Sentry project;
- deletes the environment row, cascading variables, domains, managed
  resources, access policy, integrations and deploy history.

Teardown steps are idempotent, so a partially failed removal can be retried
and resumes where it left off. `TestEnvironmentRemovalFlowEndToEnd` exercises
the whole flow against real Postgres/Redis and fake Garage/Cloudflare/Sentry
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

The central runs in **owner mode** (the owner role/superuser bypasses RLS) and
per-request scoping with a restricted login is not planned; the policies stay
as a schema-level defense tested in isolation. `TestRLSWorkspaceIsolation`
proves the isolation itself: against a real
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
  integrations/     per-environment Cloudflare Access apps/policies + Sentry (GlitchTip-compatible) projects/DSN
  metrics/          VictoriaMetrics / Prometheus query_range client + sparkline
  auth/             GitHub OAuth flow, org allow list, signed session/state/access cookies
  instance/         first-access state, sign-in settings (env over database), registration, first administrator
  rbac/             permission catalog, scoped grants, parent evaluation
  audit/            audit middleware and sanitizing
  access/           Verto Access: hostname resolution, return URL checks, proxy snippets
  web/              Inertia + React UI (Tailwind, built assets embedded): workspaces, apps, environments (health/domains/access/integrations/variables/secrets/metrics/removal/pods/browsers), workspace Health dependency map, clusters, deploy, shared services
  agentrpc/         agent command types + central queue/result helpers
  browser/          built-in PostgreSQL SQL console, Redis key/value and S3 object browsers
  agent/            long-poll + kubectl apply/set image/rollout + dry-run
db/
  schema.sql        canonical schema (read by sqlc)
  migrations/       goose (embedded in the binary, runs at boot)
  query/            sqlc queries
examples/dev/       example recipe + manifests (dev)
frontend/           React pages + Tailwind styles (Vite build → internal/web/dist)
examples/k3d/       example recipe for the k3d demo (public image)
examples/in-cluster-services/  example PostgreSQL + Valkey + Garage manifests for in-cluster service providers (see its README)
scripts/            demo.sh (integration test) + demo-k3d.sh (two real clusters)
docs/               design + UI mock
```

## Doctrine

- **Zero raw SQL in Go**: every query goes through `sqlc` (`db/query/*.sql` → `sqlc generate`). Migrations via `goose`.
- **Plain kubectl, no Helm**: the recipe is raw YAML manifests.
- **Agent outbound only**: no inbound port on the cluster.
- **React + Inertia + Tailwind UI**: Vite builds the client into embedded assets served by the Go binary; single binary, no Node/Bun runtime, no WASM, fetch-in-time polling.

## Next phases

Every phase of the roadmap (0–23) is implemented — the per-phase history is
in [`docs/STATUS.md`](docs/STATUS.md) and the [roadmap
issue](https://github.com/zkingboos/verto/issues/27) tracks what is open:
Cloudflare DNS SaaS via OAuth2 and tagging `v1` for the deploy action. GitHub
Actions CI runs fmt/vet/generated-drift/frontend-build-drift/tests on
every push and PR; changes land through reviewed pull requests.
