/**
 * linux.js — runtime detection + per-runtime loader selection.
 *
 * The same lkl.wasm is loaded differently in each host:
 *   - Node:        dynamic import of the Emscripten loader, file URL
 *   - Browser:     fetch the loader URL, instantiate with the worker file alongside
 *   - Cloudflare:  unsupported (no SharedArrayBuffer/Workers; LKL needs threads)
 *   - Deno:        like Node but with explicit --allow-net for the relay
 *   - Bun:         like Node
 *
 * License: MIT.
 */
/**
 * Detect the current JS runtime. Result is cached on first call.
 *
 * The checks are ordered so the most specific runtime wins:
 * Bun/Deno/CF Workers all set globals that *also* satisfy looser checks.
 */
let cached;
export function detectRuntime() {
    if (cached)
        return cached;
    cached = computeRuntime();
    return cached;
}
function computeRuntime() {
    const g = globalThis;
    if (typeof g.Bun !== 'undefined')
        return 'bun';
    if (typeof g.Deno !== 'undefined')
        return 'deno';
    // Cloudflare Workers expose `WebSocketPair` and `caches.default`, and the
    // navigator.userAgent contains "Cloudflare-Workers".
    const nav = g.navigator;
    if (nav?.userAgent?.includes('Cloudflare-Workers'))
        return 'cloudflare-workers';
    if (typeof g.WebSocketPair !== 'undefined' && typeof g.caches !== 'undefined' && typeof window === 'undefined') {
        return 'cloudflare-workers';
    }
    // Node sets process.versions.node.
    const proc = g.process;
    if (proc?.versions?.node)
        return 'node';
    if (typeof g.window !== 'undefined' && typeof g.document !== 'undefined')
        return 'browser';
    return 'unknown';
}
export function capabilities() {
    const r = detectRuntime();
    const g = globalThis;
    const hasSAB = typeof g.SharedArrayBuffer !== 'undefined';
    const crossOriginIsolated = g.crossOriginIsolated === true;
    switch (r) {
        case 'node':
        case 'bun':
            return { threads: true, rawTcp: true, filesystemImport: true, growableMemory: true };
        case 'deno':
            return { threads: true, rawTcp: true, filesystemImport: true, growableMemory: true };
        case 'cloudflare-workers':
            // Workers: no pthreads, no Worker spawning, no fs, no raw TCP for arbitrary hosts.
            return { threads: false, rawTcp: false, filesystemImport: false, growableMemory: false };
        case 'browser':
            return {
                threads: hasSAB && crossOriginIsolated,
                rawTcp: false,
                filesystemImport: false,
                growableMemory: true,
            };
        default:
            return { threads: false, rawTcp: false, filesystemImport: false, growableMemory: false };
    }
}
/**
 * Pick the loader URL the LklAdapter should import.
 *
 * There is one build: `lkl.js` (pthreads + workers). LKL needs host threads,
 * so runtimes without SharedArrayBuffer + Workers (plain browsers, Cloudflare
 * Workers) are unsupported; LklAdapter.load() reports that explicitly.
 * A caller-supplied `wasmBinary` always wins.
 */
export function defaultLoaderHint() {
    return 'lkl.js';
}
//# sourceMappingURL=runtime.js.map