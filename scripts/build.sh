#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> building Nene WebAssembly kernel"
mkdir -p web/public
GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/public/nene.wasm ./cmd/nene

# Attach an inline source map URL custom section to the WASM module. Firefox
# DevTools tries to resolve source maps for wasm resources created by
# WebAssembly.instantiate; without an absolute source map URL it logs
# "Source map error: URL constructor: is not a valid URL" for the wasm: URL.
python3 - <<'PYMAP'
import base64, json
p = "web/public/nene.wasm"
data = bytearray(open(p, "rb").read())
smap = json.dumps({"version": 3, "file": "nene.wasm", "sources": ["nene.wasm"], "names": [], "mappings": ""}, separators=(",", ":")).encode()
url = "data:application/json;base64," + base64.b64encode(smap).decode()

def uleb(n):
    out = bytearray()
    while True:
        b = n & 0x7f
        n >>= 7
        if n:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)

name = b"sourceMappingURL"
payload = uleb(len(name)) + name + uleb(len(url)) + url.encode()
data += b"\x00" + uleb(len(payload)) + payload
open(p, "wb").write(data)
PYMAP

WASM_EXEC=""
for candidate in "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$(go env GOROOT)/misc/wasm/wasm_exec.js"; do
  if [ -f "$candidate" ]; then WASM_EXEC="$candidate"; break; fi
done
if [ -z "$WASM_EXEC" ]; then
  echo "wasm_exec.js not found in GOROOT" >&2
  exit 1
fi
cp "$WASM_EXEC" web/public/wasm_exec.js
cp userscript/nene-bridge.user.js web/public/nene-bridge.user.js

echo "==> building Cult UI frontend (Next.js static export)"
cd web
if [ ! -d node_modules ]; then
  npm install --no-audit --no-fund
fi
npm run build

echo
echo "Nene built into web/out"
echo "Serve it with: ./scripts/serve.sh 8080 (sets COOP/COEP headers for LKL)"
echo "Then open http://localhost:8080 and install userscript/nene-bridge.user.js in Tampermonkey."
