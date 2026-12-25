/**
 * linux.js — snapshot / restore.
 *
 * Two different things share the word "snapshot", and it is worth being exact
 * about which one this is:
 *
 *   1. **State snapshot (implemented here).** The guest *filesystem* and boot
 *      parameters are captured into one blob and can be restored into a fresh
 *      kernel. Anything the guest wrote — packages, build output, agent files —
 *      comes back exactly as it was. Cost: one boot, then a file copy per file.
 *
 *   2. **Process checkpoint (not implemented, upstream-blocked).** Freezing
 *      running processes mid-instruction, copying the kernel's memory and
 *      resuming them. That needs a checkpoint hook inside LKL itself; until it
 *      exists, no honest library can promise it. `state` stays empty and
 *      `supportsCheckpoint` reports false rather than pretending.
 *
 * The envelope is versioned and additive, so when (2) lands the API does not
 * change: `state` starts being non-empty and `supportsCheckpoint` becomes true.
 *
 * License: MIT.
 */
export class SnapshotNotSupportedError extends Error {
    constructor(detail = 'this snapshot carries no process checkpoint: LKL does not expose a checkpoint hook yet') {
        super(`linux.js: ${detail}. The filesystem state snapshot works; mid-run process freezing does not.`);
        this.name = 'SnapshotNotSupportedError';
    }
}
/** Magic header so on-disk snapshots are self-identifying. */
const MAGIC = new TextEncoder().encode('LINUXJS1');
/** Serialize a snapshot to a single buffer suitable for KV / blob storage. */
export function serializeSnapshot(snap) {
    const files = snap.filesystem ?? [];
    const meta = new TextEncoder().encode(JSON.stringify({
        version: snap.version,
        createdAt: snap.createdAt,
        kernelCmdline: snap.kernelCmdline,
        memoryMb: snap.memoryMb,
        kernelVersion: snap.kernelVersion,
        supportsCheckpoint: snap.supportsCheckpoint === true,
        directories: snap.directories ?? [],
        memoryLen: snap.memory.length,
        stateLen: snap.state.length,
        files: files.map((f) => ({ path: f.path, len: f.data.length, mode: f.mode ?? 0o644 })),
    }));
    // Magic | metaLen | meta | memory | state | files…
    const filesLen = files.reduce((n, f) => n + f.data.length, 0);
    const out = new Uint8Array(MAGIC.length + 4 + meta.length + snap.memory.length + snap.state.length + filesLen);
    let off = 0;
    out.set(MAGIC, off);
    off += MAGIC.length;
    new DataView(out.buffer).setUint32(off, meta.length, true);
    off += 4;
    out.set(meta, off);
    off += meta.length;
    out.set(snap.memory, off);
    off += snap.memory.length;
    out.set(snap.state, off);
    off += snap.state.length;
    for (const f of files) {
        out.set(f.data, off);
        off += f.data.length;
    }
    return out;
}
/** Inverse of serializeSnapshot. Throws if the buffer is not a v1 snapshot. */
export function deserializeSnapshot(buf) {
    for (let i = 0; i < MAGIC.length; i++) {
        if (buf[i] !== MAGIC[i]) {
            throw new Error('linux.js: buffer is not a snapshot (bad magic)');
        }
    }
    const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
    const metaLen = view.getUint32(MAGIC.length, true);
    let off = MAGIC.length + 4;
    const meta = JSON.parse(new TextDecoder().decode(buf.subarray(off, off + metaLen)));
    if (meta.version !== 1) {
        throw new Error(`linux.js: unsupported snapshot version ${meta.version}`);
    }
    off += metaLen;
    // Older snapshots stored explicit lengths; newer ones derive them.
    const memoryLen = meta.memoryLen ?? 0;
    const stateLen = meta.stateLen ?? 0;
    const memory = buf.subarray(off, off + memoryLen);
    off += memoryLen;
    const state = buf.subarray(off, off + stateLen);
    off += stateLen;
    const filesystem = [];
    for (const f of meta.files ?? []) {
        filesystem.push({ path: f.path, mode: f.mode, data: buf.subarray(off, off + f.len) });
        off += f.len;
    }
    return {
        version: 1,
        createdAt: meta.createdAt,
        kernelCmdline: meta.kernelCmdline,
        memoryMb: meta.memoryMb,
        kernelVersion: meta.kernelVersion,
        memory,
        state,
        filesystem,
        directories: meta.directories ?? [],
        supportsCheckpoint: meta.supportsCheckpoint === true,
    };
}
//# sourceMappingURL=snapshot.js.map