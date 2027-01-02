#!/usr/bin/env bash
# Managed-provisioning demo: boots Postgres + Redis + Garage (docker compose),
# starts the central with the admin endpoints configured, then creates a
# workspace/app/environment through the UI forms. The environment gets a real
# Postgres database+role, a Redis ACL user and a Garage S3 bucket with a scoped
# key, and the next deploy would carry the verto-managed Secret with the
# connection strings and S3 credentials.
#
# Usage: ./scripts/demo-provision.sh [--keep]
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"

KEEP=0
[[ "${1:-}" == "--keep" ]] && KEEP=1

CENTRAL_URL="http://localhost:8080"
DB_URL="postgres://verto:verto@localhost:5432/verto?sslmode=disable"

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do kill "$pid" 2>/dev/null || true; done
  if [[ $KEEP -eq 0 ]]; then
    docker compose stop postgres redis garage >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

echo "==> 1/4 postgres + redis + garage"
docker compose up -d postgres redis garage >/dev/null
for _ in $(seq 1 30); do
  if docker exec verto-postgres-1 pg_isready -U verto -d verto >/dev/null 2>&1 && \
     docker exec verto-redis-1 valkey-cli -a verto --no-auth-warning ping >/dev/null 2>&1 && \
     curl -sf http://localhost:3903/health >/dev/null 2>&1; then break; fi
  sleep 1
done
curl -sf http://localhost:3903/health >/dev/null || { echo "garage failed"; docker compose logs garage | tail -5; exit 1; }

echo "==> 2/4 migrate + build"
go build -o bin/verto ./cmd/verto
VERTO_DATABASE_URL="$DB_URL" ./bin/verto migrate

echo "==> 3/4 central with provisioning enabled"
VERTO_DATABASE_URL="$DB_URL" \
VERTO_RECIPE_ROOT=examples \
VERTO_PG_ADMIN_DSN="$DB_URL" \
VERTO_REDIS_ADMIN_URL="redis://:verto@localhost:6379" \
VERTO_GARAGE_ADMIN_URL="http://localhost:3903" \
VERTO_GARAGE_ADMIN_TOKEN="verto-garage-admin" \
VERTO_S3_ENDPOINT="http://localhost:3900" \
VERTO_S3_REGION="garage" \
VERTO_AUTH_MODE=open \
./bin/verto serve >bin/central.log 2>&1 &
PIDS+=($!)
for _ in $(seq 1 20); do
  if curl -sf "$CENTRAL_URL/healthz" >/dev/null 2>&1; then break; fi
  sleep 0.5
done
curl -sf "$CENTRAL_URL/healthz" >/dev/null || { echo "central failed"; tail -5 bin/central.log; exit 1; }

echo "==> 4/4 onboard through the UI forms"
post() { curl -sf -X POST "$CENTRAL_URL$1" "${@:2}" -o /dev/null -w "%{http_code}"; }
echo "    workspace:  $(post /workspaces -d 'name=demo-co&cluster=dev-a&base_domain=*.demo.example.com')"
echo "    app:        $(post /workspaces/demo-co/apps -d 'name=backend&repo=acme/backend&recipe_path=deploy.yaml&image=registry.example.com/acme/backend')"
echo "    environment: $(post /workspaces/demo-co/apps/backend/environments -d 'name=staging&mode=auto&namespace=')"

echo
echo "    provisioned data on the environment page:"
curl -s "$CENTRAL_URL/workspaces/demo-co/apps/backend/environments/staging" \
  | grep -A 6 'Provisioned data' | grep -oE '<td>[a-z0-9]+</td>|<code>[a-z_0-9-]+</code>' | sed 's/^/      /' | head -12

echo
echo "    the generated credentials in the central database:"
docker exec verto-postgres-1 psql -U verto -d verto -tA \
  -c "SELECT kind || ' ' || name || ' @ ' || ref FROM managed_resources ORDER BY kind" | sed 's/^/      /'

if [[ $KEEP -eq 1 ]]; then
  echo
  echo "Demo OK — left running (--keep). UI: $CENTRAL_URL/"
  trap - EXIT
else
  echo
  echo "Demo OK — cleaning up (use --keep to leave it running)"
fi
