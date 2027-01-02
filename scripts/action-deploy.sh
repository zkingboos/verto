#!/usr/bin/env bash
# Verto composite action entrypoint (uses: zkingboos/verto): POSTs the deploy
# to the central and, by default, polls until the deploy reaches done.
#
# Inputs arrive as environment variables (see action.yml). Outputs are written
# to $GITHUB_OUTPUT when present (deploy-id, state, url). The only tools
# required are bash, curl and coreutils — GitHub-hosted runners have them.
set -euo pipefail

central="${VERTO_CENTRAL:?central is required}"
token="${VERTO_TOKEN:-}"
app_name="${VERTO_APP:-}"
oidc_audience="${VERTO_OIDC_AUDIENCE:-}"
env_name="${VERTO_ENVIRONMENT:-}"
image="${VERTO_IMAGE:-}" # empty = environment image_template or manifests' own image wins
sha="${VERTO_SHA:-}"
actor="${VERTO_ACTOR:-action}"
wait="${VERTO_WAIT:-true}"
timeout="${VERTO_TIMEOUT_SECONDS:-900}"
poll="${VERTO_POLL_SECONDS:-5}"

central="${central%/}"

if [ -z "$token" ]; then
  if [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; then
    echo "::error::Verto: neither token input nor GitHub Actions OIDC environment is available. Either pass 'token' or grant 'permissions: { id-token: write }' to the job."
    exit 1
  fi
  aud="${oidc_audience:-$central}"
  aud="${aud%/}"
  if ! oidc_resp=$(curl -fsS --get \
    --data-urlencode "audience=$aud" \
    -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
    "$ACTIONS_ID_TOKEN_REQUEST_URL"); then
    echo "::error::Verto: failed to request GitHub Actions OIDC token (ensure permissions: id-token: write)"
    exit 1
  fi
  token=$(printf '%s' "$oidc_resp" | sed -n 's/.*"value"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
  if [ -z "$token" ]; then
    echo "::error::Verto: GitHub Actions OIDC response did not contain a token value"
    exit 1
  fi
fi

json_escape() { printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'; }

payload_parts=()
if [ -n "$app_name" ]; then
  payload_parts+=("$(printf '"app":"%s"' "$(json_escape "$app_name")")")
fi
if [ -n "$env_name" ]; then
  payload_parts+=("$(printf '"env":"%s"' "$(json_escape "$env_name")")")
fi
payload_parts+=("$(printf '"sha":"%s"' "$(json_escape "$sha")")")
payload_parts+=("$(printf '"image":"%s"' "$(json_escape "$image")")")
payload_parts+=("$(printf '"actor":"%s"' "$(json_escape "$actor")")")
# Link the deploy to its workflow run (shown on the environment's deploy list).
if [ -n "${GITHUB_SERVER_URL:-}" ] && [ -n "${GITHUB_REPOSITORY:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ]; then
  run_url="$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
  payload_parts+=("$(printf '"run_url":"%s"' "$(json_escape "$run_url")")")
fi
IFS=,
payload="{${payload_parts[*]}}"
unset IFS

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
