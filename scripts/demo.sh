#!/usr/bin/env bash
# Demo end-to-end (Fase 0): roda o teste de integração TestDeployFlowEndToEnd.
# Ele sobe um Postgres descartável (testcontainers), faz o seed (fixture DENTRO
# do teste — o binário não carrega dado de exemplo), sobe a central + um agent
# real (dry-run) e atravessa o deploy até "done", mostrando a timeline.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"

echo "==> teste de integração (fluxo completo central → fila → agent → done)"
go test ./internal/api/ -run TestDeployFlowEndToEnd -v -timeout 150s
