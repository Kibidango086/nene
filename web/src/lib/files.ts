"use client"
import { callOS } from "./host"

export function safeFileName(name: string): string {
  return (name || "file").replace(/[^\w.\-\u4e00-\u9fa5]/g, "_").slice(0, 120) || "file"
}

export function bytesToBase64(bytes: Uint8Array): string {
  let bin = ""
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(bin)
}

export function base64ToBytes(b64: string): Uint8Array {
  const clean = b64.replace(/^data:[^,]*,/, "").replace(/\s+/g, "")
  const bin = atob(clean)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

export interface UploadedFile {
  name: string
  size: number
  mime: string
  binary: boolean
  path: string
  mentionPath: string
  base64Path?: string
  descriptorPath?: string
}

export const MAX_UPLOAD_BYTES = 20 * 1024 * 1024

export async function uploadFileToVFS(file: File, dir = "/workspace/uploads"): Promise<UploadedFile> {
  if (file.size > MAX_UPLOAD_BYTES) {
    throw new Error(`${file.name} is larger than 20 MB`)
  }
  const buf = await file.arrayBuffer()
  const bytes = new Uint8Array(buf)
  const base = dir.replace(/\/$/, "")
  const safe = safeFileName(file.name)

  let text: string | null = null
  try {
    text = new TextDecoder("utf-8", { fatal: true }).decode(bytes)
    if (text.includes("\u0000")) text = null
  } catch {
    text = null
  }

  if (text !== null) {
    const path = `${base}/${safe}`
    const res = callOS("fileWrite", path, text)
    if (!res.ok) throw new Error(res.error)
    return { name: file.name, size: file.size, mime: file.type || "text/plain", binary: false, path, mentionPath: path }
  }

  const b64 = bytesToBase64(bytes)
  const base64Path = `${base}/${safe}.b64`
  const descriptorPath = `${base}/${safe}.md`
  const r1 = callOS("fileWrite", base64Path, b64)
  if (!r1.ok) throw new Error(r1.error)
  const descriptor = [
    `# Attachment: ${file.name}`,
    "",
    `- original name: ${file.name}`,
    `- size: ${file.size} bytes`,
    `- content type: ${file.type || "application/octet-stream"}`,
    `- binary data (base64): ${base64Path}`,
    "",
    "This is a binary file uploaded by the user. The base64 payload is stored beside this descriptor.",
  ].join("\n")
  const r2 = callOS("fileWrite", descriptorPath, descriptor)
  if (!r2.ok) throw new Error(r2.error)
  return { name: file.name, size: file.size, mime: file.type || "application/octet-stream", binary: true, path: base64Path, mentionPath: descriptorPath, base64Path, descriptorPath }
}

export function downloadVFSFile(path: string, filename?: string) {
  const res = callOS<string>("fileRead", path)
  if (!res.ok) throw new Error(res.error)
  const content = String(res.data ?? "")
  let blob: Blob
  if (path.endsWith(".b64")) {
    const bytes = base64ToBytes(content)
    const copy = new Uint8Array(bytes.length)
    copy.set(bytes)
    blob = new Blob([copy], { type: "application/octet-stream" })
  } else {
    blob = new Blob([content], { type: "text/plain;charset=utf-8" })
  }
  const url = URL.createObjectURL(blob)
  const a = document.createElement("a")
  a.href = url
  a.download = filename || path.split("/").pop() || "download"
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
