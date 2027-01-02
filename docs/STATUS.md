# Verto — status & history

The living status lives here (and in the [roadmap issue](https://github.com/zkingboos/verto/issues/27)),
not in the README. This file is updated whenever a phase lands.

## Current state (Phases 0–23 + extras)

The central→queue→agent→apply flow is proven against **two real k3d clusters**;
onboarding happens entirely through the UI (GitHub login). Highlights:

- **Managed provisioning**: real Postgres database+role, Redis ACL user and
  Garage S3 bucket with a scoped key per environment (credentials injected as
  the native `verto-managed` Secret, `%VERTO_*%` placeholders resolved in
  recipes), with removal + full data teardown.
- **Recipes**: read straight from the app repo via the GitHub Contents API
  (GitHub App ephemeral tokens, ETag/304 caching) or from disk; the recipe
  path is a **plain Kubernetes manifests folder** (`deploy/`, `k8s/`) or a
  `deploy.yaml` recipe file.
- **Per-environment**: Cloudflare Access protection, GlitchTip project (DSN
  injected), VictoriaMetrics panel with expandable per-metric charts,
  variables (with runtime `env.js` for `NEXT_PUBLIC_*`), secrets inventory,
  custom domains + generated/patched Ingress, typed-confirmation removal.
- **Agent RPC**: environment health, container logs (current/previous/follow),
  live cluster secret names/keys, read-only cluster snapshots.
- **UI**: GitHub OAuth login (optional org allow list), GitHub-driven
  onboarding (realms + repositories from the operator's account), built-in
  browsers (PostgreSQL/Redis/S3) with per-environment scoped credentials,
  workspace Health tab with dependency map, projects grouping
  (`Workspaces → projects → environments`, one environment = the whole stack).
- **Domains**: root registry of default domains (`manual`/`cloudflare`
  provider), shared across clusters (not bound to one), strict pre-registered
  drop-downs on workspace creation (server-side validated), per-workspace
  default-domain switcher; automatic hostnames are
  `<app>-<env>-<cluster>.<base domain>`.
- **Database**: row-level security per workspace (denormalized `workspace_id`,
  fail-closed policies, proven by `TestRLSWorkspaceIsolation` against a real
  restricted role); the central runs in owner mode today.
- **Backups**: scheduled logical control-plane backups to S3-compatible storage
  (retention, optional AES-256-GCM), atomic restore from S3 or by upload, super
  admins only, plus a restore from onboarding on an empty instance.
- **UI stack**: React 19 + Inertia (`oullin/inertia-go`) + Tailwind CSS v4 with shadcn/ui components, built with Vite (via Bun) into committed assets embedded in the single Go binary (no Node/Bun at runtime).
- **CI/CD**: GitHub Actions (fmt/vet/sqlc drift/frontend build drift/tests) on every push/PR;
  the repo doubles as the reusable action `uses: zkingboos/verto` for
  one-step deploys from any workflow.

## Phase history

| Phase | Title | Commit |
|---|---|---|
| 0 | Skeleton: central (chi+sqlc+goose), outbound agent, SKIP LOCKED queue | `d4097c7` |
| 1 | templ UI + full English conversion | `b09eaca` |
| 2 | Real apply on two k3d clusters | `70798ab` |
| 3 | Onboarding through the UI | `8dabeba` |
| 4 | Managed per-environment provisioning (Postgres, Redis) | `f40848e` |
| 5 | Managed S3/Garage provisioning (bucket + scoped key) | `2eff71b` |
| 6 | Recipes via the GitHub Contents API | `df9aca3` |
| 7 | Per-environment integrations (Cloudflare Access, GlitchTip, VictoriaMetrics) | `276b46b` |
| 8 | GitHub OAuth login for the UI | `8333279` |
| 9 | Per-environment variables in the `verto-managed` Secret | `e56121d` |
| 10 | Per-environment domains + generated Ingress | `2b0ff69` |
| 11 | Environment removal with full data teardown | `6a73751` |
| 12 | Secrets inventory from recipe manifests | `90a8797` |
| 13 | Agent RPC: health, logs, live secrets, cluster snapshot | `0a42c70` |
| 14 | Built-in browsers (PostgreSQL/Redis/S3) + shared services | `712a288` |
| 15 | Dependency map + workspace Health tab | `0bd5b09` |
| 16 | Expandable per-metric charts with range selector | `40b0db9` |
| 17 | Row-level security per workspace | `a2567d6` |
| 18 | Runtime env.js for `NEXT_PUBLIC_*` variables | `b937d04` |
| 19 | GitHub-driven onboarding (realms + repositories) | `a1b1293` |
| 20 | Domains registry + strict pre-registered drop-downs | `e046d2c` |
| 21 | Projects grouping + workspace default-domain switcher + Cloudflare DNS SaaS plan | `4532f7e` |
| 22 | React + Inertia + Tailwind UI with committed Vite build embedded in the binary | `e541892` |
| 23 | shadcn/ui component redesign of the React UI | PR #45 |
| 24 | RBAC, first-access onboarding, audit log and Verto Access (ForwardAuth) | this PR |
| — | `deploy/` → `examples/` rename | `2a61078` |
| — | Deploy straight from the Kubernetes manifests folder | `f0f27ac` |
| — | Reusable GitHub Action (`uses: zkingboos/verto`) | `39a0378` (PR #2) |

## Next steps

- **Cloudflare DNS SaaS via OAuth2** — documented plan (see README
  "Cloudflare DNS SaaS (planned)"); `managed_domains.provider` is the hook.
- **Tag `v1`** for the GitHub Action once validated, then pin
  `uses: zkingboos/verto@v1` in production workflows.
