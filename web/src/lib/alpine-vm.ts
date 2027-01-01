"use client"

export type AlpineStatus = "idle" | "booting" | "running" | "hibernated" | "error"
type StatusListener = (status: AlpineStatus, detail?: string) => void

const V86_BASE = "/v86"
const IDLE_HIBERNATE_MS = 30000
const BOOT_TIMEOUT_MS = 45000
const DEFAULT_CMD_TIMEOUT_MS = 30000
const SYNC_ROOTS = ["/workspace", "/home", "/etc", "/prompts", "/skills", "/tmp"]
const SKIP_GUEST_FILES = new Set(["/workspace/.nene/tool-output-placeholder"])

interface NeneOSResult { ok: boolean; data?: unknown; error?: string }
interface NeneOS {
  filesList?: (path: string) => NeneOSResult
  fileRead?: (path: string) => NeneOSResult
  fileWrite?: (path: string, content: string) => NeneOSResult
  fileDelete?: (path: string) => NeneOSResult
  fileMkdir?: (path: string) => NeneOSResult
}

function osApi(): NeneOS | null {
  return (typeof window !== "undefined" ? (window as unknown as { neneOS?: NeneOS }).neneOS : null) ?? null
}

function stripAnsi(s: string): string {
  return s.replace(/\x1b(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~])/g, "")
}

let emulator: any = null
let bootPromise: Promise<void> | null = null
let status: AlpineStatus = "idle"
let statusDetail = ""
let idleTimer: ReturnType<typeof setTimeout> | null = null
let queue: Promise<unknown> = Promise.resolve()
let snapshotBytes: Uint8Array | null = null
let syncedFiles = new Map<string, string>()
let syncedDirs = new Set<string>()
let screenEl: HTMLDivElement | null = null
const statusListeners = new Set<StatusListener>()

interface Capture {
  end: string
  text: string
  resolve: (text: string) => void
  reject: (err: Error) => void
  timer: ReturnType<typeof setTimeout>
}
let capture: Capture | null = null
let bootBuffer = ""
let bootResolve: (() => void) | null = null
let bootReject: ((err: Error) => void) | null = null

function setStatus(next: AlpineStatus, detail = "") {
  status = next
  statusDetail = detail
  statusListeners.forEach((cb) => {
    try { cb(status, detail) } catch { /* ignore */ }
  })
}

export function getAlpineStatus(): { status: AlpineStatus; detail: string; kernelVersion: string; hasSnapshot: boolean } {
  return { status, detail: statusDetail, kernelVersion: "LKL Alpine 3.25.1 / Linux 7.3.9-0-lts", hasSnapshot: snapshotBytes !== null }
}

export function subscribeAlpineStatus(cb: StatusListener): () => void {
  statusListeners.add(cb)
  return () => { statusListeners.delete(cb) }
}

function onSerialByte(b: number) {
  const ch = String.fromCharCode(b)
  if (capture) {
    capture.text += ch
    if (capture.text.includes(capture.end)) {
      const cap = capture
      capture = null
      clearTimeout(cap.timer)
      cap.resolve(cap.text)
    }
    return
  }
  if (bootResolve) {
    bootBuffer += ch
    if (/~ # /.test(stripAnsi(bootBuffer))) {
      const resolve = bootResolve
      bootResolve = null
      bootReject = null
      bootBuffer = ""
      resolve()
    }
  }
}

interface PendingBridge {
  resolve: (res: { status: number; headers: Record<string, string | string[]>; bytes: Uint8Array }) => void
  reject: (err: Error) => void
  status: number
  headers: Record<string, string | string[]>
  chunks: Uint8Array[]
  timer: ReturnType<typeof setTimeout>
}
const bridgePending = new Map<string, PendingBridge>()
let bridgeSeq = 0
let bridgeListenerInstalled = false

function installV86NetworkBridge() {
  if (bridgeListenerInstalled) return
  bridgeListenerInstalled = true
  window.addEventListener("message", (ev) => {
    const d = ev.data as Record<string, unknown> | null
    if (!d || d.source !== "nene-bridge") return
    const id = d.id != null ? String(d.id) : ""
    if (!id.startsWith("v86-")) return
    const pending = bridgePending.get(id)
    if (!pending) return
    const type = String(d.type || "")
    if (type === "net-headers") {
      pending.status = Number(d.status || 0)
      pending.headers = (d.headers as Record<string, string | string[]>) || {}
      return
    }
    if (type === "net-chunk") {
      if (typeof d.data === "string" && d.data) {
        try { pending.chunks.push(b64ToBytes(d.data)) } catch { /* ignore */ }
      }
      return
    }
    if (type === "net-end") {
      clearTimeout(pending.timer)
      bridgePending.delete(id)
      const total = pending.chunks.reduce((n, c) => n + c.length, 0)
      const out = new Uint8Array(total)
      let off = 0
      for (const c of pending.chunks) { out.set(c, off); off += c.length }
      pending.resolve({ status: pending.status, headers: pending.headers, bytes: out })
      return
    }
    if (type === "net-error") {
      clearTimeout(pending.timer)
      bridgePending.delete(id)
      pending.reject(new Error(String(d.error || "network error")))
    }
  })
}

function b64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64.replace(/\s+/g, ""))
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

function bridgeInstalled(): boolean {
  return typeof document !== "undefined" && (document.documentElement.hasAttribute("data-nene-bridge") || !!(window as unknown as Record<string, unknown>).neneBridgeRequest)
}

function bridgeFetchViaUserscript(url: string, options: RequestInit = {}): Promise<{ status: number; headers: Record<string, string | string[]>; bytes: Uint8Array }> {
  installV86NetworkBridge()
  return new Promise((resolve, reject) => {
    const id = `v86-${++bridgeSeq}`
    const timer = setTimeout(() => {
      bridgePending.delete(id)
      reject(new Error("userscript network bridge timed out"))
    }, 60000)
    bridgePending.set(id, { resolve, reject, status: 0, headers: {}, chunks: [], timer })
    const headers: Record<string, string> = {}
    if (options.headers instanceof Headers) {
      options.headers.forEach((v, k) => { headers[k] = v })
    } else if (options.headers && typeof options.headers === "object") {
      for (const [k, v] of Object.entries(options.headers as Record<string, string>)) headers[k] = String(v)
    }
    let bodyB64 = ""
    if (options.body instanceof Uint8Array) bodyB64 = bytesToB64(options.body)
    else if (options.body instanceof ArrayBuffer) bodyB64 = bytesToB64(new Uint8Array(options.body))
    else if (typeof options.body === "string") bodyB64 = bytesToB64(new TextEncoder().encode(options.body))
    try {
      window.postMessage({
        source: "nene-os",
        type: "net-start",
        id,
        req: {
          url,
          method: String(options.method || "GET").toUpperCase(),
          headers,
          body: bodyB64,
          binary: true,
        },
      }, "*")
    } catch (err) {
      clearTimeout(timer)
      bridgePending.delete(id)
      reject(err instanceof Error ? err : new Error(String(err)))
    }
  })
}

function makeFetchResponse(url: string, result: { status: number; headers: Record<string, string | string[]>; bytes: Uint8Array }): Response {
  const h = new Headers()
  for (const [k, v] of Object.entries(result.headers || {})) {
    if (Array.isArray(v)) v.forEach((x) => h.append(k, x))
    else if (v != null) h.set(k, String(v))
  }
  const bytes = result.bytes
  const resp = {
    ok: result.status >= 200 && result.status < 300,
    status: result.status,
    statusText: "",
    url,
    redirected: false,
    headers: h,
    body: null,
    arrayBuffer: async () => {
      const copy = new Uint8Array(bytes.length)
      copy.set(bytes)
      return copy.buffer
    },
    text: async () => new TextDecoder().decode(bytes),
    json: async () => JSON.parse(new TextDecoder().decode(bytes)),
  }
  return resp as unknown as Response
}

const bridgeAwareFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url
  if (bridgeInstalled()) {
    try {
      return makeFetchResponse(url, await bridgeFetchViaUserscript(url, init))
    } catch {
      /* fall back to native fetch below */
    }
  }
  try {
    return await fetch(input, init)
  } catch (err) {
    if (!bridgeInstalled()) throw err
    return makeFetchResponse(url, await bridgeFetchViaUserscript(url, init))
  }
}

function attachVMNetwork(emu: any) {
  if (!emu) return
  const apply = () => {
    if (emu.network_adapter) emu.network_adapter.fetch = bridgeAwareFetch
  }
  apply()
  setTimeout(apply, 100)
  setTimeout(apply, 500)
}

function loadV86Script(): Promise<void> {
  const w = window as unknown as Record<string, unknown>
  if (typeof w.global === "undefined") w.global = window
  if (typeof w.setImmediate !== "function") {
    w.setImmediate = (fn: (...args: unknown[]) => void, ...args: unknown[]) => setTimeout(fn, 0, ...args)
  }
  if (typeof w.V86 === "function") return Promise.resolve()
  return new Promise((resolve, reject) => {
    const s = document.createElement("script")
    s.src = `${V86_BASE}/libv86.js`
    s.onload = () => resolve()
    s.onerror = () => reject(new Error("failed to load v86 emulator"))
    document.head.appendChild(s)
  })
}

function ensureScreen(): HTMLDivElement {
  if (screenEl && document.body.contains(screenEl)) return screenEl
  const el = document.createElement("div")
  el.style.position = "absolute"
  el.style.left = "-10000px"
  el.style.top = "0"
  el.style.width = "640px"
  el.style.height = "400px"
  el.setAttribute("aria-hidden", "true")
  document.body.appendChild(el)
  screenEl = el
  return el
}

function createEmulatorOptions(initialState?: ArrayBuffer): Record<string, unknown> {
  const opts: Record<string, unknown> = {
    wasm_path: `${V86_BASE}/v86.wasm`,
    memory_size: 128 * 1024 * 1024,
    vga_memory_size: 2 * 1024 * 1024,
    screen_container: ensureScreen(),
    bios: { url: `${V86_BASE}/seabios.bin` },
    vga_bios: { url: `${V86_BASE}/vgabios.bin` },
    bzimage: { url: `${V86_BASE}/alpine-vmlinuz` },
    initrd: { url: `${V86_BASE}/alpine-initrd.gz` },
    cmdline: "console=ttyS0 rdinit=/init quiet",
    filesystem: {},
    net_device: { type: "virtio", relay_url: "fetch" },
    preserve_mac_from_state_image: true,
    autostart: true,
  }
  if (initialState) opts.initial_state = { buffer: initialState }
  return opts
}

async function compressGzip(data: ArrayBuffer): Promise<Uint8Array> {
  if (typeof CompressionStream === "undefined") return new Uint8Array(data)
  const cs = new CompressionStream("gzip")
  const writer = cs.writable.getWriter()
  void writer.write(new Uint8Array(data) as unknown as BufferSource)
  void writer.close()
  const comp = await new Response(cs.readable).arrayBuffer()
  return new Uint8Array(comp)
}

async function decompressGzip(data: Uint8Array): Promise<ArrayBuffer> {
  if (data.length >= 2 && data[0] === 0x1f && data[1] === 0x8b && typeof DecompressionStream !== "undefined") {
    const ds = new DecompressionStream("gzip")
    const writer = ds.writable.getWriter()
    void writer.write(data as unknown as BufferSource)
    void writer.close()
    return await new Response(ds.readable).arrayBuffer()
  }
  const copy = new Uint8Array(data.length)
  copy.set(data)
  return copy.buffer
}

function waitBootPrompt(emu: any): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      bootResolve = null
      bootReject = null
      reject(new Error(`Alpine VM boot timed out after ${Math.round(BOOT_TIMEOUT_MS / 1000)}s`))
    }, BOOT_TIMEOUT_MS)
    bootBuffer = ""
    bootResolve = () => { clearTimeout(timer); resolve() }
    bootReject = (err) => { clearTimeout(timer); reject(err) }
  })
}

async function coldBoot(): Promise<void> {
  await loadV86Script()
  const V86 = (window as unknown as { V86: new (opts: Record<string, unknown>) => any }).V86
  emulator = new V86(createEmulatorOptions())
  attachVMNetwork(emulator)
  emulator.add_listener("serial0-output-byte", onSerialByte)
  await waitBootPrompt(emulator)
  emulator.serial0_send("stty -echo; PS1=; PS2=\n")
  await new Promise((r) => setTimeout(r, 200))
  syncedFiles = new Map()
  syncedDirs = new Set()
}

async function restoreFromSnapshot(): Promise<void> {
  if (!snapshotBytes) throw new Error("no hibernation snapshot")
  await loadV86Script()
  const buf = await decompressGzip(snapshotBytes)
  const V86 = (window as unknown as { V86: new (opts: Record<string, unknown>) => any }).V86
  emulator = new V86(createEmulatorOptions(buf))
  attachVMNetwork(emulator)
  emulator.add_listener("serial0-output-byte", onSerialByte)
  // Wait for the restored VM and emulator devices to settle.
  await new Promise((r) => setTimeout(r, 900))
  emulator.serial0_send("stty -echo; PS1=; PS2=\n")
  await new Promise((r) => setTimeout(r, 150))
  // The 9p host filesystem is JS-side state and starts empty after restore.
  syncedFiles = new Map()
  syncedDirs = new Set()
  await execRaw("mkdir -p /mnt/host/workspace /mnt/host/home /mnt/host/etc /mnt/host/prompts /mnt/host/skills /mnt/host/tmp 2>/dev/null; mount --bind /mnt/host/workspace /workspace 2>/dev/null || true", 5000)
}

async function ensureVM(): Promise<void> {
  if (idleTimer) {
    clearTimeout(idleTimer)
    idleTimer = null
  }
  if (emulator && status === "running") return
  if (bootPromise) return bootPromise
  const useSnapshot = snapshotBytes !== null
  setStatus("booting")
  bootPromise = (async () => {
    try {
      if (useSnapshot) {
        try {
          await restoreFromSnapshot()
        } catch {
          snapshotBytes = null
          if (emulator) { try { await emulator.destroy() } catch { /* ignore */ } emulator = null }
          await coldBoot()
        }
      } else {
        await coldBoot()
      }
      setStatus("running")
      scheduleHibernate()
    } catch (err) {
      if (emulator) { try { await emulator.destroy() } catch { /* ignore */ } emulator = null }
      setStatus("error", err instanceof Error ? err.message : String(err))
      throw err
    } finally {
      bootPromise = null
    }
  })()
  return bootPromise
}

export async function hibernateAlpine(): Promise<void> {
  if (idleTimer) {
    clearTimeout(idleTimer)
    idleTimer = null
  }
  if (!emulator) return
  try {
    const state = await emulator.save_state()
    snapshotBytes = await compressGzip(state)
  } catch (err) {
    setStatus("error", err instanceof Error ? err.message : String(err))
    return
  }
  try { await emulator.destroy() } catch { /* ignore */ }
  emulator = null
  capture = null
  setStatus("hibernated")
}

export async function resetAlpine(): Promise<void> {
  if (idleTimer) clearTimeout(idleTimer)
  idleTimer = null
  if (emulator) {
    try { await emulator.destroy() } catch { /* ignore */ }
  }
  emulator = null
  snapshotBytes = null
  capture = null
  syncedFiles = new Map()
  syncedDirs = new Set()
  setStatus("idle")
}

function scheduleHibernate() {
  if (idleTimer) clearTimeout(idleTimer)
  idleTimer = setTimeout(() => { void hibernateAlpine() }, IDLE_HIBERNATE_MS)
}

function queueTask<T>(fn: () => Promise<T>): Promise<T> {
  const next = queue.then(fn, fn)
  queue = next.then(() => undefined, () => undefined)
  return next
}

function shellQuote(s: string): string {
  return "'" + s.replace(/'/g, "'\\''") + "'"
}

async function execRaw(command: string, timeoutMs = DEFAULT_CMD_TIMEOUT_MS): Promise<{ stdout: string; exitCode: number }> {
  if (!emulator) throw new Error("Alpine VM is not running")
  if (capture) throw new Error("Alpine VM serial port is busy")
  const token = Math.random().toString(36).slice(2, 10)
  const begin = `@@NB${token}@@`
  const end = `@@NE${token}@@`
  const wrapped = `printf '\\n%s\\n' ${shellQuote(begin)}\n${command}\nprintf '\\n%s:%d\\n' ${shellQuote(end)} $?\n`
  const raw = await new Promise<string>((resolve, reject) => {
    const timer = setTimeout(() => {
      if (capture && capture.end === end) capture = null
      try { emulator?.serial0_send("\u0003") } catch { /* ignore */ }
      reject(new Error(`Alpine command timed out after ${timeoutMs}ms (time limit: max ${timeoutMs}ms)`))
    }, timeoutMs)
    capture = { end, text: "", resolve, reject, timer }
    try {
      emulator.serial0_send(wrapped)
    } catch (err) {
      clearTimeout(timer)
      capture = null
      reject(err instanceof Error ? err : new Error(String(err)))
    }
  })
  const clean = stripAnsi(raw).replace(/\r\n/g, "\n").replace(/\r/g, "\n")
  const bIdx = clean.indexOf(begin)
  const eIdx = clean.indexOf(end, bIdx + begin.length)
  let body = clean.slice(bIdx >= 0 ? bIdx + begin.length : 0, eIdx >= 0 ? eIdx : clean.length)
  body = body.split("\n").filter((line) => !/^~ # ?$/.test(line.trim())).join("\n")
  if (body.startsWith("\n")) body = body.slice(1)
  if (body.endsWith("\n")) body = body.slice(0, -1)
  let exitCode = 0
  if (eIdx >= 0) {
    const tail = clean.slice(eIdx + end.length)
    const m = tail.match(/^\s*:(\d+)/)
    if (m) exitCode = Number(m[1])
  }
  return { stdout: body, exitCode }
}

function vfsList(dir: string): { name: string; path: string; is_dir: boolean; size: number }[] {
  const os = osApi()
  if (!os?.filesList) return []
  const res = os.filesList(dir)
  if (!res?.ok) return []
  try {
    const parsed = JSON.parse(String(res.data ?? "[]"))
    return Array.isArray(parsed) ? parsed : []
  } catch {
    return []
  }
}

function vfsRead(path: string): string | null {
  const os = osApi()
  if (!os?.fileRead) return null
  const res = os.fileRead(path)
  if (!res?.ok) return null
  return String(res.data ?? "")
}

function collectVFSFiles(dir: string, files: Record<string, string>, dirs: Set<string>) {
  dirs.add(dir)
  for (const entry of vfsList(dir)) {
    const path = entry.path || (dir === "/" ? `/${entry.name}` : `${dir}/${entry.name}`)
    if (entry.is_dir) {
      collectVFSFiles(path, files, dirs)
    } else if (!path.endsWith(".b64")) {
      const content = vfsRead(path)
      if (content !== null) files[path] = content
    }
  }
}

function snapshotVFS(): { files: Record<string, string>; dirs: Set<string> } {
  const files: Record<string, string> = {}
  const dirs = new Set<string>()
  for (const root of SYNC_ROOTS) collectVFSFiles(root, files, dirs)
  return { files, dirs }
}

async function syncVFSIntoVM(): Promise<string[]> {
  const warnings: string[] = []
  if (!emulator) return warnings
  const { files, dirs } = snapshotVFS()
  // Create missing directories in the guest 9p filesystem.
  const newDirs = Array.from(dirs).filter((d) => !syncedDirs.has(d) && d !== "/")
  if (newDirs.length > 0) {
    const cmd = "mkdir -p " + newDirs.map(shellQuote).join(" ")
    await execRaw(cmd, 10000)
    newDirs.forEach((d) => syncedDirs.add(d))
  }
  // Remove files deleted from the VFS.
  const removed = Array.from(syncedFiles.keys()).filter((p) => !(p in files))
  if (removed.length > 0) {
    await execRaw("rm -f " + removed.map(shellQuote).join(" "), 10000)
    removed.forEach((p) => syncedFiles.delete(p))
  }
  // Upload changed/new files through the v86 9p host filesystem API.
  for (const [path, content] of Object.entries(files)) {
    if (SKIP_GUEST_FILES.has(path)) continue
    if (syncedFiles.get(path) === content) continue
    try {
      await emulator.create_file(path, new TextEncoder().encode(content))
      syncedFiles.set(path, content)
    } catch (err) {
      warnings.push(`sync-in ${path}: ${err instanceof Error ? err.message : String(err)}`)
    }
  }
  return warnings
}

async function syncVMIntoVFS(): Promise<string[]> {
  const warnings: string[] = []
  const os = osApi()
  if (!emulator || !os?.fileWrite) return warnings
  // List files in workspace (bind mount) and the other synced 9p roots.
  const findCmd = "find /workspace /mnt/host/home /mnt/host/etc /mnt/host/prompts /mnt/host/skills /mnt/host/tmp -type f 2>/dev/null"
  let listOut = ""
  try {
    const res = await execRaw(findCmd, 15000)
    listOut = res.stdout
  } catch (err) {
    warnings.push(`sync-out find: ${err instanceof Error ? err.message : String(err)}`)
    return warnings
  }
  const guestPaths = new Set<string>()
  for (const line of listOut.split("\n")) {
    const trimmed = line.trim()
    if (!trimmed) continue
    let vfsPath = trimmed
    if (trimmed.startsWith("/mnt/host/")) vfsPath = trimmed.slice("/mnt/host".length)
    if (!SYNC_ROOTS.some((r) => vfsPath === r || vfsPath.startsWith(r + "/"))) continue
    if (vfsPath.endsWith(".b64")) continue
    guestPaths.add(vfsPath)
    try {
      const bytes: Uint8Array = await emulator.read_file(vfsPath)
      let content: string
      try {
        content = new TextDecoder("utf-8", { fatal: true }).decode(bytes)
      } catch {
        warnings.push(`sync-out ${vfsPath}: binary/non-UTF8 file not mirrored to VFS`)
        continue
      }
      const existing = vfsRead(vfsPath)
      if (existing !== content) {
        const res = os.fileWrite(vfsPath, content)
        if (res && res.ok === false) {
          warnings.push(`sync-out ${vfsPath}: ${res.error || "write failed"}`)
        } else {
          syncedFiles.set(vfsPath, content)
        }
      }
    } catch (err) {
      warnings.push(`sync-out ${vfsPath}: ${err instanceof Error ? err.message : String(err)}`)
    }
  }
  // Delete VFS files removed inside the VM.
  const before = snapshotVFS().files
  for (const path of Object.keys(before)) {
    if (!guestPaths.has(path)) {
      try { os.fileDelete?.(path) } catch { /* ignore */ }
      syncedFiles.delete(path)
    }
  }
  return warnings
}

export interface AlpineRunResult {
  stdout: string
  stderr: string
  exitCode: number
}

export function runAlpineCommand(command: string, timeoutMs = DEFAULT_CMD_TIMEOUT_MS): Promise<AlpineRunResult> {
  return queueTask(async () => {
    await ensureVM()
    const inWarnings = await syncVFSIntoVM()
    const res = await execRaw(command, timeoutMs || DEFAULT_CMD_TIMEOUT_MS)
    const outWarnings = await syncVMIntoVFS()
    scheduleHibernate()
    const warnings = [...inWarnings, ...outWarnings]
    return { stdout: res.stdout, stderr: warnings.length ? warnings.join("\n") + "\n" : "", exitCode: res.exitCode }
  })
}

export function runAlpineBinaryFile(data: Uint8Array, name: string, args: string[], timeoutMs = 60000): Promise<AlpineRunResult> {
  return queueTask(async () => {
    await ensureVM()
    const inWarnings = await syncVFSIntoVM()
    const safeName = (name || "program").replace(/[^\w.-]/g, "_")
    const guestPath = `/workspace/${safeName}`
    try {
      await emulator.create_file(guestPath, data)
    } catch (err) {
      throw new Error(`cannot upload ${name}: ${err instanceof Error ? err.message : String(err)}`)
    }
    const argStr = args.map(shellQuote).join(" ")
    const cmd = `chmod +x ${shellQuote(guestPath)} && ${shellQuote(guestPath)}${argStr ? " " + argStr : ""}`
    const res = await execRaw(cmd, timeoutMs)
    const outWarnings = await syncVMIntoVFS()
    scheduleHibernate()
    const warnings = [...inWarnings, ...outWarnings]
    return { stdout: res.stdout, stderr: warnings.length ? warnings.join("\n") + "\n" : "", exitCode: res.exitCode }
  })
}
