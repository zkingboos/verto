#!/usr/bin/env bash
# Simula o POST que o GitHub Actions faria após build+push da imagem.
# Uso: VERTO_DEPLOY_TOKEN=<token do seed> ./scripts/simulate-deploy.sh [ambiente] [sha]
set -euo pipefail

CENTRAL="${VERTO_CENTRAL_URL:-http://localhost:8080}"
TOKEN="${VERTO_DEPLOY_TOKEN:?exporte VERTO_DEPLOY_TOKEN (saída do verto seed)}"
ENV="${1:-staging}"
SHA="${2:-dev$(date +%s)}"
IMAGE="${VERTO_IMAGE:-registry.example.com/acme/backend}"

echo "POST $CENTRAL/api/deploy  env=$ENV sha=$SHA"
curl -sf -X POST "$CENTRAL/api/deploy" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"env\":\"$ENV\",\"sha\":\"$SHA\",\"image\":\"$IMAGE\",\"actor\":\"simulate-deploy.sh\"}"
echo
