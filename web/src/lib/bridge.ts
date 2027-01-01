"use client"

import { emitEvent } from "./host-events"

interface BridgeResult { status: number; headers: Record<string, string | string[]>; bytes: Uint8Array }

let port: MessagePort | null = null
let bridgeReady = false
let bridgeVersion: string | null = null
let bridgeLegacy = false
let onHandshakePong: ((d: Record<string, unknown>) => void) | null = null
let handshakeInFlight: Promise<boolean> | null = null
let handshakeSeq = 0
let binarySeq = 0
const pendingBinary = new Map<string, {
  resolve: (r: BridgeResult) => void
  reject: (e: Error) => void
  status: number
  headers: Record<string, string | string[]>
  chunks: Uint8Array[]
  timer: ReturnType<typeof setTimeout>
}>()

function b64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64.replace(/\s+/g, ""))
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

function handlePortMessage(ev: MessageEvent) {
  const d = ev.data as Record<string, unknown> | null
  if (!d || d.source !== "nene-bridge") return
  const type = String(d.type || "")
  if (type === "pong") {
    onHandshakePong?.(d)
    return
  }
  const id = d.id != null ? String(d.id) : ""
  if (!id) return
  if (id.startsWith("v86-")) {
    const pending = pendingBinary.get(id)
    if (!pending) return
    if (type === "net-headers") {
      pending.status = Number(d.status || 0)
      pending.headers = (d.headers as Record<string, string | string[]>) || {}
      return
    }
    if (type === "net-chunk") {
      if (typeof d.data === "string" && d.data) {
        try { pending.chunks.push(b64ToBytes(d.data)) } catch { /* ignore */ }
      }
      return
    }
    if (type === "net-end") {
      clearTimeout(pending.timer)
      pendingBinary.delete(id)
      const total = pending.chunks.reduce((n, c) => n + c.length, 0)
      const out = new Uint8Array(total)
      let off = 0
      for (const c of pending.chunks) { out.set(c, off); off += c.length }
      pending.resolve({ status: pending.status, headers: pending.headers, bytes: out })
      return
    }
    if (type === "net-error") {
      clearTimeout(pending.timer)
      pendingBinary.delete(id)
      pending.reject(new Error(String(d.error || "network error")))
    }
    return
  }
  // Kernel netbridge stream callbacks (ids req-N).
  if (type === "net-headers") {
    window.neneNetOnHeaders?.(id, Number(d.status || 0), (d.headers as Record<string, string | string[]>) || {})
    return
  }
  if (type === "net-chunk") {
    if (typeof d.data === "string" && d.data) window.neneNetOnChunk?.(id, d.data)
    return
  }
  if (type === "net-end") {
    window.neneNetOnEnd?.(id)
    return
  }
  if (type === "net-error") {
    window.neneNetOnError?.(id, String(d.error || "network error"))
  }
}

function ensureBridgePort(): MessagePort | null {
  if (typeof window === "undefined" || typeof MessageChannel === "undefined") return null
  if (port) return port
  const channel = new MessageChannel()
  port = channel.port1
  port.onmessage = handlePortMessage
  port.start?.()
  ;(window as unknown as Record<string, unknown>).__neneBridgePort2 = channel.port2
  return port
}

export const REQUIRED_BRIDGE_VERSION = "4.0"

export function isBridgeReady(): boolean {
  return bridgeReady
}

export function getBridgeInfo(): { installed: boolean; outdated: boolean; version: string | null; legacy: boolean } {
  const outdated = bridgeLegacy || (bridgeReady && bridgeVersion !== REQUIRED_BRIDGE_VERSION)
  return { installed: bridgeReady || bridgeLegacy, outdated, version: bridgeVersion, legacy: bridgeLegacy }
}

function probeLegacyBridge(): Promise<boolean> {
  return new Promise((resolve) => {
    let done = false
    const finish = (found: boolean) => {
      if (done) return
      done = true
      window.removeEventListener("message", onPong)
      clearTimeout(timer)
      if (found) {
        bridgeLegacy = true
        emitEvent({ type: "bridge", installed: true, outdated: true, legacy: true })
      }
      resolve(found)
    }
    const onPong = (ev: MessageEvent) => {
      if (ev.source !== window || ev.origin !== location.origin) return
      const d = ev.data as Record<string, unknown> | null
      if (!d || d.source !== "nene-bridge" || d.type !== "pong") return
      finish(true)
    }
    const timer = setTimeout(() => finish(false), 450)
    window.addEventListener("message", onPong)
    try {
      window.postMessage({ source: "nene-os", type: "ping" }, location.origin)
    } catch {
      finish(false)
    }
  })
}

export function initBridge(): Promise<boolean> {
  if (bridgeReady) return Promise.resolve(true)
  if (handshakeInFlight) return handshakeInFlight
  const p = ensureBridgePort()
  if (!p) return Promise.resolve(false)
  const port2 = (window as unknown as Record<string, unknown>).__neneBridgePort2 as MessagePort | undefined
  if (!port2) return Promise.resolve(false)
  handshakeInFlight = new Promise<boolean>((resolve) => {
    const nonce = new Uint8Array(16)
    try { crypto.getRandomValues(nonce) } catch { /* ignore */ }
    const nonceStr = Array.from(nonce).map((b) => b.toString(16).padStart(2, "0")).join("")
    const nonceMsg = `nene-handshake-${++handshakeSeq}-${nonceStr}`
    let done = false
    const finish = (ok: boolean) => {
      if (done) return
      done = true
      onHandshakePong = null
      clearTimeout(timer)
      if (ok) {
        bridgeReady = true
        const outdated = bridgeVersion !== REQUIRED_BRIDGE_VERSION
        emitEvent({ type: "bridge", installed: true, outdated, version: bridgeVersion })
        resolve(true)
      } else {
        void probeLegacyBridge().then((legacy) => resolve(legacy))
      }
    }
    onHandshakePong = (d) => {
      if (d.nonce !== nonceMsg) return
      bridgeVersion = typeof d.version === "string" ? d.version : null
      finish(true)
    }
    const timer = setTimeout(() => finish(false), 900)
    try {
      // Handshake carries the dedicated MessagePort; no bridge traffic uses window "*" messages.
      window.postMessage({ source: "nene-os", type: "handshake", nonce: nonceMsg, protocol: "4" }, location.origin, [port2])
    } catch {
      finish(false)
    }
  }).finally(() => {
    // Allow retries on recheck.
    handshakeInFlight = null
  })
  return handshakeInFlight
}

export function recheckBridgeHandshake(): Promise<boolean> {
  if (bridgeReady) return Promise.resolve(true)
  return initBridge()
}

export function bridgeNetStart(id: string, req: unknown): boolean {
  if (!bridgeReady || !port) return false
  port.postMessage({ source: "nene-os", type: "net-start", id, req })
  return true
}

export function bridgeNetAbort(id: string): boolean {
  if (!bridgeReady || !port) return false
  port.postMessage({ source: "nene-os", type: "net-abort", id })
  return true
}

export function bridgeFetchBinary(url: string, method: string, headers: Record<string, string>, bodyB64: string): Promise<BridgeResult> {
  if (!bridgeReady || !port) return Promise.reject(new Error("userscript bridge is not connected"))
  return new Promise<BridgeResult>((resolve, reject) => {
    const id = `v86-${++binarySeq}`
    const timer = setTimeout(() => {
      pendingBinary.delete(id)
      reject(new Error("userscript network bridge timed out"))
    }, 60000)
    pendingBinary.set(id, { resolve, reject, status: 0, headers: {}, chunks: [], timer })
    port!.postMessage({
      source: "nene-os",
      type: "net-start",
      id,
      req: { url, method, headers, body: bodyB64, binary: true },
    })
  })
}
