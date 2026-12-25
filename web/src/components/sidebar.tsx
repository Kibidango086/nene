"use client"
import * as React from "react"
import { motion, AnimatePresence } from "motion/react"
import { Plus, Search, Settings2, MessageSquare, PanelLeftClose, PanelLeftOpen, Archive, ArchiveRestore, ChevronDown } from "lucide-react"
import type { Session } from "@/lib/types"
import { HaloInput } from "@/components/ui/halo-input"
import { HaloButton } from "@/components/ui/halo-button"
import { IconButton, LogoMark } from "@/components/ui-bits"
import { useI18n } from "@/lib/i18n"
import { cn } from "@/lib/utils"

interface SidebarProps {
  sessions: Session[]
  activeId: string
  onNew: () => void
  onSelect: (id: string) => void
  onArchive: (id: string) => void
  onUnarchive: (id: string) => void
  onSettings: () => void
  collapsed: boolean
  onToggle: () => void
}

export function Sidebar({ sessions, activeId, onNew, onSelect, onArchive, onUnarchive, onSettings, collapsed, onToggle }: SidebarProps) {
  const { t } = useI18n()
  const [searching, setSearching] = React.useState(false)
  const [query, setQuery] = React.useState("")
  const [showArchived, setShowArchived] = React.useState(false)
  const inputRef = React.useRef<HTMLInputElement>(null)
  React.useEffect(() => { if (searching) inputRef.current?.focus() }, [searching])

  const match = (s: Session) => !query.trim() || (s.title || t("sidebar.newChat")).toLowerCase().includes(query.trim().toLowerCase())
  const activeSessions = sessions.filter((s) => !s.archived && match(s))
  const archivedSessions = sessions.filter((s) => s.archived && match(s))
  const archivedTotal = sessions.filter((s) => s.archived).length

  if (collapsed) {
    return (
      <div className="fixed left-2 top-2 bottom-2 z-30 hidden w-[52px] flex-col items-center gap-1.5 rounded-xl border border-sidebar-border bg-card py-2 shadow-[0_1px_2px_rgba(15,23,42,0.04),0_6px_16px_-8px_rgba(15,23,42,0.07)] md:flex dark:shadow-[0_1px_2px_rgba(0,0,0,0.25),0_6px_16px_-8px_rgba(0,0,0,0.35)]">
        <LogoMark size={28} className="mb-1 rounded-[8px]" />
        <IconButton label={t("sidebar.newChat")} onClick={onNew}><Plus /></IconButton>
        <IconButton label={t("sidebar.expand")} onClick={onToggle}><PanelLeftOpen /></IconButton>
        <div className="flex-1" />
        <IconButton label={t("sidebar.settings")} onClick={onSettings}><Settings2 /></IconButton>
      </div>
    )
  }

  return (
    <motion.aside
      initial={{ opacity: 0, x: -10 }}
      animate={{ opacity: 1, x: 0 }}
      transition={{ duration: 0.24, ease: [0.25, 0.1, 0.25, 1] }}
      className="fixed left-2 top-2 bottom-2 z-30 hidden w-64 flex-col overflow-hidden rounded-xl border border-sidebar-border bg-card shadow-[0_1px_2px_rgba(15,23,42,0.04),0_6px_16px_-8px_rgba(15,23,42,0.07)] md:flex dark:shadow-[0_1px_2px_rgba(0,0,0,0.25),0_6px_16px_-8px_rgba(0,0,0,0.35)]"
    >
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-2">
        <LogoMark size={24} className="mr-0.5 rounded-[7px]" />
        <IconButton label={t("sidebar.newChat")} onClick={onNew}><Plus /></IconButton>
        <IconButton label={t("sidebar.search")} onClick={() => { setSearching((s) => !s); setQuery("") }}><Search /></IconButton>
        <IconButton
          label={showArchived ? t("sidebar.hideArchived") : t("sidebar.showArchived")}
          onClick={() => setShowArchived((v) => !v)}
          className={cn(showArchived && "bg-accent text-foreground")}
        >
          <Archive />
        </IconButton>
        <div className="flex-1" />
        <IconButton label={t("sidebar.collapse")} onClick={onToggle}><PanelLeftClose /></IconButton>
      </div>

      <AnimatePresence initial={false}>
        {searching && (
          <motion.div
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.18, ease: [0.25, 0.1, 0.25, 1] }}
            className="overflow-hidden px-2 pb-2"
          >
            <HaloInput
              ref={inputRef}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("sidebar.searchThreads")}
              shellClassName="h-[30px] rounded-[7px] bg-secondary/50 text-[12px]"
              leadingSlot={<Search className="size-3.5 text-muted-foreground" />}
            />
          </motion.div>
        )}
      </AnimatePresence>

      <div className="os-scroll flex-1 overflow-y-auto px-2 pb-2">
        <div className="flex flex-col gap-[3.25px]">
          {activeSessions.length === 0 && archivedSessions.length === 0 && (
            <div className="px-2.5 py-6 text-center text-[11.5px] leading-relaxed text-muted-foreground">
              {query ? t("sidebar.noMatchingThreads") : t("sidebar.noConversations")}
            </div>
          )}
          {activeSessions.map((s) => {
            const active = s.id === activeId
            const title = s.title || t("sidebar.newChat")
            return (
              <div key={s.id} className="group relative">
                <HaloButton
                  variant="ghost"
                  onClick={() => onSelect(s.id)}
                  className={cn(
                    "relative h-[29.3px] w-full justify-start gap-2 rounded-xl px-2.5 pr-8 text-left text-[13px] font-normal transition-colors duration-150 outline-none focus-visible:ring-2 focus-visible:ring-ring/30",
                    active ? "font-medium text-sidebar-accent-foreground hover:bg-transparent hover:text-sidebar-accent-foreground" : "text-sidebar-foreground hover:bg-muted/60 hover:text-foreground"
                  )}
                >
                  {active && (
                    <motion.span
                      layoutId="alma-thread-active"
                      className="absolute inset-0 -z-10 rounded-xl bg-secondary shadow-xs"
                      transition={{ type: "spring", stiffness: 520, damping: 38 }}
                    />
                  )}
                  <MessageSquare className={cn("size-[13px] shrink-0 transition-opacity", active ? "opacity-80" : "opacity-35 group-hover:opacity-60")} />
                  <span className="min-w-0 flex-1 truncate">{title}</span>
                </HaloButton>
                <IconButton
                  label={t("sidebar.archive")}
                  onClick={(e) => { e.stopPropagation(); onArchive(s.id) }}
                  className="absolute right-1 top-1/2 size-[22px] -translate-y-1/2 opacity-0 transition-opacity group-hover:opacity-100 [&_svg]:size-3"
                >
                  <Archive />
                </IconButton>
              </div>
            )
          })}
        </div>

        <AnimatePresence initial={false}>
          {showArchived && (
            <motion.div
              initial={{ opacity: 0, height: 0 }}
              animate={{ opacity: 1, height: "auto" }}
              exit={{ opacity: 0, height: 0 }}
              transition={{ duration: 0.2, ease: [0.25, 0.1, 0.25, 1] }}
              className="overflow-hidden"
            >
              <div className="mt-3 flex items-center gap-1.5 px-2 pb-1.5 pt-1 text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">
                <Archive className="size-3 opacity-60" />
                <span>{t("sidebar.archived")}</span>
                <span className="tabular-nums opacity-70">{archivedTotal}</span>
                <ChevronDown className="ml-auto size-3 opacity-50" />
              </div>
              <div className="flex flex-col gap-[3.25px]">
                {archivedSessions.length === 0 && (
                  <div className="px-2.5 py-3 text-[11.5px] text-muted-foreground">{t("sidebar.noArchived")}</div>
                )}
                {archivedSessions.map((s) => (
                  <div key={s.id} className="group relative">
                    <HaloButton
                      variant="ghost"
                      onClick={() => onUnarchive(s.id)}
                      className="h-[29.3px] w-full justify-start gap-2 rounded-xl px-2.5 pr-8 text-left text-[13px] font-normal text-muted-foreground hover:bg-muted/50 hover:text-foreground"
                    >
                      <MessageSquare className="size-[13px] shrink-0 opacity-35" />
                      <span className="min-w-0 flex-1 truncate">{s.title || t("sidebar.newChat")}</span>
                    </HaloButton>
                    <IconButton
                      label={t("sidebar.unarchive")}
                      onClick={(e) => { e.stopPropagation(); onUnarchive(s.id) }}
                      className="absolute right-1 top-1/2 size-[22px] -translate-y-1/2 opacity-0 transition-opacity group-hover:opacity-100 [&_svg]:size-3"
                    >
                      <ArchiveRestore />
                    </IconButton>
                  </div>
                ))}
              </div>
            </motion.div>
          )}
        </AnimatePresence>
      </div>

      <div className="p-2">
        <HaloButton
          variant="ghost"
          onClick={onSettings}
          className="h-[32px] w-full justify-start gap-2 rounded-[7px] px-2.5 text-[12.5px] font-normal text-sidebar-foreground hover:bg-muted/60 hover:text-foreground"
        >
          <Settings2 className="size-[14px] opacity-70" />
          <span className="flex-1 text-left">{t("sidebar.settings")}</span>
          <span className="text-[10.5px] text-muted-foreground/70">Nene</span>
        </HaloButton>
      </div>
    </motion.aside>
  )
}
