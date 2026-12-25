/**
 * linux.js — boot off the calling thread.
 *
 * The kernel is a program that runs until it returns. Booting it on the page's
 * main thread therefore blocks that thread for the whole boot, which is
 * exactly what a UI must never do. This module puts the kernel — the emscripten
 * module, its heap, and the pthread workers it spawns — inside one dedicated
 * Worker, and exposes the same adapter surface the main thread already uses.
 *
 * ```
 *   main thread                     kernel worker
 *   ┌──────────────┐   postMessage  ┌─────────────────────────┐
 *   │ Linux API    │ ─────────────► │ lkl.js → lkl.wasm       │
 *   │ WorkerAdapter│ ◄───────────── │ LklAdapter (the real    │
 *   └──────────────┘   result/err   │  one, with syscalls)    │
 *                                  └─────────────────────────┘
 * ```
 *
 * Calls are asynchronous, which the public API already is. Nothing is shared:
 * data crosses as transferred/received copies, so the main thread keeps its
 * heap and the guest keeps its own.
 *
 * License: MIT.
 */
/**
 * A drop-in replacement for `LklAdapter` whose work happens in a Worker.
 *
 * Every method returns a Promise instead of a value — the public `Linux` API
 * awaits them, so callers see no difference apart from never blocking.
 */
export class WorkerAdapter {
    worker;
    pending = new Map();
    nextId = 1;
    callTimeout;
    ready = false;
    consoleBuf = '';
    onOutput;
    constructor(opts = {}) {
        this.callTimeout = opts.callTimeout ?? 120_000;
        const factory = opts.createWorker ?? defaultWorkerFactory;
        this.worker = factory();
        const onMessage = (raw) => {
            const data = raw.data ?? raw;
            this.handle(data);
        };
        if (this.worker.addEventListener) {
            this.worker.addEventListener('message', (ev) => onMessage(ev));
            this.worker.addEventListener('error', (ev) => {
                const err = new Error(`kernel worker failed: ${ev.message ?? 'unknown'}`);
                for (const [, p] of this.pending) {
                    if (p.timer)
                        clearTimeout(p.timer);
                    p.reject(err);
                }
                this.pending.clear();
            });
        }
        else if (this.worker.on) {
            this.worker.on('message', onMessage);
            this.worker.on('error', (e) => {
                const err = new Error(`kernel worker failed: ${e?.toString?.() ?? 'unknown'}`);
                for (const [, p] of this.pending) {
                    if (p.timer)
                        clearTimeout(p.timer);
                    p.reject(err);
                }
                this.pending.clear();
            });
        }
    }
    /** Console chunks the kernel worker has produced since the last call. */
    onConsole(cb) {
        this.onOutput = cb;
    }
    handle(msg) {
        if (msg.t === 'console' && typeof msg.data === 'string') {
            this.consoleBuf += msg.data;
            this.onOutput?.(msg.data);
            return;
        }
        const id = Number(msg.id ?? 0);
        const p = this.pending.get(id);
        if (!p)
            return;
        this.pending.delete(id);
        if (p.timer)
            clearTimeout(p.timer);
        if (msg.err)
            p.reject(new Error(String(msg.err)));
        else
            p.resolve(msg.value);
    }
    /** Send one operation and wait for its result. */
    call(op, args = [], transfer = []) {
        const id = this.nextId++;
        return new Promise((resolve, reject) => {
            const timer = this.callTimeout > 0
                ? setTimeout(() => {
                    this.pending.delete(id);
                    reject(new Error(`kernel worker timed out after ${this.callTimeout} ms in ${op}`));
                }, this.callTimeout)
                : undefined;
            this.pending.set(id, { resolve: resolve, reject, timer });
            this.worker.postMessage({ id, op, args }, transfer);
        });
    }
    // ── the LklAdapter surface, all deferred to the worker ───────────────
    async load(wasmSource) {
        await this.call('load', [wasmSource]);
        this.ready = true;
    }
    async boot(memoryMb, cmdline, debug = false) {
        const version = await this.call('boot', [memoryMb, cmdline, debug]);
        this.version = version || 'unknown';
        try {
            this.threads = await this.call('hostThreads');
        }
        catch { /* older kernel */ }
    }
    async sendInput(bytes) {
        const copy = bytes.slice();
        return await this.call('sendInput', [copy], [copy.buffer]);
    }
    async hostThreads() {
        this.threads = await this.call('hostThreads');
        return this.threads;
    }
    /** Last known thread counts, for synchronous getStats() callers. */
    hostThreadsSync() {
        return this.threads;
    }
    async kernelPanicked() {
        return await this.call('kernelPanicked');
    }
    drainOutput() {
        const out = this.consoleBuf;
        this.consoleBuf = '';
        return out;
    }
    async writeFile(path, data) {
        const bytes = typeof data === 'string' ? new TextEncoder().encode(data) : data.slice();
        return await this.call('writeFile', [path, bytes], [bytes.buffer]);
    }
    async readFile(path) {
        const value = await this.call('readFile', [path]);
        return value instanceof Uint8Array ? value : new Uint8Array(value);
    }
    async readTextFile(path) {
        return new TextDecoder().decode(await this.readFile(path));
    }
    async stat(path) {
        return await this.call('stat', [path]);
    }
    async readdir(path) {
        return await this.call('readdir', [path]);
    }
    async mkdir(path) {
        await this.call('mkdir', [path]);
    }
    async rm(path, recursive = false) {
        await this.call('rm', [path, recursive]);
    }
    async mount(source, target, fstype, flags = 0, options) {
        await this.call('mount', [source, target, fstype, flags, options]);
    }
    async shutdown() {
        try {
            await this.call('shutdown');
        }
        catch { /* already gone */ }
        this.worker.terminate?.();
    }
    isRunning() {
        return this.ready;
    }
    getKernelVersion() {
        return this.version;
    }
    /** Filled in by `boot`; read synchronously like the inline adapter. */
    version = 'unknown';
    threads;
    setKernelVersion(v) {
        this.version = v;
    }
}
function defaultWorkerFactory() {
    const g = globalThis;
    if (!g.Worker) {
        throw new Error('linux.js: no Worker available in this runtime. Boot with the inline adapter, ' +
            'or provide `createWorker` in WorkerAdapterOptions.');
    }
    const url = g.__linuxjsWorkerUrl ?? new URL('./kernel-worker.js', import.meta.url);
    return new g.Worker(url, { type: 'module' });
}
//# sourceMappingURL=worker-adapter.js.map