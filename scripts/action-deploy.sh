#!/usr/bin/env bash
# Verto composite action entrypoint (uses: zkingboos/verto): POSTs the deploy
# to the central and, by default, polls until the deploy reaches done.
#
# Inputs arrive as environment variables (see action.yml). Outputs are written
# to $GITHUB_OUTPUT when present (deploy-id, state, url). The only tools
# required are bash, curl and coreutils — GitHub-hosted runners have them.
set -euo pipefail

central="${VERTO_CENTRAL:?central is required}"
token="${VERTO_TOKEN:?token is required}"
env_name="${VERTO_ENVIRONMENT:?environment is required}"
image="${VERTO_IMAGE:-}" # empty = the manifests' own image wins
sha="${VERTO_SHA:-}"
actor="${VERTO_ACTOR:-action}"
wait="${VERTO_WAIT:-true}"
timeout="${VERTO_TIMEOUT_SECONDS:-900}"
poll="${VERTO_POLL_SECONDS:-5}"

central="${central%/}"

json_escape() { printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'; }

payload=$(printf '{"env":"%s","sha":"%s","image":"%s","actor":"%s"}' \
  "$(json_escape "$env_name")" "$(json_escape "$sha")" \
  "$(json_escape "$image")" "$(json_escape "$actor")")

if ! resp=$(curl -fsS -X POST "$central/api/deploy" \
  -H "Authorization: Bearer $token" \
  -H "Content-Type: application/json" \
  -d "$payload"); then
  echo "::error::Verto: POST $central/api/deploy failed (bad token, unknown environment or central unreachable)"
  exit 1
fi

deploy_id=$(printf '%s' "$resp" | sed -n 's/.*"deploy_id":"\([^"]*\)".*/\1/p')
if [ -z "$deploy_id" ]; then
  echo "::error::Verto: deploy response without deploy_id: $resp"
  exit 1
fi

environment_url=$(printf '%s' "$resp" | sed -n 's/.*"environment_url":"\([^"]*\)".*/\1/p')

write_outputs() {
  local state="$1"
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    {
      echo "deploy-id=$deploy_id"
      echo "state=$state"
      echo "url=$central/deploys/$deploy_id"
      echo "environment-url=$environment_url"
    } >> "$GITHUB_OUTPUT"
  fi
}

if [ "$wait" != "true" ]; then
  echo "Verto: deploy $deploy_id accepted (not waiting) — ${environment_url:-no automatic hostname}"
  write_outputs "pending"
  exit 0
fi

deadline=$(( $(date +%s) + timeout ))
state=""
while :; do
  state_resp=$(curl -fsS "$central/api/deploy/$deploy_id" 2>/dev/null || true)
  state=$(printf '%s' "$state_resp" | sed -n 's/.*"state":"\([^"]*\)".*/\1/p')
  case "$state" in
    done)
      echo "Verto: deploy $deploy_id done — ${environment_url:-no automatic hostname}"
      write_outputs "$state"
      exit 0
      ;;
    failed|superseded)
      echo "::error::Verto: deploy $deploy_id reached state $state"
      write_outputs "$state"
      exit 1
      ;;
  esac
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "::error::Verto: timed out after ${timeout}s waiting for deploy $deploy_id (last state: ${state:-unknown})"
    write_outputs "${state:-unknown}"
    exit 1
  fi
  sleep "$poll"
done
