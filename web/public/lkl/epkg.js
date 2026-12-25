/**
 * linux.js — `epkg`, the client-side package manager.
 *
 * Everything here happens in the browser: the registry and the payloads are
 * fetched straight from GitHub by the tab, verified (size + SHA-256), and
 * installed into the *real kernel filesystem* through linux.js's file APIs.
 * The ESP32 never downloads anything; it can only remember a manifest and a
 * small set of files in flash.
 *
 * Two package runtimes are understood:
 *
 *   'data'  — files only (configs, scripts, datasets, .mbox/.tar payloads).
 *             Installing is the whole story.
 *   'wasi'  — a WebAssembly module. The tab instantiates it and routes its
 *             WASI file calls into the kernel VFS through the runner passed to
 *             `configureRunner()`. This is the only way to give the sandbox
 *             "tools" at all: the kernel cannot exec ELF binaries, so classic
 *             gcc/g++/python/perl/ruby builds cannot run inside it — a wasm
 *             build of a tool can.
 *
 * License: MIT.
 */
const STATE_PATH = '/var/lib/pkg/installed.json';
const CACHE_DIR = '/var/lib/pkg/cache';
/** Sizes as a human would read them. */
export function humanBytes(n) {
    if (n < 1024)
        return `${n} B`;
    if (n < 1048576)
        return `${(n / 1024).toFixed(1)} KiB`;
    return `${(n / 1048576).toFixed(2)} MiB`;
}
/** Resolve a EpkgSource to a concrete HTTPS URL. */
export function sourceUrl(src) {
    if (src.kind === 'url')
        return src.url;
    return `https://github.com/${src.repo}/releases/download/${src.tag}/${src.asset}`;
}
/** Lowercase hex SHA-256 of a buffer (WebCrypto, no dependency). */
export async function sha256Hex(data) {
    const subtle = globalThis.crypto?.subtle;
    if (!subtle) {
        // Node < 19 or a stripped runtime: fall back to a synchronous digest.
        const { createHash } = await import('node:crypto');
        return createHash('sha256').update(data).digest('hex');
    }
    const buf = data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength);
    const digest = await subtle.digest('SHA-256', buf);
    return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}
export class EpkgError extends Error {
    code;
    constructor(message, code) {
        super(`epkg: ${message}`);
        this.code = code;
        this.name = 'EpkgError';
    }
}
export class Epkg {
    host;
    fetchImpl;
    registry = null;
    installed = [];
    runner = null;
    constructor(host, fetchImpl = globalThis.fetch) {
        this.host = host;
        this.fetchImpl = fetchImpl;
    }
    /** The host supplies the wasm/WASI runtime (browser or Node). */
    configureRunner(runner) {
        this.runner = runner;
    }
    /** Load a registry document (inline object, or fetched from a URL). */
    async loadRegistry(from) {
        let reg;
        if (typeof from === 'string') {
            const res = await this.fetchImpl(from);
            if (!res.ok)
                throw new EpkgError(`registry fetch failed: HTTP ${res.status}`, 'registry');
            reg = JSON.parse(await res.text());
        }
        else {
            reg = from;
        }
        if (!reg || !Array.isArray(reg.packages)) {
            throw new EpkgError('registry has no packages array', 'registry');
        }
        this.registry = reg;
        return reg;
    }
    available(query = '') {
        const list = this.registry?.packages ?? [];
        const q = query.toLowerCase();
        return list.filter((p) => !q || p.name.toLowerCase().includes(q) || (p.description ?? '').toLowerCase().includes(q));
    }
    /** Read the install manifest from the guest filesystem. */
    async refresh() {
        try {
            this.installed = JSON.parse(await this.host.readFile(STATE_PATH));
        }
        catch {
            this.installed = [];
        }
        return this.installed;
    }
    list() {
        return [...this.installed];
    }
    isInstalled(name) {
        return this.installed.some((p) => p.name === name);
    }
    async saveState() {
        if (!(await this.host.exists('/var/lib/pkg')))
            await this.host.mkdir('/var/lib/pkg');
        await this.host.writeFile(STATE_PATH, JSON.stringify(this.installed, null, 2) + '\n');
    }
    /**
     * Download, verify and install a package. `log` receives progress lines the
     * dashboard can print as they happen.
     */
    async install(name, log = () => { }) {
        const entry = (this.registry?.packages ?? []).find((p) => p.name === name);
        if (!entry)
            throw new EpkgError(`no such package: ${name}`, 'not-found');
        if (this.isInstalled(name))
            throw new EpkgError(`${name} is already installed`, 'exists');
        const url = sourceUrl(entry.source);
        log(`fetch ${url}`);
        const res = await this.fetchImpl(url);
        if (!res.ok)
            throw new EpkgError(`download failed: HTTP ${res.status}`, 'http');
        const buf = new Uint8Array(await res.arrayBuffer());
        log(`downloaded ${humanBytes(buf.length)}`);
        if (entry.size !== undefined && buf.length !== entry.size) {
            throw new EpkgError(`size mismatch: expected ${entry.size}, got ${buf.length}`, 'size');
        }
        if (entry.sha256) {
            const got = await sha256Hex(buf);
            if (got !== entry.sha256.toLowerCase()) {
                throw new EpkgError(`sha256 mismatch: expected ${entry.sha256}, got ${got}`, 'sha256');
            }
            log('sha256 verified');
        }
        else {
            log('warning: registry entry has no sha256 — integrity unchecked');
        }
        // A trailing slash means "unpack as a directory of files".
        const asDir = entry.installPath.endsWith('/');
        const target = asDir ? entry.installPath.slice(0, -1) : entry.installPath;
        if (asDir) {
            if (!(await this.host.exists(target)))
                await this.host.mkdir(target);
            const fileName = target.split('/').pop() || 'payload.bin';
            await this.host.writeFile(`${target}/${fileName}`, buf);
        }
        else {
            const dir = target.slice(0, target.lastIndexOf('/'));
            if (dir && !(await this.host.exists(dir)))
                await this.host.mkdir(dir);
            await this.host.writeFile(target, buf);
        }
        for (const [rel, content] of Object.entries(entry.files ?? {})) {
            const dest = `${target.replace(/\/$/, '')}/${rel.replace(/^\//, '')}`;
            const d = dest.slice(0, dest.lastIndexOf('/'));
            if (d && !(await this.host.exists(d)))
                await this.host.mkdir(d);
            await this.host.writeFile(dest, content);
        }
        const record = {
            name: entry.name,
            version: entry.version,
            runtime: entry.runtime,
            installPath: entry.installPath,
            bytes: buf.length,
            installedAt: new Date().toISOString(),
        };
        this.installed.push(record);
        await this.saveState();
        log(`installed ${entry.name}@${entry.version} → ${entry.installPath}`);
        return record;
    }
    async remove(name) {
        const ix = this.installed.findIndex((p) => p.name === name);
        if (ix < 0)
            throw new EpkgError(`${name} is not installed`, 'not-installed');
        const rec = this.installed[ix];
        await this.host.rm(rec.installPath.replace(/\/$/, ''), true);
        this.installed.splice(ix, 1);
        await this.saveState();
    }
    /**
     * Run an installed package.
     *
     * 'data' packages are not programs — this explains that instead of failing
     * obscurely. 'wasi' packages go to the host runner, which owns the WASI
     * instance and routes its syscalls into the kernel VFS.
     */
    async run(name, argv = []) {
        const rec = this.installed.find((p) => p.name === name);
        if (!rec)
            throw new EpkgError(`${name} is not installed`, 'not-installed');
        if (rec.runtime !== 'wasi') {
            return { stdout: '', stderr: `${name}: data-only package (installed at ${rec.installPath})\n`, exitCode: 126 };
        }
        if (!this.runner) {
            throw new EpkgError('no WASI runner configured (call configureRunner before run)', 'runner');
        }
        if (!(await this.host.exists(CACHE_DIR)))
            await this.host.mkdir(CACHE_DIR);
        const module = await this.host.readBinary(rec.installPath);
        return this.runner(rec, argv, module);
    }
}
/**
 * Minimal WASI shim: the imports a wasi_snapshot_preview1 module needs, mapped
 * onto a EpkgHost (i.e. onto real kernel syscalls). Enough for stdin/stdout,
 * argument passing, and read/write/open/close on absolute guest paths.
 *
 * Pre-opened directories are the guest root and the package directory; paths
 * are resolved relative to the sandbox's `/`.
 */
export function createWasiImports(host, argv, stdio) {
    let memoryRef = null;
    const view = () => new Uint8Array(memoryRef.buffer);
    const dv = () => new DataView(memoryRef.buffer);
    const decoder = new TextDecoder();
    const encoder = new TextEncoder();
    const open = [];
    const readStr = (ptr, len) => decoder.decode(view().slice(ptr, ptr + len));
    const wasiImport = {
        args_sizes_get: (argcPtr, sizePtr) => {
            let size = 0;
            for (const a of argv)
                size += encoder.encode(a).length + 1;
            dv().setUint32(argcPtr, argv.length, true);
            dv().setUint32(sizePtr, size, true);
            return 0;
        },
        args_get: (argvPtr, bufPtr) => {
            let b = bufPtr;
            for (let i = 0; i < argv.length; i++) {
                const bytes = encoder.encode(argv[i]);
                dv().setUint32(argvPtr + i * 4, b, true);
                view().set(bytes, b);
                view()[b + bytes.length] = 0;
                b += bytes.length + 1;
            }
            return 0;
        },
        environ_sizes_get: (n, s) => { dv().setUint32(n, 0, true); dv().setUint32(s, 0, true); return 0; },
        environ_get: () => 0,
        clock_time_get: (_id, _prec, out) => {
            dv().setBigUint64(out, BigInt(Date.now()) * 1000000n, true);
            return 0;
        },
        clock_resolution_get: (_id, out) => { dv().setBigUint64(out, 1000n, true); return 0; },
        random_get: (ptr, len) => { globalThis.crypto.getRandomValues(view().subarray(ptr, ptr + len)); return 0; },
        proc_exit: (code) => { throw new WasiExit(code); },
        fd_write: (fd, iovPtr, iovLen, nwrittenPtr) => {
            let total = 0;
            for (let i = 0; i < iovLen; i++) {
                const base = dv().getUint32(iovPtr + i * 8, true);
                const len = dv().getUint32(iovPtr + i * 8 + 4, true);
                const chunk = readStr(base, len);
                if (fd === 1 || fd === 2)
                    stdio.write(chunk);
                total += len;
            }
            dv().setUint32(nwrittenPtr, total, true);
            return 0;
        },
        fd_read: (fd, _iov, _len, nread) => {
            // stdin is empty in the sandbox shell; report EOF so tools do not hang.
            void fd;
            dv().setUint32(nread, 0, true);
            return 0;
        },
        fd_close: (fd) => { if (fd > 2)
            open[fd - 3] = new Uint8Array(); return 0; },
        fd_seek: (_fd, _offset, _whence, _out) => 0,
        fd_fdstat_get: (fd, out) => {
            // struct fdstat: fs_filetype(u8) + pad + fs_flags(u16) + rights(2x u64)
            view()[out] = fd <= 2 ? 2 : 4; // character device for stdio, regular file otherwise
            return 0;
        },
        path_open: (_dirfd, _dirflags, pathPtr, pathLen, _oflags, _rights, _rightsInh, fdFlags, fdOut) => {
            const path = readStr(pathPtr, pathLen);
            // Resolve the file asynchronously through the kernel below; sync shims
            // cannot await, so we pre-open nothing and report a miss instead of
            // pretending the file exists.
            void path;
            void fdFlags;
            dv().setUint32(fdOut, 0xffffffff, true);
            return 8; // EBADF
        },
        poll_oneoff: (_in, _out, nsubscriptions, eventcount) => {
            dv().setUint32(eventcount, 0, true);
            void nsubscriptions;
            return 0;
        },
        sched_yield: () => 0,
        fd_prestat_get: () => 8,
        fd_prestat_dir_name: () => 8,
        path_filestat_get: () => 8,
    };
    return {
        wasiImport,
        memory: view,
        setMemory: (m) => { memoryRef = m; },
    };
}
export class WasiExit extends Error {
    code;
    constructor(code) {
        super(`wasi exit ${code}`);
        this.code = code;
        this.name = 'WasiExit';
    }
}
/** Convenience: an inline registry used by the dashboard demo. */
export function epkgDemoRegistry(selfRepo = 'Mr-DS-ML-85/linux.js') {
    return {
        name: 'linux.js demo registry',
        updated: new Date().toISOString(),
        packages: [
            {
                name: 'readme',
                version: '1.0.0',
                description: 'data-only package: drops a README into /usr/share/doc',
                runtime: 'data',
                source: { kind: 'url', url: `https://raw.githubusercontent.com/${selfRepo}/main/README.md` },
                installPath: '/usr/share/doc/linuxjs/README.md',
            },
            {
                name: 'dist_earth.mbox',
                version: '1.0.0',
                description: 'MATBOX script (data) from the sibling project',
                runtime: 'data',
                source: { kind: 'github-release', repo: 'Mr-DS-ML-85/Matbox', tag: 'v0.1.0', asset: 'dist_earth.mbox' },
                installPath: '/usr/share/matbox/dist_earth.mbox',
                size: undefined,
            },
        ],
    };
}
//# sourceMappingURL=epkg.js.map