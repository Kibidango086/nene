"use client"

export type LKLStatus = "idle" | "booting" | "running" | "hibernated" | "error"
type StatusListener = (status: LKLStatus, detail?: string) => void

const LKL_BASE = "/lkl"
const IDLE_HIBERNATE_MS = 20000
const SYNC_ROOTS = ["/workspace", "/home", "/tmp", "/etc", "/prompts", "/skills"]
const SKIP_PREFIXES = ["/var/", "/proc/", "/sys/", "/dev/"]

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

function decodeMaybeDataURL(raw: string): string {
  if (!raw.startsWith("data:")) return raw
  const comma = raw.indexOf(",")
  if (comma < 0) return raw
  const meta = raw.slice(5, comma)
  const payload = raw.slice(comma + 1)
  try {
    if (meta.includes(";base64")) {
      const bin = atob(payload)
      const bytes = new Uint8Array(bin.length)
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
      return new TextDecoder().decode(bytes)
    }
    return decodeURIComponent(payload)
  } catch {
    return raw
  }
}

let lklModule: any = null
let instance: any = null
let shell: any = null
let epkg: any = null
let snapshot: any = null
let status: LKLStatus = "idle"
let statusDetail = ""
let idleTimer: ReturnType<typeof setTimeout> | null = null
let queue: Promise<unknown> = Promise.resolve()
const statusListeners = new Set<StatusListener>()
let kernelVersion = ""

function setStatus(next: LKLStatus, detail = "") {
  status = next
  statusDetail = detail
  statusListeners.forEach((cb) => {
    try { cb(status, detail) } catch { /* ignore */ }
  })
}

export function getLKLStatus(): { status: LKLStatus; detail: string; kernelVersion: string; hasSnapshot: boolean } {
  return { status, detail: statusDetail, kernelVersion, hasSnapshot: snapshot !== null }
}

export function subscribeLKLStatus(cb: StatusListener): () => void {
  statusListeners.add(cb)
  return () => { statusListeners.delete(cb) }
}

export function isLKLCrossOriginIsolated(): boolean {
  return typeof crossOriginIsolated !== "undefined" && crossOriginIsolated === true
}

async function loadLKLModule(): Promise<any> {
  if (lklModule) return lklModule
  if (!isLKLCrossOriginIsolated() || typeof SharedArrayBuffer === "undefined") {
    throw new Error("LKL requires SharedArrayBuffer (Cross-Origin-Opener-Policy: same-origin and Cross-Origin-Embedder-Policy: credentialless headers).")
  }
  const url = `${LKL_BASE}/index.js`
  lklModule = await import(/* webpackIgnore: true */ url)
  return lklModule
}

function vfsFileList(dir: string): { name: string; path: string; is_dir: boolean; size: number }[] {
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
  return decodeMaybeDataURL(String(res.data ?? ""))
}

function collectVFSFiles(ref: Record<string, string>, dir: string, dirs?: Set<string>) {
  dirs?.add(dir)
  for (const entry of vfsFileList(dir)) {
    const path = entry.path || (dir === "/" ? `/${entry.name}` : `${dir}/${entry.name}`)
    if (entry.is_dir) {
      collectVFSFiles(ref, path, dirs)
    } else if (!path.endsWith(".b64")) {
      const content = vfsRead(path)
      if (content !== null) ref[path] = content
    }
  }
}

function snapshotVFS(dirs?: Set<string>): Record<string, string> {
  const ref: Record<string, string> = {}
  for (const root of SYNC_ROOTS) collectVFSFiles(ref, root, dirs)
  return ref
}

function collectLKLFiles(linux: any, dir: string, out: Record<string, string>, seen: Set<string>): Promise<void> {
  return (async () => {
    let entries: { name: string; isDirectory: boolean }[] = []
    try {
      entries = await linux.readdir(dir)
    } catch {
      return
    }
    for (const e of entries) {
      if (e.name === "." || e.name === "..") continue
      const full = dir === "/" ? `/${e.name}` : `${dir}/${e.name}`
      if (SKIP_PREFIXES.some((p) => full.startsWith(p))) continue
      if (e.isDirectory) {
        await collectLKLFiles(linux, full, out, seen)
      } else {
        seen.add(full)
        try {
          const bytes: Uint8Array = await linux.readBinary(full)
          if (bytes.length > 8 * 1024 * 1024) continue
          out[full] = new TextDecoder().decode(bytes)
        } catch { /* skip unreadable */ }
      }
    }
  })()
}

async function syncVFSInto(linux: any): Promise<string[]> {
  const warnings: string[] = []
  const dirs = new Set<string>()
  for (const root of SYNC_ROOTS) dirs.add(root)
  const files = snapshotVFS(dirs)
  const orderedDirs = Array.from(dirs).sort((a, b) => a.split("/").length - b.split("/").length)
  for (const dir of orderedDirs) {
    try { await linux.mkdir(dir) } catch { /* exists */ }
  }
  // Reconcile both ways: remove files that exist in the LKL filesystem but no
  // longer exist in the Go VFS (deleted from the web shell while asleep).
  const existing: Record<string, string> = {}
  const seen = new Set<string>()
  for (const root of SYNC_ROOTS) await collectLKLFiles(linux, root, existing, seen)
  for (const path of Object.keys(existing)) {
    if (!(path in files)) {
      try { await linux.rm(path, false) } catch { /* ignore */ }
    }
  }
  for (const [path, content] of Object.entries(files)) {
    if (SKIP_PREFIXES.some((p) => path.startsWith(p))) continue
    try {
      const slash = path.lastIndexOf("/")
      if (slash > 0) {
        try { await linux.mkdir(path.slice(0, slash)) } catch { /* exists */ }
      }
      await linux.writeFile(path, content)
    } catch (err) {
      warnings.push(`sync-in ${path}: ${err instanceof Error ? err.message : String(err)}`)
    }
  }
  return warnings
}

async function syncLKLBack(linux: any): Promise<string[]> {
  const warnings: string[] = []
  const os = osApi()
  if (!os?.fileWrite) return warnings
  const current: Record<string, string> = {}
  const seen = new Set<string>()
  for (const root of SYNC_ROOTS) await collectLKLFiles(linux, root, current, seen)
  const before = snapshotVFS()
  for (const [path, content] of Object.entries(current)) {
    if (before[path] !== content) {
      const res = os.fileWrite(path, content)
      if (res && res.ok === false) {
        warnings.push(`sync-out ${path}: ${res.error || "write failed"} (kept out of VFS; removed from LKL view)`)
        try { await linux.rm(path, false) } catch { /* ignore */ }
      }
    }
  }
  for (const path of Object.keys(before)) {
    if (!seen.has(path) && !path.endsWith(".b64")) {
      try { os.fileDelete?.(path) } catch { /* ignore */ }
    }
  }
  return warnings
}

function attachEpkg(linux: any, mod: any, sh: any) {
  try {
    if (!mod?.Epkg || !sh) return
    const fetchBound = (input: string, init?: RequestInit) => window.fetch(input, init)
    const pkg = new mod.Epkg(linux, fetchBound)
    epkg = pkg
    const init = (async () => {
      try {
        if (mod.epkgDemoRegistry) await pkg.loadRegistry(mod.epkgDemoRegistry())
        await pkg.refresh?.()
      } catch { /* registry optional */ }
    })()
    sh.epkg = {
      list: () => pkg.list?.() ?? [],
      available: (q = "") => pkg.available?.(q) ?? [],
      install: async (name: string, log: (l: string) => void) => {
        await init
        return await pkg.install(name, log)
      },
      remove: async (name: string) => {
        await init
        return await pkg.remove(name)
      },
      run: async (name: string, argv: string[]) => {
        await init
        return await pkg.run(name, argv)
      },
    }
    void init
  } catch { /* epkg is optional */ }
}

function scheduleHibernate() {
  if (idleTimer) clearTimeout(idleTimer)
  idleTimer = setTimeout(() => {
    void hibernateLKL()
  }, IDLE_HIBERNATE_MS)
}

async function wakeLKL(): Promise<{ linux: any; shell: any }> {
  if (idleTimer) {
    clearTimeout(idleTimer)
    idleTimer = null
  }
  if (instance && shell) return { linux: instance, shell }
  setStatus("booting")
  try {
    const mod = await loadLKLModule()
    const config = { memory: 64, wasmBinary: `${LKL_BASE}/lkl.js` }
    if (snapshot) {
      instance = await mod.Linux.restore(snapshot, config)
      snapshot = null
    } else {
      instance = await mod.Linux.create(config)
    }
    kernelVersion = String(instance.getKernelVersion?.() ?? "")
    await syncVFSInto(instance)
    shell = instance.shellSession({ cwd: "/workspace", env: { PATH: "/usr/bin:/bin", HOME: "/root" } })
    attachEpkg(instance, mod, shell)
    setStatus("running")
    scheduleHibernate()
    return { linux: instance, shell }
  } catch (err) {
    instance = null
    shell = null
    setStatus("error", err instanceof Error ? err.message : String(err))
    throw err
  }
}

export async function hibernateLKL(): Promise<void> {
  if (idleTimer) {
    clearTimeout(idleTimer)
    idleTimer = null
  }
  if (!instance) return
  try {
    await syncLKLBack(instance)
    snapshot = await instance.snapshot({ maxBytes: 64 * 1024 * 1024, exclude: ["/proc", "/sys", "/dev", "/run"] })
  } catch { /* keep running if snapshot fails */ return }
  try { await instance.shutdown() } catch { /* ignore */ }
  instance = null
  shell = null
  epkg = null
  setStatus("hibernated")
}

export async function resetLKL(): Promise<void> {
  if (idleTimer) clearTimeout(idleTimer)
  idleTimer = null
  if (instance) {
    try { await instance.shutdown() } catch { /* ignore */ }
  }
  instance = null
  shell = null
  epkg = null
  snapshot = null
  kernelVersion = ""
  setStatus("idle")
}

function queueTask<T>(fn: () => Promise<T>): Promise<T> {
  const next = queue.then(fn, fn)
  queue = next.then(() => undefined, () => undefined)
  return next
}

export interface LKLRunResult {
  stdout: string
  stderr: string
  exitCode: number
}

export function runLKLCommand(command: string, _timeoutMs?: number): Promise<LKLRunResult> {
  return queueTask(async () => {
    const { linux, shell: sh } = await wakeLKL()
    const inWarnings = await syncVFSInto(linux)
    const r = await sh.run(command)
    const warnings = await syncLKLBack(linux)
    scheduleHibernate()
    const all = [...inWarnings, ...warnings]
    const extra = all.length ? all.join("\n") + "\n" : ""
    return { stdout: String(r.stdout ?? ""), stderr: String(r.stderr ?? "") + extra, exitCode: Number(r.exitCode ?? 0) }
  })
}

export function runLKLBinaryFile(data: Uint8Array, name: string, args: string[]): Promise<LKLRunResult> {
  return queueTask(async () => {
    const { linux, shell: sh } = await wakeLKL()
    const inWarnings = await syncVFSInto(linux)
    const safeName = (name || "program").replace(/[^\w.-]/g, "_")
    const target = `/tmp/${safeName}`
    await linux.writeFile(target, data)
    const argStr = args.map((a) => `'${a.replace(/'/g, "'\\''")}'`).join(" ")
    const r = await sh.run(`${target}${argStr ? " " + argStr : ""}`)
    const warnings = await syncLKLBack(linux)
    scheduleHibernate()
    const all = [...inWarnings, ...warnings]
    const extra = all.length ? all.join("\n") + "\n" : ""
    return { stdout: String(r.stdout ?? ""), stderr: String(r.stderr ?? "") + extra, exitCode: Number(r.exitCode ?? 0) }
  })
}

export function getLKLShellState(): { cwd?: string; status: LKLStatus } {
  return { cwd: shell?.state?.cwd, status }
}
