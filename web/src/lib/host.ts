"use client"
import type { ApiResult } from "./types"
import { runAlpineBinaryFile, runAlpineCommand } from "./alpine-vm"
import { emitEvent } from "./host-events"
export { emitEvent, onEvent } from "./host-events"
import { bridgeNetAbort, bridgeNetStart, initBridge, isBridgeReady, recheckBridgeHandshake } from "./bridge"

declare global {
  interface Window {
    neneOS?: Record<string, (...args: unknown[]) => ApiResult<unknown>>
    neneHost?: {
      onEvent?: (...args: unknown[]) => void
      storageLoadAll?: (prefix: string) => { keys: string[]; values: Record<string, string> }
      storageSave?: (prefix: string, path: string, b64: string) => void
      storageDelete?: (prefix: string, path: string) => void
      netStart?: (id: string, optsJSON: string) => void
      netAbort?: (id: string) => void
      runPython?: (id: string, code: string, stdin: string, argvJSON: string, filename: string, filesJSON: string) => void
      runLinux?: (id: string, command: string, timeoutMs: number) => void
      runLinuxBinary?: (id: string, encoded: string, name: string, argsJSON: string, timeoutMs: number) => void
      configKey?: () => string
      [k: string]: unknown
    }
    neneNetOnHeaders?: (id: string, status: number, headers: Record<string, string | string[]>) => void
    neneNetOnChunk?: (id: string, b64: string) => void
    neneNetOnEnd?: (id: string) => void
    neneNetOnError?: (id: string, message: string) => void
    neneRenderTablePNG?: (markdown: string) => string
    nenePythonOnResult?: (id: string, resultJSON: string) => void
    neneLinuxOnResult?: (id: string, resultJSON: string) => void
    loadPyodide?: (opts?: Record<string, unknown>) => Promise<any>
    Go?: new () => {
      importObject: WebAssembly.Imports
      run: (instance: WebAssembly.Instance) => Promise<void>
    }
    __neneBooted?: boolean
    __neneBridgeListener?: boolean
  }
}

const STORE_PREFIX = "nene:"
const DISK_DB_NAME = "nene-userdisk"
const DISK_STORE = "files"
const DISK_SYSTEM_PREFIX = "neneos:"
const USER_DISK_PREFIXES = ["/workspace", "/home", "/tmp", "/mnt"]

function isUserDiskPath(path: string): boolean {
  return USER_DISK_PREFIXES.some((p) => path === p || path.startsWith(p + "/"))
}

let diskCache = new Map<string, string>()
let diskDB: IDBDatabase | null = null
let diskReady = false
let diskInitPromise: Promise<void> | null = null
let diskWriteChain: Promise<void> = Promise.resolve()

function openUserDisk(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === "undefined") return Promise.resolve(null)
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(DISK_DB_NAME, 1)
      req.onupgradeneeded = () => {
        const db = req.result
        if (!db.objectStoreNames.contains(DISK_STORE)) {
          db.createObjectStore(DISK_STORE, { keyPath: "path" })
        }
      }
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => resolve(null)
      req.onblocked = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

function queueDiskPut(path: string, value: string) {
  if (!diskDB) return
  diskWriteChain = diskWriteChain.then(() => new Promise<void>((resolve) => {
    try {
      const tx = diskDB!.transaction(DISK_STORE, "readwrite")
      tx.objectStore(DISK_STORE).put({ path, value })
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    } catch {
      resolve()
    }
  })).catch(() => {})
}

function queueDiskDelete(path: string) {
  if (!diskDB) return
  diskWriteChain = diskWriteChain.then(() => new Promise<void>((resolve) => {
    try {
      const tx = diskDB!.transaction(DISK_STORE, "readwrite")
      tx.objectStore(DISK_STORE).delete(path)
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    } catch {
      resolve()
    }
  })).catch(() => {})
}

function initUserDisk(): Promise<void> {
  if (diskInitPromise) return diskInitPromise
  diskInitPromise = (async () => {
    diskDB = await openUserDisk()
    if (diskDB) {
      await new Promise<void>((resolve) => {
        try {
          const tx = diskDB!.transaction(DISK_STORE, "readonly")
          const req = tx.objectStore(DISK_STORE).openCursor()
          req.onsuccess = () => {
            const cur = req.result
            if (cur) {
              const rec = cur.value as { path?: string; value?: string }
              if (rec && typeof rec.path === "string" && typeof rec.value === "string") {
                diskCache.set(rec.path, rec.value)
              }
              cur.continue()
            } else {
              resolve()
            }
          }
          req.onerror = () => resolve()
        } catch {
          resolve()
        }
      })
    }
    // Migrate legacy user files out of localStorage into the local virtual disk.
    try {
      for (let i = localStorage.length - 1; i >= 0; i--) {
        const key = localStorage.key(i)
        if (!key || !key.startsWith(DISK_SYSTEM_PREFIX)) continue
        const path = key.slice(DISK_SYSTEM_PREFIX.length)
        if (!isUserDiskPath(path)) continue
        const val = localStorage.getItem(key)
        if (val == null) continue
        if (!diskCache.has(path)) {
          diskCache.set(path, val)
          queueDiskPut(path, val)
        }
        localStorage.removeItem(key)
      }
    } catch { /* ignore */ }
    diskReady = true
  })()
  return diskInitPromise
}

const activeRequests = new Map<string, { kind: "bridge" | "fetch"; controller?: AbortController }>()

function readStore(prefix: string) {
  const keys: string[] = []
  const values: Record<string, string> = {}
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i)
    if (!k || !k.startsWith(prefix)) continue
    const path = k.slice(prefix.length)
    if (isUserDiskPath(path)) continue
    const val = localStorage.getItem(k)
    if (val != null) { keys.push(path); values[path] = val }
  }
  for (const [path, val] of diskCache) {
    if (!keys.includes(path)) {
      keys.push(path)
      values[path] = val
    }
  }
  return { keys, values }
}

function b64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

function bytesToB64(bytes: Uint8Array): string {
  let bin = ""
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  return btoa(bin)
}

async function fetchStream(id: string, req: { url: string; method: string; headers?: Record<string, string>; body?: string }, controller: AbortController) {
  try {
    const url = String(req.url || "")
    const method = String(req.method || "GET").toUpperCase()
    const headers = req.headers || {}
    const body = req.body ? b64ToBytes(req.body) : undefined
    const res = await fetch(url, { method, headers, body: body as BodyInit | undefined, signal: controller.signal })
    const outHeaders: Record<string, string[]> = {}
    res.headers.forEach((v, k) => { outHeaders[k] = [v] })
    window.neneNetOnHeaders?.(id, res.status, outHeaders)
    if (res.body) {
      const reader = res.body.getReader()
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        if (value && value.length > 0) window.neneNetOnChunk?.(id, bytesToB64(value))
      }
    } else {
      const buf = new Uint8Array(await res.arrayBuffer())
      if (buf.length > 0) window.neneNetOnChunk?.(id, bytesToB64(buf))
    }
    activeRequests.delete(id)
    window.neneNetOnEnd?.(id)
  } catch (e) {
    activeRequests.delete(id)
    const msg = e instanceof Error ? e.message : String(e)
    window.neneNetOnError?.(id, controller.signal.aborted ? "request aborted" : msg)
  }
}

function parseMarkdownTable(markdown: string): string[][] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n").map((l) => l.trim()).filter((l) => l.includes("|"))
  const rows: string[][] = []
  for (const line of lines) {
    if (/^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?$/.test(line)) continue
    const cells = line.replace(/^\|/, "").replace(/\|$/, "").split("|").map((c) => c.trim())
    rows.push(cells)
  }
  return rows
}

function wrapCanvasText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string[] {
  const out: string[] = []
  for (const para of text.split("\n")) {
    let line = ""
    for (const ch of Array.from(para)) {
      const next = line + ch
      if (line && ctx.measureText(next).width > maxWidth) {
        out.push(line)
        line = ch
      } else {
        line = next
      }
    }
    out.push(line)
  }
  return out.length ? out : [""]
}

function renderTablePNG(markdown: string): string {
  const rows = parseMarkdownTable(markdown)
  if (rows.length === 0) return ""
  const cols = Math.max(...rows.map((r) => r.length))
  if (cols === 0) return ""
  const norm = rows.map((r) => Array.from({ length: cols }, (_, i) => r[i] || ""))
  const scale = 2
  const fontFamily = '"Noto Sans CJK SC", "PingFang SC", "Microsoft YaHei", ui-sans-serif, system-ui, sans-serif'
  const measure = document.createElement("canvas").getContext("2d")!
  const cellPadX = 14
  const cellPadY = 10
  const lineHeight = 22
  const fontSize = 15
  const colWidths = Array.from({ length: cols }, (_, c) => {
    measure.font = `${c === 0 ? "600" : "400"} ${fontSize}px ${fontFamily}`
    let max = 0
    for (const row of norm) max = Math.max(max, measure.measureText(row[c] || "").width)
    return Math.max(96, Math.min(320, Math.ceil(max) + cellPadX * 2))
  })
  const totalWidth = colWidths.reduce((a, b) => a + b, 0) + 1
  const wrapped: string[][][] = norm.map((row, r) =>
    row.map((cell, c) => {
      measure.font = `${r === 0 ? "600" : "400"} ${fontSize}px ${fontFamily}`
      return wrapCanvasText(measure, cell, colWidths[c] - cellPadX * 2)
    })
  )
  const rowHeights = wrapped.map((row) => Math.max(...row.map((lines) => lines.length)) * lineHeight + cellPadY * 2)
  const totalHeight = rowHeights.reduce((a, b) => a + b, 0) + 1
  const canvas = document.createElement("canvas")
  canvas.width = totalWidth * scale
  canvas.height = totalHeight * scale
  const ctx = canvas.getContext("2d")!
  ctx.scale(scale, scale)
  ctx.fillStyle = "#ffffff"
  ctx.fillRect(0, 0, totalWidth, totalHeight)
  // header background
  ctx.fillStyle = "#f4f4f6"
  ctx.fillRect(0, 0, totalWidth, rowHeights[0] || 0)
  // borders
  ctx.strokeStyle = "#e3e3e8"
  ctx.lineWidth = 1
  let y = 0
  for (let r = 0; r < norm.length; r++) {
    const h = rowHeights[r]
    if (r > 0) {
      ctx.beginPath()
      ctx.moveTo(0, y + 0.5)
      ctx.lineTo(totalWidth, y + 0.5)
      ctx.stroke()
    }
    let x = 0
    for (let c = 0; c < cols; c++) {
      const w = colWidths[c]
      if (c > 0) {
        ctx.beginPath()
        ctx.moveTo(x + 0.5, y)
        ctx.lineTo(x + 0.5, y + h)
        ctx.stroke()
      }
      ctx.fillStyle = r === 0 ? "#4b4b53" : "#1c1c21"
      ctx.font = `${r === 0 ? "600" : "400"} ${fontSize}px ${fontFamily}`
      ctx.textBaseline = "top"
      const lines = wrapped[r][c]
      for (let li = 0; li < lines.length; li++) {
        ctx.fillText(lines[li], x + cellPadX, y + cellPadY + li * lineHeight + 1)
      }
      x += w
    }
    y += h
  }
  ctx.strokeStyle = "#e3e3e8"
  ctx.strokeRect(0.5, 0.5, totalWidth - 1, totalHeight - 1)
  const url = canvas.toDataURL("image/png")
  return url.slice(url.indexOf(",") + 1)
}

let pyWorker: Worker | null = null
let pySeq = 0
const pyPending = new Map<number, { resolve: (r: any) => void; reject: (e: Error) => void }>()

function resetPyWorker(err?: Error) {
  if (pyWorker) {
    try { pyWorker.terminate() } catch { /* ignore */ }
    pyWorker = null
  }
  if (err) {
    for (const [, pending] of pyPending) pending.reject(err)
  }
  pyPending.clear()
}

function ensurePyWorker(): Worker {
  if (pyWorker) return pyWorker
  if (typeof Worker === "undefined") throw new Error("Python requires Web Workers")
  const worker = new Worker("/pyodide-worker.js")
  worker.onmessage = (ev: MessageEvent) => {
    const data = ev.data as { id?: number; ok?: boolean; oom?: boolean; error?: string; [k: string]: unknown }
    if (typeof data?.id !== "number") return
    const pending = pyPending.get(data.id)
    if (!pending) return
    pyPending.delete(data.id)
    if (!data.ok) {
      if (data.oom) resetPyWorker()
      pending.reject(new Error(data.error || "python runtime failed"))
      return
    }
    pending.resolve(data)
  }
  worker.onerror = (ev: ErrorEvent) => {
    resetPyWorker(new Error(ev.message || "Pyodide worker crashed"))
  }
  pyWorker = worker
  return worker
}

function runPythonCode(code: string, stdin: string, argvJSON: string, filename: string, filesJSON: string): Promise<any> {
  return new Promise((resolve, reject) => {
    let worker: Worker
    try {
      worker = ensurePyWorker()
    } catch (err) {
      reject(err instanceof Error ? err : new Error(String(err)))
      return
    }
    const id = ++pySeq
    pyPending.set(id, { resolve, reject })
    worker.postMessage({ type: "run", id, code, stdin, argvJSON, filename, filesJSON })
  })
}

function installHost() {
  const host = window.neneHost || {}
  host.storageLoadAll = (prefix: string) => readStore(prefix || STORE_PREFIX)
  host.storageSave = (prefix: string, path: string, b64: string) => {
    if (isUserDiskPath(path)) {
      diskCache.set(path, b64)
      queueDiskPut(path, b64)
      return
    }
    localStorage.setItem((prefix || STORE_PREFIX) + path, b64)
  }
  host.storageDelete = (prefix: string, path: string) => {
    if (isUserDiskPath(path)) {
      diskCache.delete(path)
      queueDiskDelete(path)
      return
    }
    localStorage.removeItem((prefix || STORE_PREFIX) + path)
  }
  host.runPython = (id: string, code: string, stdin: string, argvJSON: string, filename: string, filesJSON: string) => {
    void (async () => {
      try {
        const res = await runPythonCode(code, stdin, argvJSON, filename, filesJSON)
        window.nenePythonOnResult?.(id, JSON.stringify({ ok: true, ...res }))
      } catch (e) {
        window.nenePythonOnResult?.(id, JSON.stringify({ ok: false, error: e instanceof Error ? e.message : String(e) }))
      }
    })()
  }
  host.runLinux = (id: string, command: string, timeoutMs: number) => {
    void (async () => {
      try {
        const res = await runAlpineCommand(command, timeoutMs || undefined)
        window.neneLinuxOnResult?.(id, JSON.stringify({ ok: true, ...res }))
      } catch (e) {
        window.neneLinuxOnResult?.(id, JSON.stringify({ ok: false, error: e instanceof Error ? e.message : String(e) }))
      }
    })()
  }
  host.runLinuxBinary = (id: string, b64Data: string, name: string, argsJSON: string, timeoutMs: number) => {
    void (async () => {
      try {
        let argv: string[] = []
        try { argv = JSON.parse(argsJSON || "[]") } catch { argv = [] }
        const bin = atob(b64Data || "")
        const bytes = new Uint8Array(bin.length)
        for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
        const res = await runAlpineBinaryFile(bytes, name, argv)
        window.neneLinuxOnResult?.(id, JSON.stringify({ ok: true, ...res }))
      } catch (e) {
        window.neneLinuxOnResult?.(id, JSON.stringify({ ok: false, error: e instanceof Error ? e.message : String(e) }))
      }
    })()
  }
  host.netStart = (id: string, optsJSON: string) => {
    let req: { url?: string; method?: string; headers?: Record<string, string>; body?: string } = {}
    try { req = JSON.parse(optsJSON || "{}") } catch { /* ignore */ }
    const normalized = {
      url: String(req.url || ""),
      method: String(req.method || "GET"),
      headers: req.headers || {},
      body: req.body || "",
    }
    // Prefer the dedicated MessagePort bridge when the handshake has succeeded.
    if (isBridgeReady() && bridgeNetStart(id, normalized)) {
      activeRequests.set(id, { kind: "bridge" })
      return
    }
    const controller = new AbortController()
    activeRequests.set(id, { kind: "fetch", controller })
    void fetchStream(id, normalized, controller)
  }
  host.configKey = () => {
    const keyName = "nene:config-key"
    try {
      let key = localStorage.getItem(keyName)
      if (!key) {
        const raw = new Uint8Array(32)
        crypto.getRandomValues(raw)
        key = bytesToB64(raw)
        localStorage.setItem(keyName, key)
      }
      return key
    } catch {
      return ""
    }
  }
  host.neneRenderTablePNG = renderTablePNG
  window.neneRenderTablePNG = renderTablePNG
  host.netAbort = (id: string) => {
    const rec = activeRequests.get(id)
    if (!rec) return
    activeRequests.delete(id)
    if (rec.kind === "bridge") {
      bridgeNetAbort(id)
    } else {
      try { rec.controller?.abort() } catch { /* ignore */ }
    }
  }
  window.neneHost = host
  host.onEvent = (eventName: unknown, dataJson: unknown) => {
    let payload: Record<string, unknown> = {}
    try {
      if (typeof dataJson === "string" && dataJson.trim()) payload = JSON.parse(dataJson) as Record<string, unknown>
      else if (dataJson && typeof dataJson === "object") payload = dataJson as Record<string, unknown>
    } catch { /* ignore */ }
    const streamType = payload.type
    emitEvent({ ...payload, stream_type: streamType, stream: payload, type: String(eventName) })
  }
  void initBridge()
  return host
}

export function callOS<T = unknown>(method: string, ...args: unknown[]): ApiResult<T> {
  const fn = window.neneOS?.[method]
  if (typeof fn !== "function") return { ok: false, error: `API ${method} not ready` }
  try {
    return fn(...args) as ApiResult<T>
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : String(e) }
  }
}

export async function bootWasm(): Promise<void> {
  installHost()
  await initUserDisk()
  if (window.__neneBooted && window.neneOS) {
    emitEvent({ type: "ready" })
    emitEvent({ type: "js-ready" })
    return
  }
  if (window.__neneBooted) return
  window.__neneBooted = true
  try {
    const rev = process.env.NEXT_PUBLIC_WASM_REV || "dev"
    const scriptSrc = `/wasm_exec.js?v=${rev}`
    if (!document.querySelector(`script[src="${scriptSrc}"]`)) {
      await new Promise<void>((resolve, reject) => {
        const s = document.createElement("script")
        s.src = scriptSrc
        s.onload = () => resolve()
        s.onerror = () => reject(new Error("failed to load wasm_exec.js"))
        document.head.appendChild(s)
      })
    }
    const go = new window.Go!()
    const resp = await fetch(`/nene.wasm?v=${rev}`, { cache: "no-store" })
    if (!resp.ok) throw new Error(`nene.wasm ${resp.status}`)
    const bytes = await resp.arrayBuffer()
    const mod = await WebAssembly.instantiate(bytes, go.importObject)
    emitEvent({ type: "boot" })
    go.run(mod.instance)
    emitEvent({ type: "ready" })
    emitEvent({ type: "js-ready" })
  } catch (e) {
    window.__neneBooted = false
    emitEvent({ type: "fatal", error: e instanceof Error ? e.message : String(e) })
    throw e
  }
}

export function recheckBridge() {
  if (!isBridgeReady()) void recheckBridgeHandshake()
  return isBridgeReady()
}

export function callJSON<T = unknown>(method: string, ...args: unknown[]): ApiResult<T> {
  const res = callOS<unknown>(method, ...args)
  if (!res.ok) return res
  if (typeof res.data === "string") {
    try {
      return { ok: true, data: JSON.parse(res.data) as T }
    } catch {
      return { ok: true, data: res.data as unknown as T }
    }
  }
  return { ok: true, data: res.data as T }
}
