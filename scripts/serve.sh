#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PORT="${1:-8080}"
echo "Nene: http://localhost:${PORT} (COOP/COEP enabled for LKL)"
exec node "${ROOT}/scripts/serve.mjs" "${PORT}"
