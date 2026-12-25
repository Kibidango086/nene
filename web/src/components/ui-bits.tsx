"use client"
import * as React from "react"
import { motion } from "motion/react"
import { Loader2 } from "lucide-react"
import { cn } from "@/lib/utils"
import { HaloButton, type HaloButtonProps } from "@/components/ui/halo-button"

export function IconButton({ className, children, label, ...props }: HaloButtonProps & { label?: string }) {
  return (
    <HaloButton
      variant="ghost"
      size="icon"
      aria-label={label}
      title={label}
      className={cn("size-[26px] rounded-[7px] [&_svg]:size-[15px]", className)}
      {...props}
    >
      {children}
    </HaloButton>
  )
}

export function LogoMark({ size = 78, className }: { size?: number; className?: string }) {
  const uid = React.useId().replace(/:/g, "")
  return (
    <div
      className={cn("relative shrink-0 overflow-hidden rounded-[22%] shadow-[0_10px_28px_-14px_rgba(0,0,0,0.55)] ring-1 ring-black/10", className)}
      style={{ width: size, height: size }}
      aria-label="Nene"
    >
      <svg viewBox="0 0 64 64" width={size} height={size} className="block size-full" role="img" aria-label="Nene">
        <defs>
          <linearGradient id={`bg-${uid}`} x1="8" y1="4" x2="56" y2="60" gradientUnits="userSpaceOnUse">
            <stop stopColor="#38383f" />
            <stop offset="1" stopColor="#1b1b20" />
          </linearGradient>
          <linearGradient id={`fur-${uid}`} x1="20" y1="16" x2="44" y2="52" gradientUnits="userSpaceOnUse">
            <stop stopColor="#fbf8f2" />
            <stop offset="1" stopColor="#e4ddd0" />
          </linearGradient>
        </defs>
        <rect width="64" height="64" rx="15" fill={`url(#bg-${uid})`} />
        <path d="M14.6 30.2 16.3 14.2c.2-1.8 2.3-2.5 3.5-1.2l8.1 7.2a20.4 20.4 0 0 1 8.2 0l8.1-7.2c1.2-1.3 3.3-.6 3.5 1.2l1.7 16c1.1 3 1.7 5.9 1.7 9 0 9.1-7.5 14.6-19.1 14.6S12.9 49.3 12.9 40.2c0-3.1.6-6 1.7-10Z" fill={`url(#fur-${uid})`} />
        <ellipse cx="25" cy="36" rx="2.5" ry="3.3" fill="#222228" />
        <ellipse cx="39" cy="36" rx="2.5" ry="3.3" fill="#222228" />
        <circle cx="25.8" cy="34.9" r=".9" fill="#fff" />
        <circle cx="39.8" cy="34.9" r=".9" fill="#fff" />
        <path d="M30.1 41.6c1.1.8 2.7.8 3.8 0" stroke="#222228" strokeWidth="1.5" strokeLinecap="round" fill="none" />
        <path d="M32 40.7v1.2" stroke="#222228" strokeWidth="1.3" strokeLinecap="round" />
        <circle cx="49.5" cy="15.5" r="1.4" fill="#f2efe9" opacity=".55" />
        <circle cx="53.4" cy="21.8" r=".8" fill="#f2efe9" opacity=".35" />
      </svg>
    </div>
  )
}

export function Spinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-3.5 animate-spin", className)} />
}

export function TypingDots() {
  return (
    <span className="inline-flex items-center gap-1">
      {[0, 1, 2].map((i) => (
        <motion.span
          key={i}
          className="size-1 rounded-full bg-muted-foreground"
          animate={{ opacity: [0.25, 1, 0.25], y: [0, -1.5, 0] }}
          transition={{ duration: 1.1, repeat: Infinity, delay: i * 0.16, ease: "easeInOut" }}
        />
      ))}
    </span>
  )
}

function inline(text: string, keyPrefix: string): React.ReactNode[] {
  const out: React.ReactNode[] = []
  const re = /(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\([^)]+\))/g
  let last = 0
  let m: RegExpExecArray | null
  let i = 0
  while ((m = re.exec(text))) {
    if (m.index > last) out.push(text.slice(last, m.index))
    const tok = m[0]
    if (tok.startsWith("`")) out.push(<code key={`${keyPrefix}-${i++}`}>{tok.slice(1, -1)}</code>)
    else if (tok.startsWith("**")) out.push(<strong key={`${keyPrefix}-${i++}`}>{tok.slice(2, -2)}</strong>)
    else {
      const mm = /\[([^\]]+)\]\(([^)]+)\)/.exec(tok)!
      out.push(<a key={`${keyPrefix}-${i++}`} href={mm[2]} target="_blank" rel="noreferrer">{mm[1]}</a>)
    }
    last = m.index + tok.length
  }
  if (last < text.length) out.push(text.slice(last))
  return out
}

export function Markdown({ text }: { text: string }) {
  const blocks = React.useMemo(() => {
    const lines = text.replace(/\r\n/g, "\n").split("\n")
    const nodes: React.ReactNode[] = []
    let i = 0
    let key = 0
    while (i < lines.length) {
      const line = lines[i]
      if (line.trim().startsWith("```")) {
        const lang = line.trim().slice(3).trim()
        const buf: string[] = []
        i++
        while (i < lines.length && !lines[i].trim().startsWith("```")) { buf.push(lines[i]); i++ }
        i++
        nodes.push(
          <div key={key++} className="overflow-hidden rounded-[10px] border border-[var(--code-block-edge)] bg-[var(--code-block-bg)]">
            {lang && <div className="border-b border-[var(--code-block-edge)] px-3 py-1.5 font-mono text-[10.5px] uppercase tracking-wide text-muted-foreground">{lang}</div>}
            <pre className="!border-0 !bg-transparent !p-3.5"><code>{buf.join("\n")}</code></pre>
          </div>
        )
        continue
      }
      const h = /^(#{1,3})\s+(.*)$/.exec(line)
      if (h) {
        const Tag = (h[1].length === 1 ? "h1" : h[1].length === 2 ? "h2" : "h3") as "h1" | "h2" | "h3"
        nodes.push(<Tag key={key++}>{inline(h[2], `h${key}`)}</Tag>)
        i++
        continue
      }
      if (/^\s*[-*]\s+/.test(line)) {
        const items: string[] = []
        while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) { items.push(lines[i].replace(/^\s*[-*]\s+/, "")); i++ }
        nodes.push(<ul key={key++}>{items.map((it, j) => <li key={j}>{inline(it, `li${key}-${j}`)}</li>)}</ul>)
        continue
      }
      if (/^\s*\d+[.)]\s+/.test(line)) {
        const items: string[] = []
        while (i < lines.length && /^\s*\d+[.)]\s+/.test(lines[i])) { items.push(lines[i].replace(/^\s*\d+[.)]\s+/, "")); i++ }
        nodes.push(<ol key={key++}>{items.map((it, j) => <li key={j}>{inline(it, `oli${key}-${j}`)}</li>)}</ol>)
        continue
      }
      if (line.trim() === "") { i++; continue }
      const para: string[] = [line]
      i++
      while (i < lines.length && lines[i].trim() !== "" && !/^(#{1,3}\s|```|\s*[-*]\s+|\s*\d+[.)]\s+)/.test(lines[i])) { para.push(lines[i]); i++ }
      nodes.push(<p key={key++}>{inline(para.join("\n"), `p${key}`)}</p>)
    }
    return nodes
  }, [text])
  return <div className="prose-alma">{blocks}</div>
}

export function Kbd({ children }: { children: React.ReactNode }) {
  return <kbd className="rounded-[4px] border border-border bg-card px-1 py-px font-mono text-[10px] text-muted-foreground">{children}</kbd>
}
