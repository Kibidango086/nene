"use client"
import * as React from "react"
import { motion } from "motion/react"
import { ArrowUp, Square, Paperclip, SlidersHorizontal, Sparkles, FileText, X } from "lucide-react"
import { HaloTextarea } from "@/components/ui/halo-input"
import { SelectControl, type HaloSelectOption } from "@/components/select-control"
import { HaloButton } from "@/components/ui/halo-button"
import { HaloSwitch } from "@/components/ui/halo-switch"
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover"
import {
  PromptLibrary,
  PromptLibraryTrigger,
  PromptLibraryContent,
  PromptLibrarySearch,
  PromptLibraryList,
  PromptLibraryEmpty,
  PromptLibraryGroup,
  PromptLibraryItem,
  type Prompt,
} from "@/components/ui/prompt-library"
import { uploadFileToVFS } from "@/lib/files"
import { notify, notifyError } from "@/lib/notice"
import { useI18n } from "@/lib/i18n"
import { cn } from "@/lib/utils"

const TOOL_KEYS = [
  "shell", "read_file", "write_file", "list_files", "web_search", "web_fetch", "think",
  "memory_store", "memory_recall", "memory_forget", "memory_note", "message",
  "history_search", "history_read", "spawn", "schedule", "notify",
]

interface ComposerProps {
  value: string
  onChange: (v: string) => void
  onSubmit: () => void
  onStop: () => void
  busy: boolean
  modelOptions: HaloSelectOption[]
  modelValue: string
  onModelChange: (v: string) => void
  home?: boolean
  inputRef?: React.RefObject<HTMLTextAreaElement | null>
  toolsDisabled: string[]
  onToggleTool: (name: string, enabled: boolean) => void
}

export function Composer({ value, onChange, onSubmit, onStop, busy, modelOptions, modelValue, onModelChange, home, inputRef, toolsDisabled, onToggleTool }: ComposerProps) {
  const { t, lang } = useI18n()
  const ref = React.useRef<HTMLTextAreaElement | null>(null)
  const fileRef = React.useRef<HTMLInputElement | null>(null)
  const [focused, setFocused] = React.useState(false)
  const [toolsOpen, setToolsOpen] = React.useState(false)
  const [attachments, setAttachments] = React.useState<{ name: string; path: string; size: number; binary?: boolean }[]>([])
  const [dragOver, setDragOver] = React.useState(false)

  const setRef = (el: HTMLTextAreaElement | null) => {
    ref.current = el
    if (inputRef) inputRef.current = el
  }

  React.useEffect(() => {
    const el = ref.current
    if (!el) return
    el.style.height = "auto"
    el.style.height = `${Math.min(200, Math.max(home ? 52 : 44, el.scrollHeight))}px`
  }, [value, home])

  const prompts: Prompt[] = React.useMemo(() => [
    { id: "chat", title: t("prompt.chat.title"), description: t("prompt.chat.desc"), prompt: t("prompt.chat.body"), category: "Daily" },
    { id: "decide", title: t("prompt.decide.title"), description: t("prompt.decide.desc"), prompt: t("prompt.decide.body"), category: "Daily" },
    { id: "plan", title: t("prompt.plan.title"), description: t("prompt.plan.desc"), prompt: t("prompt.plan.body"), category: "Daily" },
    { id: "summarize", title: t("prompt.summarize.title"), description: t("prompt.summarize.desc"), prompt: t("prompt.summarize.body"), category: "Writing" },
    { id: "draft", title: t("prompt.draft.title"), description: t("prompt.draft.desc"), prompt: t("prompt.draft.body"), category: "Writing" },
    { id: "research", title: t("prompt.research.title"), description: t("prompt.research.desc"), prompt: t("prompt.research.body"), category: "Research" },
    { id: "organize", title: t("prompt.organize.title"), description: t("prompt.organize.desc"), prompt: t("prompt.organize.body"), category: "Notes" },
    { id: "explain", title: t("prompt.explain.title"), description: t("prompt.explain.desc"), prompt: t("prompt.explain.body"), category: "Learning" },
    { id: "translate", title: t("prompt.translate.title"), description: t("prompt.translate.desc"), prompt: t("prompt.translate.body"), category: "Writing" },
  ], [t, lang])

  const insertPrompt = (text: string) => {
    const next = value ? `${value}${value.endsWith("\n") ? "" : "\n"}${text}` : text
    onChange(next)
    requestAnimationFrame(() => {
      const el = ref.current
      if (el) {
        el.focus()
        el.setSelectionRange(next.length, next.length)
      }
    })
  }

  const handleFiles = async (files: FileList | File[] | null) => {
    if (!files || files.length === 0) return
    const list = Array.isArray(files) ? files : Array.from(files)
    const added: { name: string; path: string; size: number; binary?: boolean }[] = []
    for (const file of list) {
      try {
        const up = await uploadFileToVFS(file)
        added.push({ name: up.name, path: up.mentionPath, size: up.size, binary: up.binary })
        notify(t("composer.attachDone", { name: up.name }), up.binary ? `${up.mentionPath} (${up.base64Path})` : up.mentionPath, "success")
      } catch (e) {
        notifyError(t("composer.attachFailed"), e instanceof Error ? e.message : file.name)
      }
    }
    if (added.length > 0) {
      setAttachments((prev) => {
        const existing = new Set(prev.map((a) => a.path))
        return [...prev, ...added.filter((a) => !existing.has(a.path))]
      })
      const mentions = added.map((a) => `@file:${a.path}`).join(" ")
      onChange(`${value}${value && !/\s$/.test(value) ? " " : ""}${mentions} `)
    }
    if (fileRef.current) fileRef.current.value = ""
  }

  const removeAttachment = (path: string) => {
    setAttachments((prev) => prev.filter((a) => a.path !== path))
    const mention = `@file:${path}`
    onChange(value.replace(mention, "").replace(/[ \t]{2,}/g, " ").trimStart())
  }

  const canSend = value.trim().length > 0 && !busy

  return (
    <motion.div
      layout
      initial={false}
      animate={{
        borderColor: focused ? "color-mix(in srgb, var(--foreground) 26%, transparent)" : "var(--border)",
        boxShadow: focused ? "0 2px 14px -8px rgba(0,0,0,0.18)" : "0 0 0 0 rgba(0,0,0,0)",
      }}
      transition={{ duration: 0.18, ease: [0.25, 0.1, 0.25, 1] }}
      onDragOver={(e) => { if (e.dataTransfer?.types?.includes("Files")) { e.preventDefault(); setDragOver(true) } }}
      onDragLeave={() => setDragOver(false)}
      onDrop={(e) => { if (e.dataTransfer?.files?.length) { e.preventDefault(); setDragOver(false); void handleFiles(e.dataTransfer.files) } }}
      className={cn("w-full rounded-[18.875px] border bg-[var(--composer-bg)] transition-shadow", dragOver && "ring-2 ring-ring/25")}
    >
      <div className="px-[11px] pt-[9.75px] pb-[4.9px]">
        <HaloTextarea
          ref={setRef}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              if (canSend) onSubmit()
            }
          }}
          rows={1}
          placeholder={home ? t("composer.placeholderHome") : t("composer.placeholderChat")}
          className="min-h-[44px] text-[13px] leading-[1.55] text-foreground placeholder:text-muted-foreground/85"
        />

        {attachments.length > 0 && (
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
            {attachments.map((a) => (
              <motion.span
                key={a.path}
                layout
                initial={{ opacity: 0, y: 4 }}
                animate={{ opacity: 1, y: 0 }}
                className="inline-flex h-[22px] items-center gap-1 rounded-full border border-border bg-secondary/60 pl-2 pr-0.5 text-[11px] text-secondary-foreground"
                title={a.path}
              >
                <FileText className="size-3 opacity-60" />
                <span className="max-w-[160px] truncate">{a.name}</span>
                <span className="text-[10px] text-muted-foreground">{a.size < 1024 ? `${a.size} B` : `${(a.size / 1024).toFixed(a.size < 10240 ? 1 : 0)} KB`}{a.binary ? " / bin" : ""}</span>
                <HaloButton
                  variant="ghost"
                  size="icon"
                  aria-label={t("composer.removeAttachment")}
                  onClick={() => removeAttachment(a.path)}
                  className="size-[18px] rounded-full [&_svg]:size-2.5"
                >
                  <X />
                </HaloButton>
              </motion.span>
            ))}
          </div>
        )}

        <div className="mt-1.5 flex h-[29.3px] items-center gap-0.5">
          <input
            ref={fileRef}
            type="file"
            multiple
            className="hidden"
            onChange={(e) => { void handleFiles(e.target.files) }}
          />
          <HaloButton
            variant="ghost"
            size="icon"
            className="size-[26px] rounded-full [&_svg]:size-[14px]"
            aria-label={t("composer.attach")}
            title={`${t("composer.attach")} / ${t("composer.attachHint")}`}
            onClick={() => fileRef.current?.click()}
          >
            <Paperclip />
          </HaloButton>

          <Popover open={toolsOpen} onOpenChange={setToolsOpen}>
            <PopoverAnchor>
              <HaloButton
                variant="ghost"
                size="icon"
                className={cn("size-[26px] rounded-full [&_svg]:size-[14px]", toolsOpen && "bg-accent text-foreground")}
                aria-label={t("composer.tools")}
                title={t("composer.tools")}
                onClick={() => setToolsOpen((o) => !o)}
              >
                <SlidersHorizontal />
              </HaloButton>
            </PopoverAnchor>
            <PopoverContent side="top" align="start" sideOffset={8} className="w-[268px] rounded-xl border-border bg-popover p-2 shadow-[0_8px_28px_-12px_rgba(0,0,0,0.25)]">
              <div className="px-1.5 pb-1.5 pt-1">
                <div className="text-[12.5px] font-semibold text-foreground">{t("composer.toolsTitle")}</div>
                <div className="mt-0.5 text-[11px] leading-[1.4] text-muted-foreground">{t("composer.toolsHint")}</div>
              </div>
              <div className="os-scroll max-h-[260px] overflow-y-auto">
                {TOOL_KEYS.map((name) => (
                  <div key={name} className="flex items-center justify-between gap-2 rounded-[7px] px-1.5 py-1.5 hover:bg-secondary/60">
                    <span className="text-[12px] text-foreground">{t(`tools.${name}`)}</span>
                    <HaloSwitch
                      size="sm"
                      checked={!toolsDisabled.includes(name)}
                      onCheckedChange={(v) => onToggleTool(name, v)}
                    />
                  </div>
                ))}
              </div>
            </PopoverContent>
          </Popover>

          <PromptLibrary prompts={prompts} onInsert={insertPrompt}>
            <PromptLibraryTrigger
              className="size-[26px] rounded-full p-0 text-muted-foreground hover:bg-accent hover:text-foreground [&_svg]:size-[14px]"
              aria-label={t("composer.prompts")}
              title={t("composer.prompts")}
            >
              <Sparkles />
            </PromptLibraryTrigger>
            <PromptLibraryContent className="rounded-xl border-border bg-popover p-0 shadow-[0_8px_28px_-12px_rgba(0,0,0,0.25)]">
              <PromptLibrarySearch placeholder={t("composer.promptsSearch")} />
              <PromptLibraryList>
                <PromptLibraryEmpty>{t("composer.promptsEmpty")}</PromptLibraryEmpty>
                <PromptLibraryGroup heading={t("composer.promptsTitle")}>
                  {prompts.map((p) => (
                    <PromptLibraryItem key={p.id} prompt={p} />
                  ))}
                </PromptLibraryGroup>
              </PromptLibraryList>
              <div className="rounded-b-[9px] bg-muted/30 px-3 py-1.5 text-[10.5px] text-muted-foreground">{t("composer.promptsHint")}</div>
            </PromptLibraryContent>
          </PromptLibrary>

          <div className="flex-1" />
          <SelectControl
            compact
            value={modelValue}
            onValueChange={onModelChange}
            options={modelOptions.length ? modelOptions : [{ value: "", label: t("composer.noModel") }]}
            triggerClassName="max-w-[210px] gap-1 px-1.5 text-[11.5px]"
          />
          <div className="mx-0.5 h-[14px] w-px bg-border/70" />
          {busy ? (
            <HaloButton
              variant="destructive"
              size="icon"
              onClick={onStop}
              aria-label={t("composer.stop")}
              title={t("composer.stop")}
              className="size-[26px] rounded-full [&_svg]:size-[12px]"
            >
              <Square className="fill-current" />
            </HaloButton>
          ) : (
            <HaloButton
              variant="primary"
              size="icon"
              onClick={onSubmit}
              disabled={!canSend}
              aria-label={t("composer.send")}
              title={t("composer.send")}
              className={cn(
                "size-[26px] rounded-full [&_svg]:size-[14px]",
                canSend ? "bg-primary text-primary-foreground" : "bg-muted text-muted-foreground opacity-60"
              )}
            >
              <ArrowUp />
            </HaloButton>
          )}
        </div>
      </div>
    </motion.div>
  )
}
