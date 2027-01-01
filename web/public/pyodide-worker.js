"use strict";

const PYODIDE_VERSION = "0.28.3";
const PYODIDE_BASE = `https://cdn.jsdelivr.net/pyodide/v${PYODIDE_VERSION}/full/`;
const PYODIDE_JS_SRI = "sha384-4X7gSPzQ4pHfjTE5aBEPJAQcHu55sciq+NWO3OUOZ3zHSJhn4te9CBjUyRSr+nei";
const PY_MAX_MOUNT_FILE = 8 * 1024 * 1024;
const PY_MAX_MOUNT_TOTAL = 24 * 1024 * 1024;
const PY_MAX_SYNC_FILE = 8 * 1024 * 1024;
const VFS_SCAN_ROOTS = ["/workspace", "/home", "/etc", "/prompts", "/skills", "/var", "/tmp"];

let pyodide = null;
let pyodidePromise = null;
let pyodideHome = null;
let mountedVfsHashes = new Map();

function b64ToBytes(b64) {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function bytesToB64(bytes) {
  let bin = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  return btoa(bin);
}

async function sha384Base64(bytes) {
  const digest = await crypto.subtle.digest("SHA-384", bytes);
  let bin = "";
  const arr = new Uint8Array(digest);
  for (let i = 0; i < arr.length; i++) bin += String.fromCharCode(arr[i]);
  return "sha384-" + btoa(bin);
}

async function loadPyodideRuntime() {
  if (pyodide) return pyodide;
  if (pyodidePromise) return pyodidePromise;
  pyodidePromise = (async () => {
    const res = await fetch(`${PYODIDE_BASE}pyodide.js`);
    if (!res.ok) throw new Error(`failed to fetch pyodide.js (${res.status})`);
    const buf = await res.arrayBuffer();
    const actual = await sha384Base64(buf);
    if (actual !== PYODIDE_JS_SRI) throw new Error("pyodide.js integrity check failed");
    const url = URL.createObjectURL(new Blob([buf], { type: "text/javascript" }));
    try {
      self.importScripts(url);
    } finally {
      URL.revokeObjectURL(url);
    }
    if (typeof self.loadPyodide !== "function") throw new Error("loadPyodide unavailable");
    pyodide = await self.loadPyodide({ indexURL: PYODIDE_BASE });
    try {
      // Harden the interpreter boundary: remove bridge modules from sys.modules.
      pyodide.runPython("import sys; sys.modules.pop('js', None); sys.modules.pop('pyodide_js', None)");
    } catch { /* ignore */ }
    return pyodide;
  })().catch((err) => {
    pyodidePromise = null;
    throw err;
  });
  return pyodidePromise;
}

function resetRuntime() {
  try { pyodide?.runPython("import sys; sys.modules.clear()"); } catch { /* ignore */ }
  pyodide = null;
  pyodidePromise = null;
  pyodideHome = null;
  mountedVfsHashes = new Map();
}

function pyIsDir(FS, path) {
  try {
    const st = FS.stat(path);
    return (st.mode & 0o170000) === 0o040000;
  } catch {
    return false;
  }
}

function mountVfsIntoPyodide(py, snapshot) {
  const FS = py.FS;
  const warnings = [];
  for (const dir of ["/workspace", "/home", "/etc", "/prompts", "/skills", "/var", "/tmp", "/pyodide-tmp", "/vfs"]) {
    try { FS.mkdirTree(dir); } catch { /* ignore */ }
  }
  for (const path of Array.from(mountedVfsHashes.keys())) {
    if (!(path in snapshot)) {
      try { FS.unlink(path); } catch { /* ignore */ }
      mountedVfsHashes.delete(path);
    }
  }
  let mountedTotal = 0;
  for (const hash of mountedVfsHashes.values()) mountedTotal += hash.length;
  for (const [vfsPath, b64] of Object.entries(snapshot)) {
    if (mountedVfsHashes.get(vfsPath) === b64) continue;
    const decodedSize = Math.floor((b64.length * 3) / 4);
    if (decodedSize > PY_MAX_MOUNT_FILE) {
      warnings.push(`python: skipped ${vfsPath} (${decodedSize} bytes exceeds ${PY_MAX_MOUNT_FILE} byte mount limit)`);
      continue;
    }
    if (mountedTotal + b64.length > PY_MAX_MOUNT_TOTAL) {
      warnings.push(`python: skipped ${vfsPath} (VFS mount budget ${PY_MAX_MOUNT_TOTAL} bytes exceeded)`);
      continue;
    }
    const slash = vfsPath.lastIndexOf("/");
    const parent = slash > 0 ? vfsPath.slice(0, slash) : "/";
    try { FS.mkdirTree(parent); } catch { /* ignore */ }
    try {
      FS.writeFile(vfsPath, b64ToBytes(b64));
      mountedVfsHashes.set(vfsPath, b64);
      mountedTotal += b64.length;
    } catch (err) {
      warnings.push(`python: mount ${vfsPath} failed: ${err instanceof Error ? err.message : String(err)}`);
    }
  }
  return warnings;
}

function collectVfsChanges(py, snapshot) {
  const FS = py.FS;
  const files = {};
  const warnings = [];
  const seen = new Set();
  const walk = (dir) => {
    let entries = [];
    try { entries = FS.readdir(dir); } catch { return; }
    for (const name of entries) {
      if (name === "." || name === "..") continue;
      const full = dir === "/" ? "/" + name : dir + "/" + name;
      if (pyodideHome && (full === pyodideHome || full.startsWith(pyodideHome + "/"))) continue;
      if (pyIsDir(FS, full)) {
        walk(full);
      } else if (VFS_SCAN_ROOTS.some((root) => full === root || full.startsWith(root + "/"))) {
        seen.add(full);
        try {
          const st = FS.stat(full);
          if (st.size > PY_MAX_SYNC_FILE) {
            warnings.push(`python: not synced ${full} (${st.size} bytes exceeds ${PY_MAX_SYNC_FILE} byte sync limit)`);
            continue;
          }
          const bytes = FS.readFile(full);
          const b64 = bytesToB64(bytes);
          if (snapshot[full] !== b64) files[full] = b64;
        } catch (err) {
          warnings.push(`python: read ${full} failed: ${err instanceof Error ? err.message : String(err)}`);
        }
      }
    }
  };
  for (const root of VFS_SCAN_ROOTS) walk(root);
  const deleted = [];
  for (const path of Object.keys(snapshot)) {
    if (!seen.has(path)) deleted.push(path);
  }
  return { files, deleted, warnings };
}

self.onmessage = async (ev) => {
  const msg = ev.data;
  if (!msg || msg.type !== "run") return;
  const { id, code, stdin = "", argvJSON = "[]", filename = "<stdin>", filesJSON = "{}" } = msg;
  try {
    const py = await loadPyodideRuntime();
    if (pyodideHome === null) {
      try { pyodideHome = String(py.runPython("import os; os.path.expanduser('~')")); } catch { pyodideHome = ""; }
    }
    let argv = [];
    try { argv = JSON.parse(argvJSON || "[]"); } catch { argv = []; }
    let snapshot = {};
    try { snapshot = JSON.parse(filesJSON || "{}"); } catch { snapshot = {}; }
    const mountWarnings = mountVfsIntoPyodide(py, snapshot);
    const wrapper = `
import sys, io, contextlib, traceback, os
sys.argv = ${JSON.stringify(argv)}
sys.stdin = io.StringIO(${JSON.stringify(stdin)})
os.environ["NENE_VFS_TMP"] = "/tmp"
os.environ["TMPDIR"] = "/pyodide-tmp"
os.environ["TEMP"] = "/pyodide-tmp"
os.environ["TMP"] = "/pyodide-tmp"
try:
    os.makedirs("/pyodide-tmp", exist_ok=True)
except Exception:
    pass
try:
    import tempfile
    tempfile.tempdir = "/pyodide-tmp"
except Exception:
    pass
try:
    os.chdir("/workspace")
except Exception:
    pass
_out = io.StringIO()
_err = io.StringIO()
_exit_code = 0
with contextlib.redirect_stdout(_out), contextlib.redirect_stderr(_err):
    try:
        exec(compile(${JSON.stringify(code)}, ${JSON.stringify(filename || "<stdin>")}, "exec"), {"__name__": "__main__", "__file__": ${JSON.stringify(filename || "<stdin>")}})
    except SystemExit as e:
        if isinstance(e.code, int):
            _exit_code = e.code
        elif e.code is not None:
            _err.write(str(e.code) + "\\n")
            _exit_code = 1
    except BaseException:
        traceback.print_exc()
        _exit_code = 1
`;
    try {
      await py.runPythonAsync(wrapper);
    } catch (err) {
      const m = err instanceof Error ? err.message : String(err);
      if (/out of memory|OOM|Cannot allocate|Aborted|memory access out of bounds|RuntimeError: memory|allocation failed/i.test(m)) {
        resetRuntime();
        self.postMessage({ id, ok: false, oom: true, error: `Python 实例因内存不足已重置（OOM），请重试或缩小文件。原始错误: ${m}` });
        return;
      }
      self.postMessage({ id, ok: false, error: m });
      return;
    }
    const stdout = String(py.runPython("_out.getvalue()"));
    const stderr = String(py.runPython("_err.getvalue()"));
    const exitCode = Number(py.runPython("_exit_code") || 0);
    const changes = collectVfsChanges(py, snapshot);
    const warnings = [...mountWarnings, ...changes.warnings];
    self.postMessage({
      id,
      ok: true,
      stdout,
      stderr: stderr + (warnings.length ? warnings.join("\n") + "\n" : ""),
      exitCode,
      files: changes.files,
      deleted: changes.deleted,
    });
  } catch (err) {
    self.postMessage({ id, ok: false, error: err instanceof Error ? err.message : String(err) });
  }
};
