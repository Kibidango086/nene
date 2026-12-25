/**
 * linux.js — the kernel worker entry point.
 *
 * Everything the kernel needs lives here: the emscripten module instance, its
 * memory, the pthread workers it spawns for kernel threads. The main thread
 * talks to it only through messages, so boot never blocks a UI.
 *
 * Loaded by `WorkerAdapter` as a module worker.
 *
 * License: MIT.
 */
import { LklAdapter } from './lkl-adapter.js';
let adapter = null;
let consoleWatch = null;
/**
 * Works in a browser module worker and in a Node worker_threads worker, so the
 * boot path can be tested (and run on servers) without a page.
 */
const scope = globalThis;
let post;
let onMessage;
if (scope.self && typeof scope.self.postMessage === 'function') {
    post = (m, t) => scope.self.postMessage(m, t);
    onMessage = (cb) => scope.self.addEventListener('message', (e) => cb(e.data));
}
else {
    const { parentPort } = await import('node:worker_threads');
    post = (m, t) => parentPort.postMessage(m, t);
    onMessage = (cb) => parentPort.on('message', cb);
}
/** Forward kernel console output to the main thread as it appears. */
function pumpConsole() {
    if (consoleWatch)
        return;
    consoleWatch = setInterval(() => {
        try {
            const chunk = adapter?.drainOutput();
            if (chunk)
                post({ t: 'console', data: chunk });
        }
        catch { /* kernel gone */ }
    }, 50);
}
async function handle(msg) {
    const { id, op, args } = msg;
    try {
        switch (op) {
            case 'load':
                adapter = new LklAdapter();
                await adapter.load(args[0]);
                post({ id, value: null });
                return;
            case 'boot': {
                if (!adapter)
                    throw new Error('load() must be called before boot()');
                // Synchronous by nature: this is the call the whole design exists to
                // keep off the main thread.
                adapter.boot(args[0], args[1], args[2]);
                pumpConsole();
                post({ id, value: adapter.getKernelVersion() });
                return;
            }
            case 'sendInput':
                post({ id, value: adapter.sendInput(args[0]) });
                return;
            case 'hostThreads':
                post({ id, value: adapter.hostThreads() });
                return;
            case 'kernelPanicked':
                post({ id, value: adapter.kernelPanicked() });
                return;
            case 'writeFile':
                post({ id, value: adapter.writeFile(args[0], args[1]) });
                return;
            case 'readFile': {
                const bytes = adapter.readFile(args[0]);
                const copy = bytes.slice();
                post({ id, value: copy }, [copy.buffer]);
                return;
            }
            case 'stat':
                post({ id, value: adapter.stat(args[0]) });
                return;
            case 'readdir':
                post({ id, value: adapter.readdir(args[0]) });
                return;
            case 'mkdir':
                adapter.mkdir(args[0]);
                post({ id, value: null });
                return;
            case 'rm':
                adapter.rm(args[0], args[1]);
                post({ id, value: null });
                return;
            case 'mount':
                adapter.mount(args[0], args[1], args[2], args[3], args[4]);
                post({ id, value: null });
                return;
            case 'shutdown':
                if (consoleWatch)
                    clearInterval(consoleWatch);
                consoleWatch = null;
                adapter?.shutdown();
                adapter = null;
                post({ id, value: null });
                return;
            default:
                post({ id, err: `unknown operation: ${op}` });
        }
    }
    catch (err) {
        post({ id, err: err?.message ?? String(err) });
    }
}
onMessage((data) => {
    void handle(data);
});
//# sourceMappingURL=kernel-worker.js.map