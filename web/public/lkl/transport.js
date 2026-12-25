/**
 * linux.js — network transport abstraction.
 *
 * LKL's virtio-net needs raw TCP/UDP socket primitives. Each runtime supplies
 * them differently:
 *   - Node / Bun / Deno: `net.Socket` etc.
 *   - Browser:           no raw sockets — tunnel through a WebSocket relay.
 *   - Cloudflare:        `connect()` from `cloudflare:sockets`.
 *
 * The kernel binary will call into these transports through host ops once the
 * networking-enabled build is published. Today this module ships the API so
 * higher layers (and integrators) can plug in transports ahead of time.
 *
 * License: MIT.
 */
import { detectRuntime } from './runtime.js';
/* ─── WebSocket relay transport ──────────────────────────────────────── */
/**
 * Tunnels TCP through a WebSocket. Each `connect()` opens one WS and the
 * relay forwards bytes both ways.
 *
 * Wire format (binary frames only):
 *   First frame from client: JSON `{ host, port }`
 *   First frame from server: JSON `{ ok: true }` or `{ error: string }`
 *   Subsequent frames: raw payload, both directions
 *
 * The relay implementation is left to the deployer. A minimal Node reference
 * implementation lives under `scripts/relay.mjs`.
 */
export class WebSocketRelayTransport {
    relayUrl;
    constructor(relayUrl) {
        this.relayUrl = relayUrl;
    }
    async connect(host, port) {
        const ws = new WebSocket(this.relayUrl);
        ws.binaryType = 'arraybuffer';
        await waitForOpen(ws);
        ws.send(JSON.stringify({ host, port }));
        const handshake = await readOneFrame(ws);
        const ack = parseHandshake(handshake);
        if (!ack.ok) {
            ws.close();
            throw new Error(`relay rejected ${host}:${port}: ${ack.error}`);
        }
        return new WebSocketSocket(ws);
    }
    async close() { }
}
class WebSocketSocket {
    ws;
    closed = false;
    incoming = [];
    waiting;
    constructor(ws) {
        this.ws = ws;
        ws.addEventListener('message', (ev) => {
            const data = ev.data instanceof ArrayBuffer
                ? new Uint8Array(ev.data)
                : typeof ev.data === 'string'
                    ? new TextEncoder().encode(ev.data)
                    : new Uint8Array(0);
            if (this.waiting) {
                const w = this.waiting;
                this.waiting = undefined;
                w.resolve(data);
            }
            else {
                this.incoming.push(data);
            }
        });
        ws.addEventListener('close', () => {
            this.closed = true;
            if (this.waiting) {
                this.waiting.resolve(new Uint8Array(0));
                this.waiting = undefined;
            }
        });
        ws.addEventListener('error', () => {
            if (this.waiting) {
                this.waiting.reject(new Error('relay socket error'));
                this.waiting = undefined;
            }
        });
    }
    async send(data) {
        if (this.closed)
            throw new Error('socket closed');
        this.ws.send(data);
        return data.length;
    }
    async recv(maxBytes) {
        if (this.incoming.length > 0) {
            const head = this.incoming.shift();
            if (head.length <= maxBytes)
                return head;
            this.incoming.unshift(head.subarray(maxBytes));
            return head.subarray(0, maxBytes);
        }
        if (this.closed)
            return new Uint8Array(0);
        return new Promise((resolve, reject) => {
            this.waiting = { resolve, reject };
        });
    }
    async close() {
        if (this.closed)
            return;
        this.closed = true;
        try {
            this.ws.close();
        }
        catch { /* ignore */ }
    }
}
function waitForOpen(ws) {
    return new Promise((resolve, reject) => {
        if (ws.readyState === ws.OPEN)
            return resolve();
        ws.addEventListener('open', () => resolve(), { once: true });
        ws.addEventListener('error', () => reject(new Error('failed to open relay WebSocket')), { once: true });
    });
}
function readOneFrame(ws) {
    return new Promise((resolve, reject) => {
        const onMsg = (ev) => {
            ws.removeEventListener('message', onMsg);
            ws.removeEventListener('error', onErr);
            resolve(ev.data);
        };
        const onErr = () => {
            ws.removeEventListener('message', onMsg);
            ws.removeEventListener('error', onErr);
            reject(new Error('relay error during handshake'));
        };
        ws.addEventListener('message', onMsg);
        ws.addEventListener('error', onErr);
    });
}
function parseHandshake(raw) {
    try {
        const text = typeof raw === 'string'
            ? raw
            : raw instanceof ArrayBuffer
                ? new TextDecoder().decode(new Uint8Array(raw))
                : '';
        const obj = JSON.parse(text);
        if (obj.ok)
            return { ok: true };
        return { ok: false, error: obj.error ?? 'unknown' };
    }
    catch {
        return { ok: false, error: 'malformed handshake from relay' };
    }
}
/* ─── Node raw TCP transport ─────────────────────────────────────────── */
export class NodeNetTransport {
    async connect(host, port) {
        const { createConnection } = await import('node:net');
        const sock = createConnection({ host, port });
        await new Promise((resolve, reject) => {
            sock.once('connect', () => resolve());
            sock.once('error', (err) => reject(err));
        });
        return new NodeSocket(sock);
    }
    async resolve(hostname) {
        const dns = await import('node:dns/promises');
        const r = await dns.lookup(hostname, { all: true });
        return r.map((x) => x.address);
    }
    async close() { }
}
class NodeSocket {
    sock;
    closed = false;
    incoming = [];
    waiting;
    // Loosely typed because we import node:net dynamically.
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    constructor(sock) {
        this.sock = sock;
        sock.on('data', (chunk) => {
            if (this.waiting) {
                const w = this.waiting;
                this.waiting = undefined;
                w.resolve(chunk);
            }
            else {
                this.incoming.push(chunk);
            }
        });
        sock.on('close', () => {
            this.closed = true;
            if (this.waiting) {
                this.waiting.resolve(new Uint8Array(0));
                this.waiting = undefined;
            }
        });
        sock.on('error', (err) => {
            if (this.waiting) {
                this.waiting.reject(err);
                this.waiting = undefined;
            }
        });
    }
    async send(data) {
        if (this.closed)
            throw new Error('socket closed');
        return new Promise((resolve, reject) => {
            this.sock.write(data, (err) => {
                if (err)
                    reject(err);
                else
                    resolve(data.length);
            });
        });
    }
    async recv(maxBytes) {
        if (this.incoming.length > 0) {
            const head = this.incoming.shift();
            if (head.length <= maxBytes)
                return head;
            this.incoming.unshift(head.subarray(maxBytes));
            return head.subarray(0, maxBytes);
        }
        if (this.closed)
            return new Uint8Array(0);
        return new Promise((resolve, reject) => {
            this.waiting = { resolve, reject };
        });
    }
    async close() {
        if (this.closed)
            return;
        this.closed = true;
        this.sock.destroy();
    }
}
/* ─── Cloudflare Workers transport ───────────────────────────────────── */
/**
 * Uses `connect()` from `cloudflare:sockets`. Requires the Worker to have
 * `compatibility_flag = ["nodejs_compat"]` or to import `cloudflare:sockets`
 * directly. The import is deferred so the module can still be loaded in
 * Node without crashing.
 */
export class CloudflareSocketsTransport {
    async connect(host, port) {
        const sockets = await import('cloudflare:sockets').catch(() => {
            throw new Error('CloudflareSocketsTransport requires the cloudflare:sockets binding.');
        });
        const { connect } = sockets;
        const conn = connect(`${host}:${port}`);
        return new CloudflareSocket(conn);
    }
    async close() { }
}
class CloudflareSocket {
    conn;
    closed = false;
    reader;
    writer;
    pending = [];
    constructor(conn) {
        this.conn = conn;
        this.reader = conn.readable.getReader();
        this.writer = conn.writable.getWriter();
    }
    async send(data) {
        if (this.closed)
            throw new Error('socket closed');
        await this.writer.write(data);
        return data.length;
    }
    async recv(maxBytes) {
        if (this.pending.length > 0) {
            const head = this.pending.shift();
            if (head.length <= maxBytes)
                return head;
            this.pending.unshift(head.subarray(maxBytes));
            return head.subarray(0, maxBytes);
        }
        if (this.closed)
            return new Uint8Array(0);
        const { value, done } = await this.reader.read();
        if (done || !value) {
            this.closed = true;
            return new Uint8Array(0);
        }
        if (value.length <= maxBytes)
            return value;
        this.pending.push(value.subarray(maxBytes));
        return value.subarray(0, maxBytes);
    }
    async close() {
        if (this.closed)
            return;
        this.closed = true;
        try {
            await this.writer.close();
        }
        catch { /* ignore */ }
        try {
            await this.conn.close();
        }
        catch { /* ignore */ }
    }
}
/* ─── Auto-pick the right transport for the host runtime ─────────────── */
/**
 * Convenience factory: returns a Node transport on Node/Bun/Deno, a CF
 * transport on Workers, or a WebSocket relay (requires `relayUrl`) in the
 * browser.
 */
export function autoTransport(opts = {}) {
    const r = detectRuntime();
    switch (r) {
        case 'node':
        case 'bun':
        case 'deno':
            return new NodeNetTransport();
        case 'cloudflare-workers':
            return new CloudflareSocketsTransport();
        case 'browser':
            if (!opts.relayUrl) {
                throw new Error('autoTransport: browser networking requires `relayUrl` for the WebSocket relay.');
            }
            return new WebSocketRelayTransport(opts.relayUrl);
        default:
            throw new Error(`autoTransport: cannot pick a transport for runtime "${r}"`);
    }
}
//# sourceMappingURL=transport.js.map