"use client"
import * as React from "react"
import { motion, AnimatePresence } from "motion/react"
import { Wrench, Check, AlertCircle, Copy } from "lucide-react"
import type { Message, TimelineItem } from "@/lib/types"
import { LogoMark, TypingDots, Spinner, IconButton } from "@/components/ui-bits"
import { Markstream } from "@/components/markstream"
import { HaloButton } from "@/components/ui/halo-button"
import { Composer } from "@/components/composer"
import type { HaloSelectOption } from "@/components/select-control"
import { notify } from "@/lib/notice"
import { useI18n } from "@/lib/i18n"

interface ChatViewProps {
  messages: Message[]
  busy: boolean
  liveTimeline: TimelineItem[]
  error?: string
  input: string
  onInput: (v: string) => void
  onSubmit: () => void
  onStop: () => void
  modelOptions: HaloSelectOption[]
  modelValue: string
  onModelChange: (v: string) => void
  inputRef: React.RefObject<HTMLTextAreaElement | null>
  bottomRef: React.RefObject<HTMLDivElement | null>
  onSuggestion: (text: string) => void
  toolsDisabled: string[]
  onToggleTool: (name: string, enabled: boolean) => void
}

function ToolRow({ t }: { t: Extract<TimelineItem, { type: "tool" }> }) {
  return (
    <div className="flex items-center gap-2 rounded-[8px] border border-border/70 bg-muted/35 px-2.5 py-1.5 text-[11.5px] text-muted-foreground">
      {t.done ? <Check className="size-3 text-emerald-500" /> : <Spinner className="size-3" />}
      <Wrench className="size-3 opacity-60" />
      <span className="font-medium text-foreground/80">{t.name}</span>
      {t.args && <span className="min-w-0 flex-1 truncate font-mono text-[10.5px] opacity-70">{t.args}</span>}
      {t.error && <AlertCircle className="size-3 text-destructive" />}
    </div>
  )
}

function UserBubble({ content }: { content: string }) {
  const { t } = useI18n()
  const [copied, setCopied] = React.useState(false)
  return (
    <div className="group flex justify-end">
      <div className="relative max-w-[80%]">
        <div className="whitespace-pre-wrap rounded-[24px_4px_24px_24px] bg-chat-user-bg px-[13px] py-[9.75px] text-[13px] leading-[1.5] text-chat-user-fg">
          {content}
        </div>
        <IconButton
          label={t("composer.copyMessage")}
          onClick={() => { navigator.clipboard?.writeText(content); setCopied(true); notify(t("notify.copied")); setTimeout(() => setCopied(false), 1200) }}
          className="absolute -left-7 top-1.5 size-6 opacity-0 transition-opacity group-hover:opacity-100"
        >
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
        </IconButton>
      </div>
    </div>
  )
}

function AssistantMessage({ content }: { content: string }) {
  return (
    <div className="w-full min-w-0">
      <Markstream content={content} final />
    </div>
  )
}

type HistoryItem =
  | { kind: "user"; content: string }
  | { kind: "text"; content: string }
  | { kind: "tool"; tool: Extract<TimelineItem, { type: "tool" }> }

function argsToString(v: unknown): string {
  if (v === null || v === undefined) return ""
  if (typeof v === "string") return v
  try { return JSON.stringify(v) } catch { return String(v) }
}

function toolNameOf(tc: { name?: string; function?: { name?: string } }): string {
  return String(tc.function?.name || tc.name || "tool")
}
function toolArgsOf(tc: { arguments?: unknown; function?: { arguments?: unknown } }): string {
  return argsToString(tc.function?.arguments ?? tc.arguments)
}

function buildHistoryItems(messages: Message[]): HistoryItem[] {
  const toolMessages: { index: number; message: Message; used: boolean }[] = []
  messages.forEach((m, index) => {
    if (m.role === "tool") toolMessages.push({ index, message: m, used: false })
  })
  const takeToolResult = (id: string | undefined, name: string): { result?: string; index?: number } => {
    let found = id ? toolMessages.find((t) => !t.used && String(t.message.tool_call_id || "") === id) : undefined
    if (!found && name) {
      found = toolMessages.find((t) => !t.used && String(t.message.name || t.message.tool_name || "") === name)
    }
    if (!found) {
      const remaining = toolMessages.filter((t) => !t.used)
      if (remaining.length === 1) {
        const rname = String(remaining[0].message.name || remaining[0].message.tool_name || "")
        if (!name || !rname) found = remaining[0]
      }
    }
    if (!found) return {}
    found.used = true
    return { result: String(found.message.content || ""), index: found.index }
  }
  const items: HistoryItem[] = []
  for (let mi = 0; mi < messages.length; mi++) {
    const m = messages[mi]
    if (m.role === "user") {
      items.push({ kind: "user", content: m.content || "" })
      continue
    }
    if (m.role === "assistant") {
      if (m.content?.trim()) items.push({ kind: "text", content: m.content })
      for (const tc of m.tool_calls || []) {
        const id = tc.id ? String(tc.id) : undefined
        const name = toolNameOf(tc)
        const { result } = takeToolResult(id, name)
        items.push({
          kind: "tool",
          tool: {
            type: "tool",
            id,
            name,
            args: toolArgsOf(tc),
            result,
            done: result !== undefined,
            error: Boolean(result?.startsWith("Error:")),
          },
        })
      }
      continue
    }
    if (m.role === "tool") {
      const entry = toolMessages.find((t) => t.index === mi)
      if (entry?.used) continue
      if (entry) entry.used = true
      const result = String(m.content || "")
      items.push({
        kind: "tool",
        tool: {
          type: "tool",
          id: m.tool_call_id ? String(m.tool_call_id) : undefined,
          name: String(m.name || m.tool_name || "tool"),
          result,
          done: true,
          error: result.startsWith("Error:"),
        },
      })
      continue
    }
    if (m.role === "summary" && m.content?.trim()) items.push({ kind: "text", content: m.content })
  }
  return items
}

export function ChatView(props: ChatViewProps) {
  const { t } = useI18n()
  const { messages, busy, liveTimeline, error, input, onInput, onSubmit, onStop, modelOptions, modelValue, onModelChange, inputRef, bottomRef, onSuggestion, toolsDisabled, onToggleTool } = props
  const hasMessages = messages.length > 0 || busy || liveTimeline.length > 0
  const historyItems = React.useMemo(() => buildHistoryItems(messages), [messages])
  const home = !hasMessages
  const SUGGESTIONS = [t("home.suggestion1"), t("home.suggestion2"), t("home.suggestion3"), t("home.suggestion4")]

  if (home) {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center overflow-y-auto px-6 pb-10 pt-4">
        <motion.div
          initial={{ opacity: 0, y: 10, scale: 0.98 }}
          animate={{ opacity: 1, y: 0, scale: 1 }}
          transition={{ duration: 0.36, ease: [0.25, 0.1, 0.25, 1] }}
          className="flex w-full max-w-[494px] flex-col items-center"
        >
          <motion.div
            initial={{ opacity: 0, scale: 0.9 }}
            animate={{ opacity: 1, scale: 1 }}
            transition={{ duration: 0.4, delay: 0.04, ease: [0.25, 0.1, 0.25, 1] }}
          >
            <LogoMark size={78} />
          </motion.div>
          <h1 className="mt-[19.5px] text-center font-serif text-[29.25px] font-semibold leading-[32.5px] tracking-[-0.73px] text-foreground">
            {t("home.heroTitle")}
          </h1>
          <p className="mt-[9.7px] text-center text-[12.5px] leading-[1.4] text-muted-foreground">
            {t("home.heroSubtitle")}
          </p>
          <div className="mt-[26px] w-full max-w-[494px]">
            <Composer
              value={input}
              onChange={onInput}
              onSubmit={onSubmit}
              onStop={onStop}
              busy={busy}
              modelOptions={modelOptions}
              modelValue={modelValue}
              onModelChange={onModelChange}
              home
              inputRef={inputRef}
              toolsDisabled={toolsDisabled}
              onToggleTool={onToggleTool}
            />
          </div>
          <div className="mt-[19.5px] flex flex-wrap items-center justify-center gap-[4.875px]">
            {SUGGESTIONS.map((s, i) => (
              <motion.div
                key={s}
                initial={{ opacity: 0, y: 6 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ delay: 0.16 + i * 0.06, duration: 0.24, ease: "easeOut" }}
                whileHover={{ y: -1 }}
              >
                <HaloButton
                  variant="ghost"
                  size="sm"
                  onClick={() => onSuggestion(s)}
                  disabled={busy}
                  className="max-w-full rounded-full border border-border/50 bg-muted/40 px-[9.75px] py-[3.25px] text-[11px] font-medium leading-[15.5px] text-foreground/80 transition-colors hover:border-border/80 hover:bg-muted hover:text-foreground disabled:opacity-50"
                >
                  {s}
                </HaloButton>
              </motion.div>
            ))}
          </div>
          {error && (
            <div className="mt-4 flex items-center gap-2 rounded-[9px] border border-destructive/25 bg-destructive/8 px-3 py-2 text-[12px] text-destructive">
              <AlertCircle className="size-3.5 shrink-0" /> {error}
            </div>
          )}
        </motion.div>
      </div>
    )
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[820px] flex-col gap-[18px] px-6 py-6">
          <AnimatePresence initial={false}>
            {historyItems.map((item, i) => {
              if (item.kind === "user") {
                return (
                  <motion.div key={`u-${i}`} initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.2, ease: "easeOut" }}>
                    <UserBubble content={item.content} />
                  </motion.div>
                )
              }
              if (item.kind === "text") {
                return (
                  <motion.div key={`a-${i}`} initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.22, ease: "easeOut" }}>
                    <AssistantMessage content={item.content} />
                  </motion.div>
                )
              }
              return (
                <motion.div key={`t-${i}`} initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.18, ease: "easeOut" }}>
                  <ToolRow t={item.tool} />
                </motion.div>
              )
            })}
          </AnimatePresence>

          {busy && liveTimeline.length === 0 && (
            <div className="flex h-7 items-center gap-2 text-[12.5px] text-muted-foreground">
              <TypingDots />
              <span>{t("composer.thinking")}</span>
            </div>
          )}

          {liveTimeline.length > 0 && (
            <div className="flex w-full flex-col gap-3">
              {liveTimeline.map((item, i) => (
                item.type === "text" ? (
                  <motion.div key={`live-text-${i}`} initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.14 }} className="w-full min-w-0">
                    <Markstream content={item.content} final={!busy} />
                  </motion.div>
                ) : (
                  <motion.div key={`live-tool-${item.id || i}`} initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.14 }}>
                    <ToolRow t={item} />
                  </motion.div>
                )
              ))}
            </div>
          )}

          {error && (
            <div className="flex items-center gap-2 rounded-[9px] border border-destructive/25 bg-destructive/8 px-3 py-2 text-[12px] text-destructive">
              <AlertCircle className="size-3.5 shrink-0" /> {error}
            </div>
          )}
          <div ref={bottomRef} className="h-px" />
        </div>
      </div>

      <div className="shrink-0 px-6 pb-[9.75px] pt-1">
        <div className="mx-auto w-full max-w-[820px]">
          <Composer
            value={input}
            onChange={onInput}
            onSubmit={onSubmit}
            onStop={onStop}
            busy={busy}
            modelOptions={modelOptions}
            modelValue={modelValue}
            onModelChange={onModelChange}
            inputRef={inputRef}
            toolsDisabled={toolsDisabled}
            onToggleTool={onToggleTool}
          />
        </div>
      </div>
    </div>
  )
}
