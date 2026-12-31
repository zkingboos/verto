#!/usr/bin/env bash
# End-to-end demo: runs the TestDeployFlowEndToEnd integration test.
# It boots a throwaway Postgres (testcontainers), seeds data as a fixture
# INSIDE the test (the binary carries no example data), starts the central
# plus a real agent (dry-run) and drives the deploy to "done", showing the
# timeline.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"

echo "==> integration test (full flow: central -> queue -> agent -> done)"
go test ./internal/api/ -run TestDeployFlowEndToEnd -v -timeout 150s
