#!/usr/bin/env bash
# End-to-end demo against two real k3d clusters (no dry-run).
#
# Flow: creates k3d clusters dev-a/dev-b if missing, starts Postgres, migrates,
# seeds demo data via psql (fixtures live in this script, never in the binary),
# starts the central + one real agent per cluster (outbound long-poll, real
# kubectl), POSTs a deploy per workspace and waits for both to reach "done".
#
# Usage: ./scripts/demo-k3d.sh [--keep]
#   --keep  leave central/agents/postgres running when the demo finishes
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"

KEEP=0
[[ "${1:-}" == "--keep" ]] && KEEP=1

CENTRAL_URL="http://localhost:8080"
DB_URL="postgres://verto:verto@localhost:5432/verto?sslmode=disable"
DEPLOY_TOKEN_A="vt_demo_deploy_a"
DEPLOY_TOKEN_B="vt_demo_deploy_b"
AGENT_TOKEN_A="vt_demo_agent_a"
AGENT_TOKEN_B="vt_demo_agent_b"
IMAGE="docker.io/library/nginx"
SHA="alpine"

hash() { printf %s "$1" | sha256sum | cut -d' ' -f1; }
HT_A=$(hash "$DEPLOY_TOKEN_A"); HT_B=$(hash "$DEPLOY_TOKEN_B")
HA_A=$(hash "$AGENT_TOKEN_A");  HA_B=$(hash "$AGENT_TOKEN_B")

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do kill "$pid" 2>/dev/null || true; done
  if [[ $KEEP -eq 0 ]]; then
    docker compose stop postgres >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

echo "==> 1/6 k3d clusters"
for c in dev-a dev-b; do
  if k3d cluster list 2>/dev/null | awk '{print $1}' | grep -qx "$c"; then
    echo "    cluster $c already exists"
  else
    k3d cluster create "$c" --servers 1 --agents 0
  fi
done

echo "==> 2/6 postgres + migrations"
docker compose up -d postgres >/dev/null
for _ in $(seq 1 30); do
  if docker exec verto-postgres-1 pg_isready -U verto -d verto >/dev/null 2>&1; then break; fi
  sleep 1
done
go build -o bin/verto ./cmd/verto
VERTO_DATABASE_URL="$DB_URL" ./bin/verto migrate

echo "==> 3/6 seed demo data (psql fixtures — not in the binary)"
docker exec -i verto-postgres-1 psql -U verto -d verto -v ON_ERROR_STOP=1 >/dev/null <<SQL
INSERT INTO workspaces (name, cluster, base_domain) VALUES
  ('company-a', 'dev-a', '*.a.example.com'),
  ('company-b', 'dev-b', '*.b.example.com')
ON CONFLICT (name) DO NOTHING;
INSERT INTO apps (workspace_id, name, repo, recipe_path, image)
SELECT w.id, 'backend', 'acme/backend', 'k3d/deploy.yaml', '$IMAGE'
FROM workspaces w WHERE w.name IN ('company-a', 'company-b')
ON CONFLICT (workspace_id, name) DO NOTHING;
INSERT INTO environments (app_id, name, namespace, mode)
SELECT a.id, 'staging', w.name || '-staging', 'auto'
FROM apps a JOIN workspaces w ON w.id = a.workspace_id
WHERE a.name = 'backend'
ON CONFLICT (app_id, name) DO NOTHING;
INSERT INTO agents (cluster, agent_token_hash, version, last_seen) VALUES
  ('dev-a', '$HA_A', 'v0.1.0', now()),
  ('dev-b', '$HA_B', 'v0.1.0', now())
ON CONFLICT (cluster) DO NOTHING;
INSERT INTO deploy_tokens (app_id, token_hash, environment_id)
SELECT a.id, '$HT_A', NULL FROM apps a
JOIN workspaces w ON w.id = a.workspace_id
WHERE a.name = 'backend' AND w.name = 'company-a'
ON CONFLICT (token_hash) DO NOTHING;
INSERT INTO deploy_tokens (app_id, token_hash, environment_id)
SELECT a.id, '$HT_B', NULL FROM apps a
JOIN workspaces w ON w.id = a.workspace_id
WHERE a.name = 'backend' AND w.name = 'company-b'
ON CONFLICT (token_hash) DO NOTHING;
SQL

echo "==> 4/6 central + agents (real kubectl, no dry-run)"
VERTO_DATABASE_URL="$DB_URL" VERTO_RECIPE_ROOT=examples VERTO_AUTH_MODE=open ./bin/verto serve >bin/central.log 2>&1 &
PIDS+=($!)
VERTO_CENTRAL_URL="$CENTRAL_URL" VERTO_CLUSTER=dev-a VERTO_AGENT_TOKEN="$AGENT_TOKEN_A" \
VERTO_AGENT_KUBECTL_CONTEXT=k3d-dev-a \
./bin/verto agent >bin/agent-a.log 2>&1 &
PIDS+=($!)
VERTO_CENTRAL_URL="$CENTRAL_URL" VERTO_CLUSTER=dev-b VERTO_AGENT_TOKEN="$AGENT_TOKEN_B" \
VERTO_AGENT_KUBECTL_CONTEXT=k3d-dev-b \
./bin/verto agent >bin/agent-b.log 2>&1 &
PIDS+=($!)
for _ in $(seq 1 20); do
  if curl -sf "$CENTRAL_URL/healthz" >/dev/null 2>&1; then break; fi
  sleep 0.5
done
curl -sf "$CENTRAL_URL/healthz" >/dev/null || { echo "central failed to start"; tail -5 bin/central.log; exit 1; }

post_deploy() {
  local token="$1" env="$2"
  curl -sf -X POST "$CENTRAL_URL/api/deploy" \
    -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d "{\"env\":\"$env\",\"sha\":\"$SHA\",\"image\":\"$IMAGE\",\"actor\":\"demo-k3d\"}"
}

echo "==> 5/6 POST deploys (company-a -> dev-a, company-b -> dev-b)"
RESP_A=$(post_deploy "$DEPLOY_TOKEN_A" staging)
RESP_B=$(post_deploy "$DEPLOY_TOKEN_B" staging)
ID_A=$(printf %s "$RESP_A" | sed -n 's/.*"deploy_id":"\([^"]*\)".*/\1/p')
ID_B=$(printf %s "$RESP_B" | sed -n 's/.*"deploy_id":"\([^"]*\)".*/\1/p')
echo "    deploy A: $ID_A"
echo "    deploy B: $ID_B"

wait_done() {
  local id="$1" name="$2"
  for _ in $(seq 1 120); do
    local state
    state=$(curl -sf "$CENTRAL_URL/api/deploy/$id" | sed -n 's/.*"state":"\([^"]*\)".*/\1/p')
    if [[ "$state" == "done" || "$state" == "failed" ]]; then
      echo "    deploy $name: $state"
      [[ "$state" == "done" ]] && return 0
      curl -sf "$CENTRAL_URL/api/deploy/$id"
      return 1
    fi
    sleep 2
  done
  echo "    deploy $name: timed out"
  return 1
}
wait_done "$ID_A" A
wait_done "$ID_B" B

echo "==> 6/6 verification"
for c in dev-a dev-b; do
  echo "    cluster $c:"
  kubectl --context "k3d-$c" -n "company-${c#dev-}-staging" get deploy,po 2>/dev/null | sed 's/^/      /'
done
echo
echo "    timeline A:"
curl -sf "$CENTRAL_URL/api/deploy/$ID_A" \
  | tr '{' '\n' | grep '"stage"' | sed 's/^/      /'
echo
if [[ $KEEP -eq 1 ]]; then
  echo "Demo OK — central/agents/postgres left running (--keep). UI: $CENTRAL_URL/"
  trap - EXIT
else
  echo "Demo OK — cleaning up (use --keep to leave it running)"
fi
