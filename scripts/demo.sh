#!/usr/bin/env bash
# Demo end-to-end local (Fase 0): postgres + migrate + seed + central + agent(dry-run)
# + deploy simulado, mostrando a timeline até "done".
# ATENÇÃO: começa com `docker compose down -v` (banco de demo limpo a cada run).
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"
BIN="${BIN:-/tmp/opencode/verto}"
OUT="${OUT:-/tmp/opencode}"
mkdir -p "$OUT"

echo "==> [1/6] postgres (limpo)"
docker compose down -v >/dev/null 2>&1 || true
docker compose up -d postgres >/dev/null
for i in $(seq 1 30); do
  docker compose exec -T postgres pg_isready -U verto -d verto >/dev/null 2>&1 && { echo "    pronto"; break; }
  sleep 1
done

echo "==> [2/6] build"
go build -o "$BIN" ./cmd/verto

echo "==> [3/6] migrate + seed"
"$BIN" migrate >/dev/null
"$BIN" seed | tee "$OUT/verto-seed.out"

DEPLOY_TOKEN=$(grep '^VERTO_DEPLOY_TOKEN=' "$OUT/verto-seed.out" | cut -d= -f2)
AGENT_TOKEN=$(grep '^VERTO_AGENT_TOKEN=' "$OUT/verto-seed.out" | cut -d= -f2)

echo "==> [4/6] central + agent (dry-run)"
VERTO_RECIPE_ROOT=deploy/example "$BIN" serve >"$OUT/central.log" 2>&1 &
CENTRAL_PID=$!
sleep 2
VERTO_AGENT_TOKEN="$AGENT_TOKEN" VERTO_AGENT_DRY_RUN=true VERTO_CLUSTER=cluster01 VERTO_CENTRAL_URL=http://localhost:8080 \
  "$BIN" agent >"$OUT/agent.log" 2>&1 &
AGENT_PID=$!
trap 'kill "$CENTRAL_PID" "$AGENT_PID" 2>/dev/null || true' EXIT
sleep 2

echo "==> [5/6] deploy simulado (o POST que o Actions faria)"
RESP=$(VERTO_DEPLOY_TOKEN="$DEPLOY_TOKEN" ./scripts/simulate-deploy.sh staging "demo-$(date +%s)")
echo "    $RESP"
DEPLOY_ID=$(echo "$RESP" | sed -n 's/.*"deploy_id":"\([^"]*\)".*/\1/p')

echo "==> [6/6] aguardando agent + mostrando timeline"
sleep 7
echo
echo "--- GET /api/deploy/$DEPLOY_ID ---"
curl -s "http://localhost:8080/api/deploy/$DEPLOY_ID"
echo
echo "--- agent.log ---"
cat "$OUT/agent.log"
echo
echo "demo concluído (central/agent encerrados pelo trap)."
