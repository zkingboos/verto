# Editing SealedSecrets via GitHub Pull Request

From an environment page, operators can update or add a key in a Bitnami
`SealedSecret` and have Verto open a GitHub pull request. Verto never edits a
cluster `Secret` directly and never pushes to a repository's default branch.

## How it works with any repository layout

Repositories do not need a standard file layout:

1. **Read live state** — the cluster agent reads the namespace's
   `sealedsecrets.bitnami.com` objects (excluding `verto-managed` and anything
   labeled `app.kubernetes.io/managed-by: verto`) and, when sealing, fetches the
   controller's public certificate via the Kubernetes API server service proxy
   (`/api/v1/namespaces/<ns>/services/http:<name>:<port>/proxy/v1/cert.pem`).
2. **Locate exact ciphertext** — for an existing key, Verto searches the
   allowlisted repositories' tarballs at HEAD for the exact live ciphertext and
   replaces **only that string**. Plain YAML, multi-document manifests,
   Kustomize, JSON, Helm/Jinja templates, and values files all work with
   formatting preserved.
   - If the ciphertext is not found (repo out of sync or encrypted at build
     time), Verto refuses with a clear reason.
   - If it appears multiple times, every selected occurrence is updated and
     listed in the PR body.
3. **Add a new key** — Verto looks for files containing other keys of the same
   `SealedSecret`, inserts the new key only when it can do so safely (anchored
   on an existing key or clean YAML), or lets the operator pick a file path. If
   safe insertion is impossible, Verto displays the sealed ciphertext for manual
   copy/paste.
4. **Conflict detection** — before opening the PR, Verto re-reads each file at
   HEAD and passes its git blob SHA to the GitHub Contents API. If a file
   changed in the meantime, the request fails instead of overwriting concurrent
   changes.
5. **Post-merge tracking & restart** — Verto records only the SHA-256 of the
   new ciphertext. After the PR merges, refreshing its status checks GitHub and
   compares the live `SealedSecret` key's ciphertext hash, reports the
   controller's `Synced` condition and generation, and offers a one-click
   rollout restart for workloads consuming that Secret.

## Security model (why sealing happens in the browser)

Plaintext values **never** leave the operator's browser:

- The browser encrypts the value using WebCrypto (`RSA-OAEP` with `SHA-256` and
  the controller's scope label + `AES-256-GCM`), matching `kubeseal`'s wire
  format and scope annotations:
  - `strict` (default): label `<namespace>/<name>`
  - `namespace-wide` (`sealedsecrets.bitnami.com/namespace-wide: "true"`): label `<namespace>`
  - `cluster-wide` (`sealedsecrets.bitnami.com/cluster-wide: "true"`): empty label
- Verto's server only receives the resulting ciphertext, validates its format
  against the controller's RSA public key, commits it to a new branch
  (`verto/sealedsecret-...`), and stores only its SHA-256 hash in PostgreSQL.
- Plaintext is never stored in the database, command queue, logs, audit trail,
  or git.

Because WebCrypto requires a secure context, open Verto over HTTPS (or
`localhost`) to seal values in the browser.

## Required GitHub App permissions

In addition to repository read access used for recipes, opening SealedSecret
PRs requires the GitHub App to have:

- **Contents: Read and write** (to create a branch and commit updated files)
- **Pull requests: Read and write** (to open the PR and check merge status)

Install the app on the repositories you allowlist per environment. If a
repository lacks write permission, Verto returns a clear error naming these
two permissions.

## RBAC and audit trail

| Action | Required permission |
| --- | --- |
| View live SealedSecrets and PR status | `project:env_vars_read` |
| Search repos, open SealedSecret PRs | `project:sealed_secrets_edit` |
| Add/remove allowlisted repositories | `project:update` |
| Restart workloads consuming a Secret | `project:pods_restart` |

Every mutation is recorded in the audit log (`sealed_secret.repo_add`,
`sealed_secret.repo_delete`, `sealed_secret.plan`, `sealed_secret.pr_open`,
`sealed_secret.workloads_restart`) with non-secret metadata only (secret name,
key name, repo, scope, files, PR URL).

## Agent configuration & Kubernetes RBAC

Configure the controller Service if it differs from the upstream default:

- `VERTO_SEALED_SECRETS_NAMESPACE` (default: `kube-system`)
- `VERTO_SEALED_SECRETS_CONTROLLER` (default: `sealed-secrets-controller`)

The Verto agent's ClusterRole needs:

- `sealedsecrets` in API group `bitnami.com`: `get`, `list`
- `services/proxy` in core API group `""`: `get` (to read `/v1/cert.pem`; no access to controller private key Secrets is needed)
- `deployments`, `statefulsets`, `daemonsets` in API group `apps`: `get`, `list`, `patch` (for optional rollout restart)
