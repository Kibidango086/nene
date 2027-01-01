"use client"
import * as React from "react"
import { AnimatePresence, motion } from "motion/react"
import { Brain, FolderOpen, Terminal, Menu, AlertCircle, Archive, ArchiveRestore, Network, Download, ExternalLink, RefreshCw, Cpu, Bell } from "lucide-react"
import type { Config, ChatState, Message, Session, OSInfo, TimelineItem } from "@/lib/types"
import { bootWasm, callJSON, callOS, onEvent, recheckBridge } from "@/lib/host"
import { getBridgeInfo } from "@/lib/bridge"
import { notify, notifyError } from "@/lib/notice"
import { Sidebar } from "@/components/sidebar"
import { ChatView } from "@/components/chat-view"
import { SettingsView } from "@/components/settings-view"
import { MemoryView, FilesView, LogsView, LinuxView } from "@/components/panel-views"
import { IconButton, Spinner, LogoMark } from "@/components/ui-bits"
import { PolishedToaster } from "@/components/ui/halo-toast"
import { type HaloSelectOption } from "@/components/select-control"
import { HaloButton } from "@/components/ui/halo-button"
import { cn } from "@/lib/utils"
import { I18nProvider, normalizeLang, translate, useI18n, type Lang } from "@/lib/i18n"

type View = "main" | "settings" | "memory" | "files" | "logs" | "linux"

function applyTheme(cfg: Config | null) {
  if (typeof document === "undefined") return
  const t = String(cfg?.ui?.theme || "light")
  document.documentElement.classList.toggle("dark", t === "dark" || t === "soft-dark")
}

interface NotificationPayload { title: string; body: string; kind?: string }

function deliverNotification(payload: NotificationPayload) {
  const title = payload.title || "Nene"
  const body = payload.body || ""
  notify(title, body, payload.kind === "missed" ? "default" : "success")
  if (typeof window === "undefined" || typeof Notification === "undefined") return
  const show = () => {
    try {
      const n = new Notification(title, {
        body,
        icon: "/icon.svg",
        tag: `nene-${payload.kind || "notify"}-${Date.now()}`,
      })
      n.onclick = () => {
        try { window.focus(); n.close() } catch { /* ignore */ }
      }
    } catch { /* ignore browser notification errors */ }
  }
  if (Notification.permission === "granted") {
    show()
  } else if (Notification.permission === "default") {
    try {
      void Notification.requestPermission().then((perm) => {
        if (perm === "granted") show()
      }).catch(() => { /* ignore */ })
    } catch { /* ignore */ }
  }
}

export function NeneApp() {
  const [booting, setBooting] = React.useState(true)
  const [fatal, setFatal] = React.useState("")
  const [config, setConfig] = React.useState<Config | null>(null)
  const [info, setInfo] = React.useState<OSInfo | null>(null)
  const [chat, setChat] = React.useState<ChatState>({ messages: [], model: "", provider: "" })
  const [sessions, setSessions] = React.useState<Session[]>([])
  const [view, setView] = React.useState<View>("main")
  const [input, setInput] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const [liveTimeline, setLiveTimeline] = React.useState<TimelineItem[]>([])
  const [error, setError] = React.useState("")
  const [sidebarCollapsed, setSidebarCollapsed] = React.useState(false)
  const [mobileOpen, setMobileOpen] = React.useState(false)
  const [lang, setLangState] = React.useState<Lang>("zh")
  const [bridgeInstalled, setBridgeInstalled] = React.useState(false)
  const [bridgeOutdated, setBridgeOutdated] = React.useState(false)
  const [bridgeBannerDismissed, setBridgeBannerDismissed] = React.useState(false)
  const tr = React.useCallback((key: string, vars?: Record<string, string | number>) => translate(lang, key, vars), [lang])
  const inputRef = React.useRef<HTMLTextAreaElement | null>(null)
  const bottomRef = React.useRef<HTMLDivElement | null>(null)
  const bootedRef = React.useRef(false)
  const newChatPendingRef = React.useRef(false)
  const turnStartRef = React.useRef(-1)
  const turnSessionRef = React.useRef("")
  const messagesRef = React.useRef<Message[]>([])
  const notifyQueueRef = React.useRef<NotificationPayload[]>([])
  const appReadyRef = React.useRef(false)

  const refresh = React.useCallback(() => {
    const cfg = callJSON<Config>("config")
    if (cfg.ok) {
      setConfig(cfg.data)
      applyTheme(cfg.data)
      const l = normalizeLang((cfg.data.ui as { language?: string } | undefined)?.language)
      setLangState(l)
      document.documentElement.lang = l === "en" ? "en" : "zh-CN"
    }
    const inf = callJSON<OSInfo>("info")
    if (inf.ok) setInfo(inf.data)
    const cs = callJSON<ChatState>("chatState")
    if (cs.ok) setChat({ ...cs.data, messages: Array.isArray(cs.data.messages) ? cs.data.messages : [] })
    const ss = callJSON<Session[]>("sessions")
    if (ss.ok) setSessions(Array.isArray(ss.data) ? ss.data : [])
  }, [])

  React.useEffect(() => {
    if (bootedRef.current) return
    bootedRef.current = true
    let off: (() => void) | undefined
    const handler = (ev: { type: string; [k: string]: unknown }) => {
      if (ev.type === "fatal") { setFatal(String(ev.error || "Failed to start")); setBooting(false); return }
      if (ev.type === "stream") {
        if (ev.channel && ev.channel !== "os") return
        const kind = String(ev.stream_type || "")
        if (kind === "start") {
          if (turnStartRef.current < 0) turnStartRef.current = messagesRef.current.length
          setBusy(true)
          setLiveTimeline([])
          setError("")
          return
        }
        if (kind === "text-delta") {
          setBusy(true)
          // Kernel stream messages use delta for the part id ("main") and
          // content for the actual text chunk.
          const chunk = ev.content != null ? String(ev.content) : ""
          if (chunk) {
            setLiveTimeline((prev) => {
              const last = prev[prev.length - 1]
              if (last && last.type === "text") {
                return [...prev.slice(0, -1), { ...last, content: last.content + chunk }]
              }
              return [...prev, { type: "text", content: chunk }]
            })
          }
          return
        }
        if (kind === "tool-call") {
          setBusy(true)
          const id = ev.tool_call_id ? String(ev.tool_call_id) : undefined
          const name = String(ev.tool_name || "tool")
          const rawArgs = ev.tool_args
          const args = rawArgs == null ? "" : typeof rawArgs === "string" ? rawArgs : (() => { try { return JSON.stringify(rawArgs) } catch { return String(rawArgs) } })()
          setLiveTimeline((prev) => {
            const existing = id
              ? prev.findIndex((it) => it.type === "tool" && it.id === id)
              : prev.findIndex((it) => it.type === "tool" && !it.done && it.name === name && it.args === args)
            if (existing >= 0) {
              return prev.map((it, i) => i === existing && it.type === "tool" ? { ...it, id, name, args, done: false, error: false } : it)
            }
            return [...prev, { type: "tool", id, name, args, done: false }]
          })
          return
        }
        if (kind === "tool-result" || kind === "tool-error") {
          setLiveTimeline((prev) => {
            const id = ev.tool_call_id ? String(ev.tool_call_id) : ""
            const name = String(ev.tool_name || "tool")
            let at = -1
            for (let i = prev.length - 1; i >= 0; i--) {
              const item = prev[i]
              if (item.type !== "tool" || item.done) continue
              if (id && item.id === id) { at = i; break }
              if (at < 0 && item.name === name) at = i
            }
            if (at < 0) {
              return [...prev, {
                type: "tool",
                id: id || undefined,
                name,
                done: true,
                error: kind === "tool-error",
                result: ev.tool_result ? String(ev.tool_result) : undefined,
              }]
            }
            return prev.map((item, i) => i === at && item.type === "tool" ? {
              ...item,
              done: true,
              error: kind === "tool-error",
              result: ev.tool_result ? String(ev.tool_result) : undefined,
            } : item)
          })
          return
        }
        if (kind === "error") {
          setError(String(ev.error || "Request failed"))
          setBusy(false)
          return
        }
        if (kind === "finish") {
          refreshChat()
          setBusy(false)
          setLiveTimeline([])
          turnStartRef.current = -1
          turnSessionRef.current = ""
          setTimeout(() => { refreshChat() }, 60)
          return
        }
        return
      }
      if (ev.type === "notification") {
        const payload: NotificationPayload = {
          title: String(ev.title || "Nene"),
          body: String(ev.body || ""),
          kind: ev.kind ? String(ev.kind) : undefined,
        }
        if (appReadyRef.current) deliverNotification(payload)
        else notifyQueueRef.current.push(payload)
        return
      }
      if (ev.type === "bridge") {
        setBridgeInstalled(Boolean(ev.installed))
        setBridgeOutdated(Boolean(ev.outdated))
        return
      }
      if (ev.type === "config" || ev.type === "runtime") { refresh() }
      if (ev.type === "sessions-updated") { setTimeout(() => { refreshChat(); refresh() }, 60) }
      if (ev.type === "outbound" && ev.channel === "os") {
        setTimeout(() => refreshChat(), 80)
      }
    }
    // Listen both via host event API and our internal emitter
    off = onEvent(handler)
    bootWasm().then(() => {
      setBooting(false)
      refresh()
      setBridgeInstalled(recheckBridge())
      setTimeout(() => setBridgeInstalled(recheckBridge()), 900)
      setTimeout(() => { if (inputRef.current) inputRef.current.focus() }, 120)
      appReadyRef.current = true
      setTimeout(() => {
        const queued = notifyQueueRef.current.splice(0)
        queued.forEach((payload) => deliverNotification(payload))
      }, 450)
    }).catch((e) => {
      setFatal(e instanceof Error ? e.message : String(e))
      setBooting(false)
    })
    return () => { off?.() }
  }, [refresh])

  // The kernel event emitter flattens payload; we need stream type. Listen via window hook too.
  // Kernel's Go wasm emits events through neneHost.emitEvent? Let's attach via onEvent and parse event name from ev.type.
  // Actually kernel js emits: host.onEvent(cb) where event name is first arg. Our host stores listener and kernel calls cb(name, payload)? Check later.

  // stream finish refresh polling while busy
  React.useEffect(() => {
    if (!busy) return
    const id = setInterval(() => {
      const cs = callJSON<ChatState>("chatState")
      if (cs.ok) {
        setChat({ ...cs.data, messages: Array.isArray(cs.data.messages) ? cs.data.messages : [] })
      }
    }, 600)
    return () => clearInterval(id)
  }, [busy])

  React.useEffect(() => {
    if (bottomRef.current) bottomRef.current.scrollIntoView({ behavior: "smooth", block: "end" })
  }, [chat.messages, liveTimeline])

  const modelOptions: HaloSelectOption[] = React.useMemo(() => {
    const opts: HaloSelectOption[] = []
    const providers = Array.isArray(config?.providers) ? config!.providers : []
    for (const p of providers) {
      const pid = String(p.id || "")
      const models = Array.isArray(p.models) ? p.models : []
      for (const m of models) {
        const mid = typeof m === "string" ? m : String((m as { id?: string }).id || "")
        if (!mid) continue
        opts.push({ value: `${pid}/${mid}`, label: mid, sublabel: pid })
      }
      if (models.length === 0 && p.model) opts.push({ value: `${pid}/${String(p.model)}`, label: String(p.model), sublabel: pid })
    }
    opts.unshift({ value: "__default__", label: "Follow default", sublabel: `${config?.default_provider || ""}/${config?.default_model || ""}` })
    return opts
  }, [config])

  const effectiveProvider = chat.provider || config?.default_provider || ""
  const effectiveModel = chat.model || config?.default_model || ""
  const candidate = `${effectiveProvider}/${effectiveModel}`
  const modelValue = modelOptions.some((o) => o.value === candidate) ? candidate : "__default__"

  const refreshChat = React.useCallback(() => {
    const cs = callJSON<ChatState>("chatState")
    if (cs.ok) setChat({ ...cs.data, messages: Array.isArray(cs.data.messages) ? cs.data.messages : [] })
    const ss = callJSON<Session[]>("sessions")
    if (ss.ok) setSessions(Array.isArray(ss.data) ? ss.data : [])
  }, [])

  const sendText = (text: string) => {
    const trimmed = text.trim()
    if (!trimmed || busy) return
    const before = messages.length
    turnStartRef.current = before
    turnSessionRef.current = activeId
    setError("")
    setLiveTimeline([])
    setBusy(true)
    setInput("")
    const r = callOS("send", trimmed)
    if (!r.ok) {
      setBusy(false)
      turnStartRef.current = -1
      turnSessionRef.current = ""
      setError(r.error)
      notifyError(tr("notify.sendFailed"), r.error)
      return
    }
    // Streaming finish/error events drive the UI; no polling here because
    // partial persisted messages polled mid-turn duplicate the live timeline.
  }

  const handleSubmit = () => sendText(input)

  const handleSuggestion = (text: string) => sendText(text)

  const handleStop = () => {
    setBusy(false)
    setLiveTimeline([])
    turnStartRef.current = -1
    turnSessionRef.current = ""
    refreshChat()
  }

  const handleModelChange = (v: string) => {
    const cmd = v === "__default__" ? "/model reset" : `/model ${v}`
    const r = callOS("command", cmd)
    if (!r.ok) { notifyError(tr("notify.modelSwitchFailed"), r.error); return }
    notify(tr("notify.modelUpdated"), v === "__default__" ? tr("notify.modelFollowDefault") : v, "success")
    setTimeout(() => { refreshChat(); refresh() }, 150)
  }

  const handleNew = () => {
    // Already on an empty new conversation: don't create another empty session.
    if (activeId && messages.length === 0) {
      setView("main")
      setMobileOpen(false)
      setTimeout(() => inputRef.current?.focus(), 40)
      return
    }
    if (newChatPendingRef.current) return
    newChatPendingRef.current = true
    const r = callOS("newSession")
    if (!r.ok) {
      newChatPendingRef.current = false
      notifyError(tr("notify.newChatFailed"), r.error)
      return
    }
    setView("main")
    setMobileOpen(false)
    const poll = (attempt: number) => {
      refreshChat()
      refresh()
      if (attempt >= 4) {
        newChatPendingRef.current = false
        inputRef.current?.focus()
        return
      }
      setTimeout(() => poll(attempt + 1), 180)
    }
    setTimeout(() => poll(0), 100)
  }

  const handleSelect = (id: string) => {
    const r = callOS("resume", id)
    if (!r.ok) { notifyError(tr("notify.openChatFailed"), r.error); return }
    setView("main")
    setMobileOpen(false)
    setTimeout(() => { refreshChat(); refresh() }, 120)
  }

  const handleArchive = (id: string) => {
    const r = callOS("archiveSession", id)
    if (!r.ok) { notifyError(tr("notify.archiveFailed"), r.error); return }
    notify(tr("notify.archived"), undefined, "success")
    setTimeout(() => { refreshChat(); refresh() }, 80)
  }

  const handleUnarchive = (id: string) => {
    const r = callOS("unarchiveSession", id)
    if (!r.ok) { notifyError(tr("notify.unarchiveFailed"), r.error); return }
    notify(tr("notify.unarchived"), undefined, "success")
    setTimeout(() => { refreshChat(); refresh() }, 80)
  }

  const handleConfigSaved = (cfg: Config) => {
    setConfig(cfg)
    applyTheme(cfg)
    refresh()
  }

  const messages = chat.messages || []
  const activeId = chat.session?.id || ""
  React.useEffect(() => { messagesRef.current = messages }, [messages])
  const turnMatchesSession = turnSessionRef.current === "" || turnSessionRef.current === activeId
  const visibleMessages = React.useMemo(() => {
    if (!busy || turnStartRef.current < 0) return messages
    if (!turnMatchesSession) return messages
    const start = Math.min(turnStartRef.current, messages.length)
    const before = messages.slice(0, start)
    // During an active turn the kernel persists the user message first and then
    // partial assistant/tool messages; hide those partial rows because the
    // live timeline already renders them in order.
    const turnUser = messages.slice(start).find((m) => m.role === "user")
    return turnUser ? [...before, turnUser] : before
  }, [messages, busy, activeId, turnMatchesSession])
  const activeLiveTimeline = busy && turnMatchesSession ? liveTimeline : []
  const activeBusy = busy && turnMatchesSession
  const activeSession = sessions.find((s) => s.id === activeId)
  const title = activeId ? (activeSession?.title || chat.session?.title || tr("sidebar.newChat")) : "Nene"
  const meta = activeId && messages.length > 0
    ? `${tr("topbar.messages", { count: messages.length })} / ${chat.provider || config?.default_provider || ""}/${chat.model || config?.default_model || ""}`
    : tr("app.personalAgent")

  const toolsDisabled: string[] = React.useMemo(() => {
    const d = (config?.tools as { disabled?: unknown } | undefined)?.disabled
    if (Array.isArray(d)) return d.map(String)
    if (d && typeof d === "object") return Object.entries(d as Record<string, unknown>).filter(([, v]) => Boolean(v)).map(([k]) => k)
    return []
  }, [config])

  const handleToggleTool = (name: string, enabled: boolean) => {
    const cur = config || {}
    const nextDisabled = new Set(toolsDisabled)
    if (enabled) nextDisabled.delete(name)
    else nextDisabled.add(name)
    const next: Config = { ...cur, tools: { ...(cur.tools || {}), disabled: Array.from(nextDisabled) } }
    const res = callOS("saveConfig", JSON.stringify(next))
    if (!res.ok) {
      notifyError(tr("composer.toolsSaveFailed"), res.error)
      return
    }
    setConfig(next)
    notify(tr("composer.toolsSaved"), undefined, "success")
  }

  const handleSetLang = React.useCallback((l: Lang) => {
    setLangState(l)
    document.documentElement.lang = l === "en" ? "en" : "zh-CN"
  }, [])

  const handleRecheckBridge = () => {
    const now = recheckBridge()
    setBridgeInstalled(now)
    setTimeout(() => { setBridgeInstalled(recheckBridge()); setBridgeOutdated(getBridgeInfo().outdated) }, 1500)
  }

  const downloadBridge = () => {
    const a = document.createElement("a")
    a.href = "/nene-bridge.user.js"
    a.download = "nene-bridge.user.js"
    document.body.appendChild(a)
    a.click()
    a.remove()
  }

  const mainPad = sidebarCollapsed ? "md:pl-[68px]" : "md:pl-[272px]"

  if (booting) {
    return (
      <div className="flex h-dvh w-full flex-col items-center justify-center gap-4 bg-background text-foreground">
        <motion.div initial={{ opacity: 0, scale: 0.92 }} animate={{ opacity: 1, scale: 1 }} transition={{ duration: 0.35 }}>
          <LogoMark size={64} />
        </motion.div>
        <div className="flex items-center gap-2 text-[12px] text-muted-foreground">
          <Spinner /> {tr("app.starting")}
        </div>
      </div>
    )
  }

  if (fatal) {
    return (
      <div className="flex h-dvh w-full flex-col items-center justify-center gap-4 bg-background px-6 text-center text-foreground">
        <div className="flex size-12 items-center justify-center rounded-2xl border border-destructive/25 bg-destructive/10 text-destructive"><AlertCircle className="size-5" /></div>
        <div>
          <div className="text-[14px] font-semibold">{tr("app.failedTitle")}</div>
          <div className="mt-1 max-w-[420px] text-[12px] leading-relaxed text-muted-foreground">{fatal}</div>
        </div>
        <HaloButton variant="outline" size="sm" onClick={() => window.location.reload()}>{tr("app.reload")}</HaloButton>
      </div>
    )
  }

  return (
    <I18nProvider lang={lang} setLang={handleSetLang}>
    <div className="relative flex h-dvh w-full overflow-hidden bg-background text-foreground">
      <Sidebar
        sessions={sessions}
        activeId={activeId}
        onNew={handleNew}
        onSelect={handleSelect}
        onArchive={handleArchive}
        onUnarchive={handleUnarchive}
        onSettings={() => { setView("settings"); setMobileOpen(false) }}
        collapsed={sidebarCollapsed}
        onToggle={() => setSidebarCollapsed((c) => !c)}
      />
      {mobileOpen && (
        <div className="fixed inset-0 z-40 bg-black/25 md:hidden" onClick={() => setMobileOpen(false)}>
          <div className="absolute left-2 top-2 bottom-2 w-64 overflow-hidden rounded-xl border border-sidebar-border bg-card shadow-xl" onClick={(e) => e.stopPropagation()}>
            <MobileSidebar
              sessions={sessions}
              activeId={activeId}
              onNew={handleNew}
              onSelect={handleSelect}
              onArchive={handleArchive}
              onUnarchive={handleUnarchive}
              onSettings={() => { setView("settings"); setMobileOpen(false) }}
              onClose={() => setMobileOpen(false)}
            />
          </div>
        </div>
      )}

      <div className={cn("flex min-h-0 min-w-0 flex-1 flex-col border-l border-border/50 bg-canvas transition-[padding] duration-200 ease-out", mainPad)}>
        <AnimatePresence mode="wait" initial={false}>
          {view === "main" && (
            <motion.div
              key="main"
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{ opacity: 0, y: -4 }}
              transition={{ duration: 0.16, ease: [0.25, 0.1, 0.25, 1] }}
              className="flex min-h-0 flex-1 flex-col"
            >
              <div className="relative flex h-[47px] shrink-0 items-center gap-1 px-3">
                <IconButton label={tr("topbar.menu")} onClick={() => setMobileOpen(true)} className="md:hidden"><Menu /></IconButton>
                <div className="pointer-events-none absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 text-center">
                  <div className="max-w-[42vw] truncate text-[12.5px] font-medium leading-[1.4] text-foreground">{title}</div>
                  <div className="text-[11px] leading-[15.5px] text-muted-foreground">{meta}</div>
                </div>
                <div className="flex-1" />
                <IconButton label={tr("topbar.memory")} onClick={() => setView("memory")}><Brain /></IconButton>
                <IconButton label={tr("topbar.files")} onClick={() => setView("files")}><FolderOpen /></IconButton>
                <IconButton label={tr("topbar.logs")} onClick={() => setView("logs")}><Terminal /></IconButton>
                <IconButton label={tr("topbar.linux")} onClick={() => setView("linux")}><Cpu /></IconButton>
              </div>

              <AnimatePresence initial={false}>
                {(!bridgeInstalled || bridgeOutdated) && !bridgeBannerDismissed && (
                  <motion.div
                    initial={{ opacity: 0, height: 0 }}
                    animate={{ opacity: 1, height: "auto" }}
                    exit={{ opacity: 0, height: 0 }}
                    transition={{ duration: 0.22, ease: [0.25, 0.1, 0.25, 1] }}
                    className="overflow-hidden px-6"
                  >
                    <div className="mx-auto mb-2 flex w-full max-w-[820px] flex-col gap-2 rounded-xl border border-border bg-card p-3 sm:flex-row sm:items-center">
                      <div className="flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-secondary text-muted-foreground">
                        <Network className="size-4" />
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="text-[12.5px] font-medium text-foreground">
                          {tr(bridgeOutdated ? "bridge.outdatedTitle" : "bridge.missingTitle")}
                        </div>
                        <div className="mt-0.5 text-[11.5px] leading-[1.45] text-muted-foreground">
                          {tr(bridgeOutdated ? "bridge.outdatedDesc" : "bridge.missingDesc")}
                        </div>
                        {!bridgeOutdated && (
                          <div className="mt-1 text-[11px] leading-[1.45] text-muted-foreground">{tr("bridge.steps")}</div>
                        )}
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        <HaloButton variant="primary" size="sm" onClick={downloadBridge} className="h-[28px]">
                          <Download className="size-3.5" /> {tr(bridgeOutdated ? "bridge.update" : "bridge.install")}
                        </HaloButton>
                        {!bridgeOutdated && (
                          <HaloButton variant="outline" size="sm" onClick={() => window.open("https://www.tampermonkey.net/", "_blank", "noopener")} className="h-[28px]">
                            <ExternalLink className="size-3.5" /> {tr("bridge.tampermonkey")}
                          </HaloButton>
                        )}
                        <HaloButton variant="ghost" size="sm" onClick={handleRecheckBridge} className="h-[28px]">
                          <RefreshCw className="size-3.5" /> {tr("bridge.recheck")}
                        </HaloButton>
                        <HaloButton variant="ghost" size="sm" onClick={() => setBridgeBannerDismissed(true)} className="h-[28px]">
                          {tr("bridge.dismiss")}
                        </HaloButton>
                      </div>
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>

              <ChatView
                messages={visibleMessages}
                busy={activeBusy}
                liveTimeline={activeLiveTimeline}
                error={error}
                input={input}
                onInput={setInput}
                onSubmit={handleSubmit}
                onStop={handleStop}
                modelOptions={modelOptions}
                modelValue={modelValue}
                onModelChange={handleModelChange}
                inputRef={inputRef}
                bottomRef={bottomRef}
                onSuggestion={handleSuggestion}
                toolsDisabled={toolsDisabled}
                onToggleTool={handleToggleTool}
              />
            </motion.div>
          )}

          {view === "settings" && (
            <motion.div key="settings" initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.16 }} className="flex min-h-0 flex-1 flex-col">
              <SettingsView config={config || {}} onBack={() => setView("main")} onSaved={handleConfigSaved} bridgeInstalled={bridgeInstalled} onRecheckBridge={handleRecheckBridge} />
            </motion.div>
          )}
          {view === "memory" && (
            <motion.div key="memory" initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.16 }} className="flex min-h-0 flex-1 flex-col">
              <MemoryView onBack={() => setView("main")} />
            </motion.div>
          )}
          {view === "files" && (
            <motion.div key="files" initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.16 }} className="flex min-h-0 flex-1 flex-col">
              <FilesView onBack={() => setView("main")} />
            </motion.div>
          )}
          {view === "linux" && (
            <motion.div key="linux" initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.16 }} className="flex min-h-0 flex-1 flex-col">
              <LinuxView onBack={() => setView("main")} />
            </motion.div>
          )}
          {view === "logs" && (
            <motion.div key="logs" initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.16 }} className="flex min-h-0 flex-1 flex-col">
              <LogsView onBack={() => setView("main")} />
            </motion.div>
          )}
        </AnimatePresence>
      </div>
      <PolishedToaster />
    </div>
    </I18nProvider>
  )
}

function MobileSidebar({ sessions, activeId, onNew, onSelect, onArchive, onUnarchive, onSettings, onClose }: {
  sessions: Session[]
  activeId: string
  onNew: () => void
  onSelect: (id: string) => void
  onArchive: (id: string) => void
  onUnarchive: (id: string) => void
  onSettings: () => void
  onClose: () => void
}) {
  const { t } = useI18n()
  const activeSessions = sessions.filter((s) => !s.archived)
  const archivedSessions = sessions.filter((s) => s.archived)
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-2">
        <LogoMark size={24} className="mr-0.5 rounded-[7px]" />
        <IconButton label={t("sidebar.newChat")} onClick={onNew}><span className="text-[16px] leading-none">+</span></IconButton>
        <div className="flex-1" />
        <IconButton label={t("settings.back")} onClick={onClose}><span className="text-[14px] leading-none">×</span></IconButton>
      </div>
      <div className="os-scroll flex-1 overflow-y-auto px-2 pb-2">
        <div className="flex flex-col gap-[3.25px]">
          {activeSessions.map((s) => {
            const active = s.id === activeId
            return (
              <div key={s.id} className="group relative">
                <HaloButton variant="ghost" onClick={() => onSelect(s.id)} className={cn("h-[29.3px] w-full justify-start rounded-xl px-2.5 pr-8 text-left text-[13px] font-normal", active ? "bg-secondary font-medium text-sidebar-accent-foreground hover:bg-secondary hover:text-sidebar-accent-foreground" : "text-sidebar-foreground hover:bg-muted/60")}>
                  <span className="min-w-0 flex-1 truncate">{s.title || t("sidebar.newChat")}</span>
                </HaloButton>
                <IconButton label={t("sidebar.archive")} onClick={(e) => { e.stopPropagation(); onArchive(s.id) }} className="absolute right-1 top-1/2 size-[22px] -translate-y-1/2 opacity-0 group-hover:opacity-100 [&_svg]:size-3">
                  <Archive />
                </IconButton>
              </div>
            )
          })}
          {archivedSessions.length > 0 && (
            <div className="mt-2 px-2.5 pb-1 pt-1 text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">{t("sidebar.archived")}</div>
          )}
          {archivedSessions.map((s) => (
            <div key={s.id} className="group relative">
              <HaloButton variant="ghost" onClick={() => onUnarchive(s.id)} className="h-[29.3px] w-full justify-start rounded-xl px-2.5 pr-8 text-left text-[13px] font-normal text-muted-foreground hover:bg-muted/50">
                <span className="min-w-0 flex-1 truncate">{s.title || t("sidebar.newChat")}</span>
              </HaloButton>
              <IconButton label={t("sidebar.unarchive")} onClick={(e) => { e.stopPropagation(); onUnarchive(s.id) }} className="absolute right-1 top-1/2 size-[22px] -translate-y-1/2 [&_svg]:size-3">
                <ArchiveRestore />
              </IconButton>
            </div>
          ))}
        </div>
      </div>
      <div className="p-2">
        <HaloButton variant="ghost" onClick={onSettings} className="h-[32px] w-full justify-start rounded-[7px] px-2.5 text-[12.5px] font-normal text-sidebar-foreground hover:bg-muted/60">{t("sidebar.settings")}</HaloButton>
      </div>
    </div>
  )
}
