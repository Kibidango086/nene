import type { NextConfig } from "next"
import crypto from "node:crypto"
import fs from "node:fs"
import path from "node:path"

function wasmRevision(): string {
  try {
    const hash = crypto.createHash("sha256")
    hash.update(fs.readFileSync(path.resolve(process.cwd(), "public/nene.wasm")))
    try {
      hash.update(fs.readFileSync(path.resolve(process.cwd(), "public/wasm_exec.js")))
    } catch { /* optional */ }
    return hash.digest("hex").slice(0, 12)
  } catch {
    return "dev"
  }
}

const nextConfig: NextConfig = {
  output: "export",
  images: { unoptimized: true },
  trailingSlash: true,
  productionBrowserSourceMaps: false,
  env: {
    NEXT_PUBLIC_WASM_REV: wasmRevision(),
  },
}

export default nextConfig
