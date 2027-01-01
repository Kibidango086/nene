#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PORT="${1:-8080}"
echo "Nene: http://localhost:${PORT}"
exec node "${ROOT}/scripts/serve.mjs" "${PORT}"
