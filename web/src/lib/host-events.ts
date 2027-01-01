"use client"

const listeners = new Set<(ev: { type: string; [k: string]: unknown }) => void>()

export function emitEvent(ev: { type: string; [k: string]: unknown }) {
  listeners.forEach((l) => {
    try { l(ev) } catch { /* ignore */ }
  })
}

export function onEvent(cb: (ev: { type: string; [k: string]: unknown }) => void) {
  listeners.add(cb)
  return () => { listeners.delete(cb) }
}
