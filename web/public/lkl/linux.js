/**
 * linux.js — Public API.
 *
 * Wraps the LKL kernel running inside WebAssembly with a small,
 * sql.js-style API. License: MIT.
 */
import { LklAdapter } from './lkl-adapter.js';
import { WorkerAdapter } from './worker-adapter.js';
import { buildAgent } from './agent.js';
import { Shell } from './userland.js';
import { ElfProgram, prefetchView } from './elfloader.js';
const DEFAULTS = {
    memory: 128,
    commandTimeout: 30_000,
    bootTimeout: 60_000,
};
const MIN_MEM_MB = 32;
const MAX_MEM_MB = 4096;
/** A running Linux instance backed by the real Linux kernel inside WASM. */
export class Linux {
    /** Reusable userland shell (cwd/env persist between exec calls). */
    shell;
    adapter;
    config;
    startTime = 0;
    cmdCount = 0;
    _running = false;
    _kernelVersion;
    /** Kernel console output captured so far (see {@link kernelLog}). */
    consoleLog = '';
    /** Guest processes started by the built-in shell (the wasm-native model). */
    processes = [];
    nextPid = 100;
    constructor(adapter, config) {
        this.adapter = adapter;
        this.config = config;
    }
    /**
     * Create a new Linux instance.
     *
     * Boots the real Linux kernel (LKL compiled to WASM). Resolves once the
     * kernel has run all initcalls and mounted /proc, /sys, /dev, /tmp and
     * /run; the filesystem API is usable immediately. There is no guest
     * shell (see {@link ExecNotSupportedError}).
     */
    static async create(config = {}) {
        const cfg = { ...DEFAULTS, ...config };
        const memoryMb = Math.max(MIN_MEM_MB, Math.min(cfg.memory, MAX_MEM_MB));
        const injected = config.__adapter;
        // `worker: true` boots the kernel — module, heap and its pthread workers —
        // inside a dedicated Worker, so the calling thread never blocks.
        const adapter = injected
            ?? (cfg.worker
                ? new WorkerAdapter({ createWorker: cfg.createWorker, callTimeout: cfg.bootTimeout })
                : new LklAdapter());
        const linux = new Linux(adapter, cfg);
        try {
            const wasmSource = typeof cfg.wasmBinary === 'string' ? cfg.wasmBinary : undefined;
            await adapter.load(wasmSource);
            await adapter.boot(memoryMb, cfg.kernelCmdline, cfg.debug === true);
            linux.captureConsole();
        }
        catch (err) {
            cfg.onCrash?.(err);
            try {
                await adapter.shutdown();
            }
            catch { /* ignore */ }
            throw err;
        }
        linux.startTime = Date.now();
        linux._running = true;
        try {
            linux._kernelVersion = (await adapter.getKernelVersion()) ?? linux._kernelVersion;
        }
        catch { /* /proc not mounted yet — ignore */ }
        cfg.onReady?.();
        return linux;
    }
    /**
     * Execute a shell command inside the guest.
     *
     * Not available in this build: the kernel runs in library mode with no
     * userland, so this always rejects with {@link ExecNotSupportedError}.
     * The signature is kept so callers can feature-detect.
     */
    async exec(command, timeout) {
        this.assertRunning();
        const startTime = Date.now();
        const work = this.shellSession().run(command);
        if (!timeout || timeout <= 0) {
            const r = await work;
            return {
                stdout: r.stdout,
                stderr: r.stderr,
                exitCode: r.exitCode,
                timedOut: false,
                duration: Date.now() - startTime,
            };
        }
        let timer;
        const timeoutPromise = new Promise((resolve) => {
            timer = setTimeout(() => resolve('timeout'), timeout);
        });
        try {
            const raced = await Promise.race([work, timeoutPromise]);
            if (raced === 'timeout') {
                return { stdout: '', stderr: `timed out after ${timeout} ms\n`, exitCode: -1, timedOut: true, duration: Date.now() - startTime };
            }
            return {
                stdout: raced.stdout,
                stderr: raced.stderr,
                exitCode: raced.exitCode,
                timedOut: false,
                duration: Date.now() - startTime,
            };
        }
        finally {
            if (timer)
                clearTimeout(timer);
        }
    }
    /**
     * A persistent shell session: cwd and environment survive between calls, the
     * way an interactive login shell keeps them.
     */
    shellSession(state) {
        this.assertRunning();
        if (!this.shell || state) {
            this.shell = new Shell(this, state ?? { cwd: '/', env: {} });
            this.shell.programs = this.programRunner();
        }
        return this.shell;
    }
    /**
     * Stream a command's output in line-sized chunks. The userland runs to
     * completion first (kernel syscalls cannot be pre-empted), then lines are
     * yielded so callers never have to hold the whole result themselves.
     */
    async *stream(command, opts = {}) {
        const r = await this.exec(command, opts.timeout);
        if (r.stderr)
            yield r.stderr;
        const lines = r.stdout.match(/[^\n]*\n|[^\n]+$/g) ?? [];
        for (const line of lines)
            yield line;
    }
    /** Write a file via direct kernel syscalls (no shell roundtrip). */
    async writeFile(path, content) {
        this.assertRunning();
        const startTime = Date.now();
        try {
            const dir = path.substring(0, path.lastIndexOf('/'));
            if (dir && !(await this.exists(dir))) {
                await this.adapter.mkdir(dir);
            }
            await this.adapter.writeFile(path, content);
            return ok(startTime);
        }
        catch (err) {
            return fail(startTime, err);
        }
    }
    async readFile(path) {
        this.assertRunning();
        return await this.adapter.readTextFile(path);
    }
    async readBinary(path) {
        this.assertRunning();
        return await this.adapter.readFile(path);
    }
    /** Stat a path through the kernel. Resolves to null if it does not exist. */
    async stat(path) {
        this.assertRunning();
        const st = await this.adapter.stat(path);
        if (!st)
            return null;
        return { ...st, isDirectory: (st.mode & 0o170000) === 0o040000 };
    }
    async readdir(path) {
        this.assertRunning();
        const names = await this.adapter.readdir(path);
        const out = [];
        for (const name of names) {
            const full = path === '/' ? `/${name}` : `${path}/${name}`;
            const st = await this.adapter.stat(full);
            out.push({
                name,
                isDirectory: st ? (st.mode & 0o170000) === 0o040000 : false,
                size: st?.size ?? 0,
                mode: st?.mode ?? 0,
            });
        }
        return out;
    }
    async exists(path) {
        this.assertRunning();
        return (await this.adapter.stat(path)) !== null;
    }
    async rm(path, recursive = false) {
        this.assertRunning();
        const startTime = Date.now();
        try {
            await this.adapter.rm(path, recursive);
            return ok(startTime);
        }
        catch (err) {
            return fail(startTime, err);
        }
    }
    async mkdir(path) {
        this.assertRunning();
        const startTime = Date.now();
        try {
            await this.adapter.mkdir(path);
            return ok(startTime);
        }
        catch (err) {
            return fail(startTime, err);
        }
    }
    /**
     * Copy a file (or, with `recursive`, a directory tree) through kernel
     * syscalls. Copying a directory without `recursive` fails, like cp(1).
     */
    async cp(src, dest, recursive = false) {
        this.assertRunning();
        const startTime = Date.now();
        try {
            await this.copyPath(src, dest, recursive);
            return ok(startTime);
        }
        catch (err) {
            return fail(startTime, err);
        }
    }
    /**
     * Is `command` runnable — a built-in, or a program installed on the guest PATH?
     */
    async which(command) {
        this.assertRunning();
        const { BUILTINS } = await import('./userland.js');
        if (BUILTINS.includes(command))
            return true;
        return (await this.programRunner().resolve(command, '/usr/bin:/bin')) !== null;
    }
    /**
     * Kernel console output (printk) captured since boot. With the default
     * `quiet` cmdline this is warnings and worse; pass
     * `kernelCmdline: 'loglevel=8'` for everything.
     */
    kernelLog() {
        if (this._running)
            this.captureConsole();
        return this.consoleLog;
    }
    getKernelVersion() {
        return this._kernelVersion || 'unknown';
    }
    get running() {
        return this._running;
    }
    get kernelVersion() {
        return this._kernelVersion || 'unknown';
    }
    /** Processes the built-in shell has started (running and recently exited). */
    listProcesses() {
        return this.processes.map((p) => ({ ...p }));
    }
    /**
     * The wasm-native process model: a name that is not a built-in is looked up on
     * PATH and executed with the ELF/wasm loader. The program's file syscalls are
     * served from this kernel's real filesystem (a bounded view is taken before it
     * starts) and anything it writes is committed back afterwards.
     */
    programRunner() {
        const self = this;
        const VIEW_MAX = 8 * 1024 * 1024;
        return {
            async resolve(name, pathEnv) {
                for (const dir of pathEnv.split(':')) {
                    if (!dir)
                        continue;
                    const candidate = `${dir === '/' ? '' : dir}/${name}`;
                    try {
                        const st = await self.stat(candidate);
                        if (st && !st.isDirectory)
                            return candidate;
                    }
                    catch { /* keep looking */ }
                }
                return null;
            },
            async run(path, argv, stdin, _env) {
                const program = ElfProgram.parse(await self.readBinary(path));
                const view = await prefetchView(async (dir) => (await self.readdir(dir)).map((e) => ({ name: e.name, isDirectory: e.isDirectory })), (file) => self.readBinary(file), VIEW_MAX);
                // procfs is synthesised per run, so hand the program live values.
                for (const procPath of ['/proc/version', '/proc/uptime', '/proc/cpuinfo']) {
                    try {
                        view.set(procPath, new TextEncoder().encode(await self.readFile(procPath)));
                    }
                    catch { /* absent */ }
                }
                const proc = {
                    pid: self.nextPid++,
                    name: path.split('/').pop() || path,
                    cmd: argv.join(' '),
                    startedAt: Date.now(),
                    state: 'running',
                };
                self.processes.push(proc);
                if (self.processes.length > 32)
                    self.processes.splice(0, self.processes.length - 32);
                const t0 = Date.now();
                let result;
                try {
                    result = await program.run(argv, view, { stdin });
                }
                catch (err) {
                    proc.state = 'exited';
                    proc.exitCode = 126;
                    proc.ms = Date.now() - t0;
                    return { stdout: '', stderr: `${proc.name}: ${err.message}\n`, exitCode: 126, wrote: false };
                }
                let wrote = false;
                for (const changed of result.changedPaths) {
                    const data = view.get(changed);
                    if (!data)
                        continue;
                    try {
                        await self.writeFile(changed, data);
                        wrote = true;
                    }
                    catch { /* best effort */ }
                }
                proc.state = 'exited';
                proc.exitCode = result.exitCode;
                proc.ms = Date.now() - t0;
                return { stdout: result.stdout, stderr: result.stderr, exitCode: result.exitCode, wrote };
            },
            processes() {
                return self.processes;
            },
        };
    }
    getStats() {
        return {
            uptime: this._running ? Date.now() - this.startTime : 0,
            memoryTotal: this.config.memory * 1024 * 1024,
            running: this._running,
            commandsExecuted: this.cmdCount,
            kernelVersion: this._kernelVersion,
            hostThreads: this._running ? this.syncHostThreads() : undefined,
        };
    }
    async shutdown() {
        if (!this._running)
            return;
        this._running = false;
        await this.adapter.shutdown();
    }
    async kill() {
        this._running = false;
        await this.adapter.shutdown();
    }
    // ─── Agent sandbox ──────────────────────────────────────────────────
    /**
     * Build an AI-agent sandbox bound to this instance.
     * Multiple agents can share the same Linux; they serialize on the shell.
     */
    agent(config = {}) {
        this.assertRunning();
        return buildAgent(this, config);
    }
    // ─── Snapshot / restore ─────────────────────────────────────────────
    /**
     * Capture the guest filesystem (and boot parameters) into a restorable blob.
     *
     * This is a **state** snapshot: every file the guest wrote comes back on
     * {@link Linux.restore}. It is not a process checkpoint — freezing running
     * processes needs an LKL checkpoint hook, which does not exist yet, so
     * `state` is empty and `supportsCheckpoint` is false rather than lying.
     *
     * @param opts.includeBytes cap the captured payload (default 64 MB).
     * @param opts.exclude extra path prefixes to skip.
     */
    async snapshot(opts = {}) {
        this.assertRunning();
        const maxBytes = opts.maxBytes ?? 64 * 1024 * 1024;
        const skip = ['/proc', '/sys', '/dev', ...(opts.exclude ?? [])];
        const files = [];
        const directories = [];
        let budget = maxBytes;
        const walk = async (dir) => {
            if (skip.some((s) => dir === s || dir.startsWith(s + '/')))
                return;
            let entries = [];
            try {
                entries = await this.readdir(dir);
            }
            catch {
                return;
            }
            for (const entry of entries) {
                const full = dir === '/' ? `/${entry.name}` : `${dir}/${entry.name}`;
                if (entry.isDirectory) {
                    directories.push(full);
                    await walk(full);
                }
                else if (budget > 0) {
                    try {
                        const data = await this.readBinary(full);
                        files.push({ path: full, data, mode: entry.mode });
                        budget -= data.length;
                    }
                    catch { /* virtual or unreadable file — leave it out */ }
                }
            }
        };
        await walk('/');
        return {
            version: 1,
            createdAt: new Date().toISOString(),
            kernelCmdline: this.config.kernelCmdline ?? '',
            memoryMb: this.config.memory,
            kernelVersion: this.getKernelVersion(),
            memory: new Uint8Array(0),
            state: new Uint8Array(0),
            filesystem: files,
            directories,
            supportsCheckpoint: false,
        };
    }
    /**
     * Boot a fresh kernel and replay a snapshot's filesystem into it.
     *
     * @param snapshot a value from {@link Linux.snapshot} (inline or deserialized).
     */
    static async restore(snapshot, config = {}) {
        const linux = await Linux.create({
            ...config,
            memory: config.memory ?? snapshot.memoryMb ?? undefined,
            kernelCmdline: config.kernelCmdline ?? snapshot.kernelCmdline ?? undefined,
        });
        try {
            for (const dir of snapshot.directories ?? []) {
                try {
                    await linux.mkdir(dir);
                }
                catch { /* already there */ }
            }
            for (const file of snapshot.filesystem ?? []) {
                const parent = file.path.slice(0, file.path.lastIndexOf('/')) || '/';
                try {
                    await linux.mkdir(parent);
                }
                catch { /* exists */ }
                await linux.writeFile(file.path, file.data);
            }
        }
        catch (err) {
            await linux.shutdown();
            throw err;
        }
        return linux;
    }
    // ─── Internals ───────────────────────────────────────────────────────
    /**
     * Thread counts, read synchronously. A worker-backed adapter returns the last
     * value it fetched rather than a pending promise.
     */
    syncHostThreads() {
        const a = this.adapter;
        if (a.hostThreadsSync)
            return a.hostThreadsSync();
        const direct = a.hostThreads?.();
        return direct && typeof direct === 'object' && !('then' in direct)
            ? direct
            : undefined;
    }
    assertRunning() {
        if (!this._running) {
            throw new Error('Linux instance is not running. Create one with Linux.create()');
        }
    }
    /** Pull pending console output into the log and the onOutput hook. */
    captureConsole() {
        const chunk = this.adapter.drainOutput();
        if (chunk) {
            this.consoleLog += chunk;
            this.config.onOutput?.(chunk);
        }
    }
    async copyPath(src, dest, recursive) {
        const st = await this.adapter.stat(src);
        if (!st)
            throw new Error(`cp: '${src}': No such file or directory`);
        if ((st.mode & 0o170000) === 0o040000) {
            if (!recursive)
                throw new Error(`cp: -r not specified; omitting directory '${src}'`);
            await this.adapter.mkdir(dest);
            for (const name of await this.adapter.readdir(src)) {
                await this.copyPath(joinPath(src, name), joinPath(dest, name), true);
            }
            return;
        }
        await this.adapter.writeFile(dest, await this.adapter.readFile(src));
    }
}
function ok(start) {
    return { stdout: '', stderr: '', exitCode: 0, timedOut: false, duration: Date.now() - start };
}
function fail(start, err) {
    return { stdout: '', stderr: err.message, exitCode: 1, timedOut: false, duration: Date.now() - start };
}
function joinPath(dir, name) {
    return dir.endsWith('/') ? `${dir}${name}` : `${dir}/${name}`;
}
export default Linux;
//# sourceMappingURL=linux.js.map