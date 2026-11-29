#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [ ! -f .env ]; then cp .env.example .env; echo 'Created .env from .env.example'; fi
set -a; source .env; set +a
command -v go >/dev/null || { echo 'Go is required'; exit 1; }
command -v npm >/dev/null || { echo 'Node.js and npm are required'; exit 1; }
(cd web && npm install)
go run ./cmd/api & API_PID=$!
trap 'kill "$API_PID" 2>/dev/null || true' EXIT
(cd web && npm run dev)
