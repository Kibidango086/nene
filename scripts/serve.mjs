#!/usr/bin/env node
// Local static server for web/out with the COOP/COEP headers LKL requires
// (SharedArrayBuffer) and correct WASM MIME types.
import http from "node:http"
import fs from "node:fs"
import path from "node:path"
import { fileURLToPath } from "node:url"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "web", "out")
const port = Number(process.argv[2] || 8080)
const mime = {
  ".html": "text/html; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".mjs": "application/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".ico": "image/x-icon",
  ".wasm": "application/wasm",
  ".user.js": "application/javascript; charset=utf-8",
}

const server = http.createServer((req, res) => {
  const urlPath = decodeURIComponent((req.url || "/").split("?")[0])
  let filePath = path.join(root, urlPath)
  if (!filePath.startsWith(root)) {
    res.writeHead(403); res.end("forbidden"); return
  }
  if (fs.existsSync(filePath) && fs.statSync(filePath).isDirectory()) {
    filePath = path.join(filePath, "index.html")
  }
  if (!fs.existsSync(filePath)) {
    const withSlash = path.join(root, urlPath, "index.html")
    if (fs.existsSync(withSlash)) filePath = withSlash
    else if (fs.existsSync(`${filePath}.html`)) filePath = `${filePath}.html`
    else { res.writeHead(404); res.end("not found"); return }
  }
  const ext = path.extname(filePath)
  res.setHeader("Content-Type", mime[ext] || "application/octet-stream")
  res.setHeader("Cross-Origin-Opener-Policy", "same-origin")
  res.setHeader("Cross-Origin-Embedder-Policy", "credentialless")
  res.setHeader("Cache-Control", "no-cache")
  fs.createReadStream(filePath).pipe(res)
})
server.listen(port, () => {
  console.log(`Nene: http://localhost:${port} (COOP/COEP enabled for LKL)`)
})
