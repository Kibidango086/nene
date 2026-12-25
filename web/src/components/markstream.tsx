"use client"
import * as React from "react"
import { createApp, h, ref, type Ref } from "vue"
import MarkdownRender, { disableD2, disableInfographic, disableKatex, disableMermaid } from "markstream-vue"
import "markstream-vue/index.css"
import { callOS } from "@/lib/host"
import { cn } from "@/lib/utils"

interface MarkstreamProps {
  content: string
  final?: boolean
  className?: string
}

function mimeForPath(path: string): string {
  const p = path.replace(/\.b64$/i, "").toLowerCase()
  if (p.endsWith(".svg")) return "image/svg+xml"
  if (p.endsWith(".png")) return "image/png"
  if (p.endsWith(".jpg") || p.endsWith(".jpeg")) return "image/jpeg"
  if (p.endsWith(".gif")) return "image/gif"
  if (p.endsWith(".webp")) return "image/webp"
  if (p.endsWith(".avif")) return "image/avif"
  if (p.endsWith(".bmp")) return "image/bmp"
  return ""
}

const imageCache = new Map<string, string>()

function svgToPngDataUrl(svg: string, cacheKey: string): Promise<string> {
  const cached = imageCache.get(cacheKey)
  if (cached) return Promise.resolve(cached)
  return new Promise((resolve, reject) => {
    const blob = new Blob([svg], { type: "image/svg+xml;charset=utf-8" })
    const url = URL.createObjectURL(blob)
    const img = new Image()
    img.onload = () => {
      try {
        const w = img.naturalWidth || 800
        const h = img.naturalHeight || 600
        const scale = 2
        const canvas = document.createElement("canvas")
        canvas.width = Math.max(1, Math.round(w * scale))
        canvas.height = Math.max(1, Math.round(h * scale))
        const ctx = canvas.getContext("2d")!
        ctx.scale(scale, scale)
        ctx.drawImage(img, 0, 0, w, h)
        const png = canvas.toDataURL("image/png")
        imageCache.set(cacheKey, png)
        URL.revokeObjectURL(url)
        resolve(png)
      } catch (e) {
        URL.revokeObjectURL(url)
        reject(e)
      }
    }
    img.onerror = (e) => {
      URL.revokeObjectURL(url)
      reject(e)
    }
    img.src = url
  })
}

function dataUrlToPng(dataUrl: string, cacheKey: string): Promise<string> | string {
  if (!/^data:image\/svg\+xml/i.test(dataUrl)) return dataUrl
  const comma = dataUrl.indexOf(",")
  if (comma < 0) return dataUrl
  const meta = dataUrl.slice(5, comma)
  const payload = dataUrl.slice(comma + 1)
  let svg = payload
  try {
    svg = meta.includes(";base64") ? atob(payload) : decodeURIComponent(payload)
  } catch {
    return dataUrl
  }
  return svgToPngDataUrl(svg, cacheKey)
}

function readVfsImage(rawUrl: string): { kind: "ok"; value: string | Promise<string> } | { kind: "skip" } {
  let path = rawUrl
  if (path.startsWith("vfs:")) path = path.slice(4)
  else if (!path.startsWith("/")) return { kind: "skip" }
  if (!path.startsWith("/")) path = `/workspace/${path}`
  const mime = mimeForPath(path)
  if (!mime) return { kind: "skip" }
  const res = callOS<string>("fileRead", path)
  if (!res.ok) return { kind: "skip" }
  const raw = String(res.data ?? "")
  const cacheKey = `vfs:${path}:${raw.length}:${raw.slice(0, 32)}`
  if (raw.startsWith("data:")) {
    const converted = dataUrlToPng(raw, cacheKey)
    return { kind: "ok", value: converted }
  }
  if (mime === "image/svg+xml") {
    return { kind: "ok", value: svgToPngDataUrl(raw, cacheKey) }
  }
  const b64 = raw.replace(/\s+/g, "")
  if (b64 && /^[A-Za-z0-9+/]+=*$/.test(b64)) return { kind: "ok", value: `data:${mime};base64,${b64}` }
  return { kind: "skip" }
}

async function resolveImages(content: string): Promise<string> {
  if (!content.includes("![") && !content.includes("<img")) return content
  const imageMatches = Array.from(content.matchAll(/!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g))
  let out = content
  for (const m of imageMatches) {
    const full = m[0]
    const alt = m[1] || ""
    const url = m[2] || ""
    if (/^data:image\/svg\+xml/i.test(url)) {
      try {
        const png = await dataUrlToPng(url, `inline:${url.length}:${url.slice(0, 64)}`)
        out = out.replace(full, `![${alt}](${typeof png === "string" ? png : await png})`)
      } catch { /* keep original */ }
      continue
    }
    if (/^(https?:|data:|blob:)/i.test(url)) continue
    const got = readVfsImage(url)
    if (got.kind === "ok") {
      try {
        const val = typeof got.value === "string" ? got.value : await got.value
        out = out.replace(full, `![${alt}](${val})`)
      } catch { /* keep original */ }
    }
  }
  const imgTags = Array.from(out.matchAll(/<img\b([^>]*?)\bsrc=["']([^"']+)["']([^>]*)>/gi))
  for (const m of imgTags) {
    const full = m[0]
    const pre = m[1] || ""
    const url = m[2] || ""
    const post = m[3] || ""
    if (/^(https?:|data:|blob:)/i.test(url)) continue
    const got = readVfsImage(url)
    if (got.kind === "ok") {
      try {
        const val = typeof got.value === "string" ? got.value : await got.value
        out = out.replace(full, `<img${pre}src="${val}"${post}>`)
      } catch { /* keep original */ }
    }
  }
  return out
}

/**
 * React island around markstream-vue's MarkdownRender.
 * Markstream is a Vue component designed for token-by-token streaming markdown;
 * we mount it inside a Vue app and push content/final updates through Vue refs.
 */
export const Markstream = React.memo(function Markstream({ content, final = true, className }: MarkstreamProps) {
  const hostRef = React.useRef<HTMLDivElement | null>(null)
  const contentRef = React.useRef<Ref<string> | null>(null)
  const finalRef = React.useRef<Ref<boolean> | null>(null)
  const darkRef = React.useRef<Ref<boolean> | null>(null)
  const [isDark, setIsDark] = React.useState(false)
  const [resolvedContent, setResolvedContent] = React.useState(content)

  React.useEffect(() => {
    let cancelled = false
    void resolveImages(content).then((out) => {
      if (!cancelled) setResolvedContent(out)
    })
    return () => { cancelled = true }
  }, [content])

  React.useEffect(() => {
    const sync = () => setIsDark(document.documentElement.classList.contains("dark"))
    sync()
    const observer = new MutationObserver(sync)
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] })
    return () => observer.disconnect()
  }, [])

  React.useEffect(() => {
    const el = hostRef.current
    if (!el) return
    try {
      disableKatex()
      disableMermaid()
      disableD2()
      disableInfographic()
    } catch { /* ignore */ }
    const c = ref(resolvedContent)
    const f = ref(final)
    const d = ref(isDark)
    contentRef.current = c
    finalRef.current = f
    darkRef.current = d
    const app = createApp({
      setup() {
        return () =>
          h(MarkdownRender as never, {
            content: c.value,
            final: f.value,
            mode: "chat",
            isDark: d.value,
            smoothStreaming: true,
            codeBlockStream: true,
          })
      },
    })
    app.mount(el)
    return () => {
      app.unmount()
      contentRef.current = null
      finalRef.current = null
      darkRef.current = null
    }
    // Mount once; subsequent updates flow through the Vue refs above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  React.useEffect(() => {
    if (contentRef.current) contentRef.current.value = resolvedContent
  }, [resolvedContent])
  React.useEffect(() => {
    if (finalRef.current) finalRef.current.value = final
  }, [final])
  React.useEffect(() => {
    if (darkRef.current) darkRef.current.value = isDark
  }, [isDark])

  return <div ref={hostRef} className={cn("markstream-host markstream-vue w-full min-w-0", className)} />
})
