"use client"
import * as React from "react"
import { motion, AnimatePresence } from "motion/react"
import { Brain, Search, Plus, Trash2, Archive, ArchiveRestore, Moon, Folder, FolderPlus, FileText, FileCode2, Image as ImageIcon, Download, Upload, Copy, ChevronRight, ChevronLeft, Save, RefreshCw, Terminal, Pencil, X, ArrowUp, Cpu, Play, Send as SendIcon, AlertCircle } from "lucide-react"
import type { FileEntry, LogEntry, MemoryItem, MemoryStats } from "@/lib/types"
import { callOS, callJSON } from "@/lib/host"
import { uploadFileToVFS, downloadVFSFile } from "@/lib/files"
import { getLKLStatus, hibernateLKL, isLKLCrossOriginIsolated, resetLKL, runLKLCommand, subscribeLKLStatus, type LKLStatus } from "@/lib/lkl"
import { notify, notifyError } from "@/lib/notice"
import { HaloCard } from "@/components/ui/halo-card"
import { HaloInput } from "@/components/ui/halo-input"
import { HaloButton } from "@/components/ui/halo-button"
import { HaloBadge } from "@/components/ui/halo-badge"
import { HaloTabs, HaloTabsList, HaloTabsTrigger, HaloTabsContent, HaloTabsIndicator } from "@/components/ui/halo-tabs"
import { IconButton, Spinner } from "@/components/ui-bits"
import { cn } from "@/lib/utils"
import { useI18n } from "@/lib/i18n"

function Empty({ icon, title, hint }: { icon: React.ReactNode; title: string; hint?: string }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 py-16 text-center">
      <div className="flex size-10 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground [&_svg]:size-4">{icon}</div>
      <div className="text-[13px] font-medium text-foreground">{title}</div>
      {hint && <div className="max-w-[280px] text-[11.5px] leading-relaxed text-muted-foreground">{hint}</div>}
    </div>
  )
}

export function MemoryView({ onBack }: { onBack: () => void }) {
  const { t } = useI18n()
  const [tab, setTab] = React.useState("memories")
  const [stats, setStats] = React.useState<MemoryStats | null>(null)
  const [items, setItems] = React.useState<MemoryItem[]>([])
  const [archive, setArchive] = React.useState<MemoryItem[]>([])
  const [files, setFiles] = React.useState<{ root?: string; long_term?: string; notes?: string[]; people?: string[] } | null>(null)
  const [query, setQuery] = React.useState("")
  const [adding, setAdding] = React.useState("")
  const [loading, setLoading] = React.useState(true)
  const [busy, setBusy] = React.useState(false)

  const load = React.useCallback(async () => {
    setLoading(true)
    const st = callJSON<MemoryStats>("memoryStats")
    if (st.ok) setStats(st.data)
    const list = callJSON<MemoryItem[]>("memoryList", 100)
    if (list.ok) setItems(Array.isArray(list.data) ? list.data : [])
    const ar = callJSON<MemoryItem[]>("memoryArchive", 100)
    if (ar.ok) setArchive(Array.isArray(ar.data) ? ar.data : [])
    const fl = callJSON<typeof files>("memoryFiles")
    if (fl.ok) setFiles(fl.data)
    setLoading(false)
  }, [])

  React.useEffect(() => { load() }, [load])

  const search = async () => {
    if (!query.trim()) { load(); return }
    setLoading(true)
    const r = callJSON<MemoryItem[]>("memorySearch", query.trim(), 30)
    if (r.ok) setItems(Array.isArray(r.data) ? r.data : [])
    setLoading(false)
  }

  const add = () => {
    const text = adding.trim()
    if (!text) return
    const r = callOS("memoryAdd", text, "long_term")
    if (!r.ok) { notifyError(t("memory.addFailed"), r.error); return }
    setAdding("")
    notify(t("memory.added"), undefined, "success")
    load()
  }
  const forget = (id: string) => {
    const r = callOS("memoryForget", id)
    if (!r.ok) { notifyError(t("memory.forgetFailed"), r.error); return }
    load()
  }
  const restore = (id: string) => {
    const r = callOS("memoryRestore", id)
    if (!r.ok) { notifyError(t("memory.restoreFailed"), r.error); return }
    load()
  }
  const sleep = () => {
    setBusy(true)
    const r = callJSON("memorySleep")
    setBusy(false)
    if (!r.ok) { notifyError(t("memory.sleepFailed"), r.error); return }
    notify(t("memory.sleepDone"), undefined, "success")
    load()
  }

  const body = (m: MemoryItem, archived = false) => (
    <motion.div key={String(m.id)} layout initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: 0.18 }}>
      <HaloCard padding="sm" className="group">
        <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <p className="whitespace-pre-wrap text-[12.5px] leading-[1.55] text-foreground">{String(m.content || m.text || "")}</p>
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
            {m.type && <HaloBadge variant="outline">{String(m.type)}</HaloBadge>}
            {typeof m.score === "number" && <span className="text-[10.5px] tabular-nums text-muted-foreground">score {m.score.toFixed(2)}</span>}
            {m.created_at && <span className="text-[10.5px] text-muted-foreground">{String(m.created_at).slice(0, 10)}</span>}
          </div>
        </div>
        {archived ? (
          <IconButton label={t("memory.restore")} onClick={() => restore(String(m.id))} className="opacity-0 transition-opacity group-hover:opacity-100"><ArchiveRestore /></IconButton>
        ) : (
          <IconButton label={t("memory.forget")} onClick={() => forget(String(m.id))} className="opacity-0 transition-opacity hover:text-destructive group-hover:opacity-100"><Trash2 /></IconButton>
        )}
        </div>
      </HaloCard>
    </motion.div>
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-4">
        <IconButton label={t("settings.back")} onClick={onBack}><ChevronLeft /></IconButton>
        <div className="pointer-events-none absolute left-1/2 -translate-x-1/2 text-center">
          <div className="text-[12.5px] font-medium text-foreground">{t("memory.title")}</div>
          <div className="text-[11px] text-muted-foreground">{stats ? t("memory.count", { count: stats.total ?? stats.active ?? items.length }) : t("memory.subtitle")}</div>
        </div>
        <div className="flex-1" />
        <HaloButton variant="outline" size="sm" onClick={sleep} isLoading={busy} className="h-[28px]">
          <Moon className="size-3.5" /> {t("memory.sleep")}
        </HaloButton>
      </div>
      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-[760px] px-6 pb-16 pt-2">
          <HaloTabs value={tab} onValueChange={(v) => setTab(String(v))}>
            <HaloTabsList variant="pill" className="mb-4"><HaloTabsIndicator variant="pill" />
              <HaloTabsTrigger value="memories"><Brain className="size-3.5" /> {t("memory.tabMemories")}</HaloTabsTrigger>
              <HaloTabsTrigger value="archive"><ArchiveRestore className="size-3.5" /> {t("memory.tabArchive")}</HaloTabsTrigger>
              <HaloTabsTrigger value="files"><FileText className="size-3.5" /> {t("memory.tabFiles")}</HaloTabsTrigger>
            </HaloTabsList>

            <HaloTabsContent value="memories">
              <div className="mb-3 flex gap-2">
                <HaloInput
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  onKeyDown={(e) => { if (e.key === "Enter") search() }}
                  placeholder={t("memory.searchPlaceholder")}
                  shellClassName="flex-1 bg-card"
                  leadingSlot={<Search className="size-3.5 text-muted-foreground" />}
                />
                <HaloButton variant="secondary" size="sm" onClick={search} className="h-[34px]">{t("memory.search")}</HaloButton>
              </div>
              <div className="mb-4 flex gap-2">
                <HaloInput
                  value={adding}
                  onChange={(e) => setAdding(e.target.value)}
                  onKeyDown={(e) => { if (e.key === "Enter") add() }}
                  placeholder={t("memory.addPlaceholder")}
                  shellClassName="flex-1 bg-card"
                />
                <HaloButton variant="primary" size="sm" onClick={add} disabled={!adding.trim()} className="h-[34px]"><Plus className="size-3.5" /> {t("memory.add")}</HaloButton>
              </div>
              {loading ? (
                <div className="flex items-center justify-center gap-2 py-12 text-[12px] text-muted-foreground"><Spinner /> {t("memory.loading")}</div>
              ) : items.length === 0 ? (
                <Empty icon={<Brain />} title={t("memory.emptyTitle")} hint={t("memory.emptyHint")} />
              ) : (
                <div className="flex flex-col gap-2">
                  <AnimatePresence initial={false}>{items.map((m) => body(m))}</AnimatePresence>
                </div>
              )}
            </HaloTabsContent>

            <HaloTabsContent value="archive">
              {archive.length === 0 ? (
                <Empty icon={<ArchiveRestore />} title={t("memory.archiveEmptyTitle")} hint={t("memory.archiveEmptyHint")} />
              ) : (
                <div className="flex flex-col gap-2">
                  <AnimatePresence initial={false}>{archive.map((m) => body(m, true))}</AnimatePresence>
                </div>
              )}
            </HaloTabsContent>

            <HaloTabsContent value="files">
              {files ? (
                <div className="flex flex-col gap-3">
                  <HaloCard padding="sm">
                    <div className="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{t("memory.root")}</div>
                    <div className="mt-1 font-mono text-[12px] text-foreground">{files.root}</div>
                    {files.long_term && <div className="mt-1 font-mono text-[11px] text-muted-foreground">{files.long_term}</div>}
                  </HaloCard>
                  <div className="grid grid-cols-2 gap-3">
                    <HaloCard padding="sm">
                      <div className="mb-2 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{t("memory.notes")}</div>
                      <div className="flex flex-col gap-1">
                        {(files.notes || []).length === 0 && <span className="text-[12px] text-muted-foreground">{t("memory.noNotes")}</span>}
                        {(files.notes || []).map((n) => <span key={n} className="truncate font-mono text-[11.5px] text-foreground/85">{n}</span>)}
                      </div>
                    </HaloCard>
                    <HaloCard padding="sm">
                      <div className="mb-2 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{t("memory.people")}</div>
                      <div className="flex flex-col gap-1">
                        {(files.people || []).length === 0 && <span className="text-[12px] text-muted-foreground">{t("memory.noPeople")}</span>}
                        {(files.people || []).map((n) => <span key={n} className="truncate font-mono text-[11.5px] text-foreground/85">{n}</span>)}
                      </div>
                    </HaloCard>
                  </div>
                </div>
              ) : (
                <Empty icon={<FileText />} title={t("memory.noFiles")} />
              )}
            </HaloTabsContent>
          </HaloTabs>
        </div>
      </div>
    </div>
  )
}

export function FilesView({ onBack }: { onBack: () => void }) {
  const { t } = useI18n()
  const [path, setPath] = React.useState("/workspace")
  const [entries, setEntries] = React.useState<FileEntry[]>([])
  const [selected, setSelected] = React.useState<string | null>(null)
  const [content, setContent] = React.useState("")
  const [draft, setDraft] = React.useState("")
  const [loading, setLoading] = React.useState(false)
  const [newName, setNewName] = React.useState("")
  const [creating, setCreating] = React.useState<"file" | "folder" | null>(null)
  const [query, setQuery] = React.useState("")
  const [uploading, setUploading] = React.useState(false)
  const uploadRef = React.useRef<HTMLInputElement | null>(null)

  const load = React.useCallback((p: string) => {
    setLoading(true)
    const r = callJSON<FileEntry[]>("filesList", p)
    if (r.ok) {
      const list = Array.isArray(r.data) ? r.data : []
      list.sort((a, b) => {
        const ad = Boolean(a.is_dir || a.dir), bd = Boolean(b.is_dir || b.dir)
        if (ad !== bd) return ad ? -1 : 1
        return a.name.localeCompare(b.name)
      })
      setEntries(list)
    } else {
      notifyError(t("files.listFailed"), r.error)
      setEntries([])
    }
    setLoading(false)
  }, [t])

  React.useEffect(() => { load(path); setSelected(null); setQuery("") }, [path, load])

  const join = (name: string, base = path) => (base === "/" ? `/${name}` : `${base.replace(/\/$/, "")}/${name}`)
  const parent = () => {
    if (path === "/") return
    const parts = path.split("/").filter(Boolean)
    parts.pop()
    setPath(parts.length ? `/${parts.join("/")}` : "/")
  }
  const openFile = (p: string) => {
    const r = callOS<string>("fileRead", p)
    if (!r.ok) { notifyError(t("files.readFailed"), r.error); return }
    setSelected(p)
    setContent(String(r.data ?? ""))
    setDraft(String(r.data ?? ""))
  }
  const saveFile = () => {
    if (!selected) return
    const r = callOS("fileWrite", selected, draft)
    if (!r.ok) { notifyError(t("files.writeFailed"), r.error); return }
    setContent(draft)
    notify(t("files.fileSaved"), undefined, "success")
  }
  const deleteEntry = (p: string, e?: React.MouseEvent) => {
    e?.stopPropagation()
    if (!window.confirm(t("files.deleteConfirm", { path: p }))) return
    const r = callOS("fileDelete", p)
    if (!r.ok) { notifyError(t("files.deleteFailed"), r.error); return }
    if (selected === p) setSelected(null)
    load(path)
  }
  const renameEntry = (entry: FileEntry, e?: React.MouseEvent) => {
    e?.stopPropagation()
    const current = entry.name
    const next = window.prompt(t("files.renamePrompt", { name: current }), current)
    if (!next || next.trim() === current) return
    const from = entry.path || join(current)
    const to = join(next.trim())
    const r = callOS("fileRename", from, to)
    if (!r.ok) { notifyError(t("files.renameFailed"), r.error); return }
    if (selected === from) setSelected(to)
    load(path)
  }
  const createEntry = () => {
    const n = newName.trim()
    if (!n) return
    const target = join(n)
    const r = creating === "folder" ? callOS("fileMkdir", target) : callOS("fileWrite", target, "")
    if (!r.ok) {
      notifyError(creating === "folder" ? t("files.newFolderFailed") : t("files.createFailed"), r.error)
      return
    }
    setNewName("")
    setCreating(null)
    load(path)
    if (creating === "file") openFile(target)
  }
  const uploadFiles = async (files: FileList | null) => {
    if (!files || files.length === 0) return
    setUploading(true)
    for (const file of Array.from(files)) {
      try {
        const up = await uploadFileToVFS(file, path)
        notify(t("files.uploadDone", { name: up.name }), up.binary ? `${up.mentionPath} · ${up.base64Path}` : up.path, "success")
      } catch (err) {
        notifyError(t("files.uploadFailed"), err instanceof Error ? err.message : file.name)
      }
    }
    setUploading(false)
    if (uploadRef.current) uploadRef.current.value = ""
    load(path)
  }
  const copyPath = (p: string) => {
    navigator.clipboard?.writeText(p)
    notify(t("files.pathCopied"), p, "success")
  }

  const crumbs = path.split("/").filter(Boolean)
  const filtered = entries.filter((e) => !query.trim() || e.name.toLowerCase().includes(query.trim().toLowerCase()))
  const isBinaryFile = Boolean(selected && selected.endsWith(".b64"))
  const fileIcon = (name: string, isDir: boolean) => {
    if (isDir) return <Folder className="size-4" />
    if (/\.(png|jpe?g|gif|webp|svg|bmp)$/i.test(name)) return <ImageIcon className="size-4" />
    if (/\.(zip|tar|gz|rar|7z)$/i.test(name)) return <Archive className="size-4" />
    if (/\.(js|ts|tsx|jsx|go|py|json|css|html|md|sh)$/i.test(name)) return <FileCode2 className="size-4" />
    return <FileText className="size-4" />
  }
  const fmtSize = (n?: number) => {
    if (typeof n !== "number") return ""
    if (n < 1024) return `${n} B`
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
    return `${(n / 1024 / 1024).toFixed(1)} MB`
  }

  const places = ["/workspace", "/workspace/uploads", "/home", "/etc", "/prompts", "/skills", "/var", "/"]

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-4">
        <IconButton label={t("settings.back")} onClick={onBack}><ChevronLeft /></IconButton>
        <div className="pointer-events-none absolute left-1/2 -translate-x-1/2 text-center">
          <div className="text-[12.5px] font-medium text-foreground">{t("files.title")}</div>
          <div className="text-[11px] text-muted-foreground">{t("files.subtitle")}</div>
        </div>
        <div className="flex-1" />
        <input ref={uploadRef} type="file" multiple className="hidden" onChange={(e) => { void uploadFiles(e.target.files) }} />
        <HaloButton variant="outline" size="sm" onClick={() => uploadRef.current?.click()} isLoading={uploading} className="h-[28px]">
          <Upload className="size-3.5" /> {t("files.upload")}
        </HaloButton>
      </div>

      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[1040px] gap-4 px-6 pb-16 pt-2">
          <aside className="hidden w-[168px] shrink-0 flex-col gap-1 md:flex">
            <div className="px-2 pb-1 pt-1 text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">{t("files.shortcuts")}</div>
            {places.map((p) => (
              <HaloButton
                key={p}
                variant="ghost"
                onClick={() => setPath(p)}
                className={cn(
                  "h-[29px] w-full justify-start gap-2 rounded-[7px] px-2 text-left font-mono text-[11.5px] font-normal",
                  path === p ? "bg-secondary text-foreground" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground"
                )}
              >
                <Folder className="size-3.5 opacity-60" />
                <span className="truncate">{p === "/" ? "/" : p.split("/").pop()}</span>
              </HaloButton>
            ))}
          </aside>

          <div className="min-w-0 flex-1">
            <div className="mb-3 flex flex-wrap items-center gap-2">
              <div className="flex min-w-0 flex-1 items-center gap-1 rounded-[7px] border border-border bg-card px-2.5 py-1.5 font-mono text-[11.5px] text-muted-foreground">
                <IconButton label={t("files.up")} onClick={parent} disabled={path === "/"} className="size-5 shrink-0 [&_svg]:size-3">
                  <ArrowUp />
                </IconButton>
                <button type="button" onClick={() => setPath("/")} className="shrink-0 rounded px-1 text-foreground/80 hover:bg-secondary">/</button>
                {crumbs.map((c, i) => {
                  const p = "/" + crumbs.slice(0, i + 1).join("/")
                  return (
                    <React.Fragment key={p}>
                      <ChevronRight className="size-3 shrink-0 opacity-40" />
                      <button type="button" onClick={() => setPath(p)} className={cn("truncate rounded px-1 hover:bg-secondary", i === crumbs.length - 1 ? "text-foreground" : "text-muted-foreground")}>{c}</button>
                    </React.Fragment>
                  )
                })}
                <span className="flex-1" />
                <IconButton label={t("files.copyPath")} onClick={() => copyPath(path)} className="size-5 shrink-0 [&_svg]:size-3">
                  <Copy />
                </IconButton>
              </div>
              <HaloInput
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t("files.searchPlaceholder")}
                shellClassName="h-[32px] w-[180px] bg-card"
                leadingSlot={<Search className="size-3.5 text-muted-foreground" />}
              />
              <IconButton label={t("files.refresh")} onClick={() => load(path)}><RefreshCw /></IconButton>
              <HaloButton variant="outline" size="sm" onClick={() => { setCreating(creating === "folder" ? null : "folder"); setNewName("") }} className="h-[28px]">
                <FolderPlus className="size-3.5" /> {t("files.newFolder")}
              </HaloButton>
              <HaloButton variant="outline" size="sm" onClick={() => { setCreating(creating === "file" ? null : "file"); setNewName("") }} className="h-[28px]">
                <Plus className="size-3.5" /> {t("files.newFile")}
              </HaloButton>
            </div>

            <AnimatePresence>
              {creating && (
                <motion.div initial={{ opacity: 0, height: 0 }} animate={{ opacity: 1, height: "auto" }} exit={{ opacity: 0, height: 0 }} className="mb-3 overflow-hidden">
                  <div className="flex gap-2">
                    <HaloInput
                      value={newName}
                      onChange={(e) => setNewName(e.target.value)}
                      onKeyDown={(e) => { if (e.key === "Enter") createEntry() }}
                      placeholder={creating === "folder" ? t("files.folderNamePlaceholder") : t("files.filenamePlaceholder")}
                      shellClassName="flex-1 bg-card"
                      autoFocus
                    />
                    <HaloButton variant="primary" size="sm" onClick={createEntry} className="h-[34px]">{t("files.create")}</HaloButton>
                    <HaloButton variant="ghost" size="sm" onClick={() => setCreating(null)} className="h-[34px]">{t("settings.back")}</HaloButton>
                  </div>
                </motion.div>
              )}
            </AnimatePresence>

            {selected ? (
              <motion.div initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }} className="flex flex-col gap-3">
                <div className="flex flex-wrap items-center gap-1.5">
                  <IconButton label={t("files.backToFiles")} onClick={() => setSelected(null)}><ChevronLeft /></IconButton>
                  <div className="min-w-0 flex-1 truncate font-mono text-[12px] text-foreground">{selected}</div>
                  <HaloBadge variant={draft !== content ? "primary" : "outline"}>{draft !== content ? t("files.modified") : t("files.saved")}</HaloBadge>
                  <HaloButton variant="ghost" size="sm" onClick={() => copyPath(selected)} className="h-[28px]"><Copy className="size-3.5" /> {t("files.copyPath")}</HaloButton>
                  <HaloButton variant="ghost" size="sm" onClick={() => { try { downloadVFSFile(selected) } catch (e) { notifyError(t("files.readFailed"), e instanceof Error ? e.message : "") } }} className="h-[28px]"><Download className="size-3.5" /> {t("files.download")}</HaloButton>
                  <HaloButton variant="ghost" size="sm" onClick={() => renameEntry({ name: selected.split("/").pop() || "", path: selected })} className="h-[28px]"><Pencil className="size-3.5" /> {t("files.rename")}</HaloButton>
                  <HaloButton variant="outline" size="sm" onClick={(e) => deleteEntry(selected, e)} className="h-[28px] text-destructive hover:text-destructive"><Trash2 className="size-3.5" /> {t("files.delete")}</HaloButton>
                  {!isBinaryFile && <HaloButton variant="primary" size="sm" onClick={saveFile} disabled={draft === content} className="h-[28px]"><Save className="size-3.5" /> {t("files.save")}</HaloButton>}
                </div>
                {isBinaryFile ? (
                  <HaloCard padding="lg">
                    <div className="flex flex-col items-start gap-2">
                      <div className="flex items-center gap-2 text-[13px] font-medium text-foreground"><FileCode2 className="size-4" /> {t("files.binaryFile")}</div>
                      <p className="text-[12px] leading-relaxed text-muted-foreground">{t("files.binaryHint", { path: selected })}</p>
                      <HaloButton variant="primary" size="sm" onClick={() => downloadVFSFile(selected, selected.split("/").pop()?.replace(/\.b64$/, "") || "download")}><Download className="size-3.5" /> {t("files.download")}</HaloButton>
                    </div>
                  </HaloCard>
                ) : (
                  <HaloCard className="overflow-hidden">
                    <textarea
                      value={draft}
                      onChange={(e) => setDraft(e.target.value)}
                      spellCheck={false}
                      className="os-scroll min-h-[460px] w-full resize-y bg-transparent p-4 font-mono text-[12.5px] leading-[1.65] text-foreground outline-none"
                    />
                  </HaloCard>
                )}
              </motion.div>
            ) : (
              <>
                {loading ? (
                  <div className="flex items-center justify-center gap-2 py-12 text-[12px] text-muted-foreground"><Spinner /> {t("files.loading")}</div>
                ) : filtered.length === 0 ? (
                  <Empty icon={<Folder />} title={entries.length === 0 ? t("files.emptyTitle") : t("files.noMatches")} hint={entries.length === 0 ? t("files.emptyHint") : undefined} />
                ) : (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <AnimatePresence initial={false}>
                      {filtered.map((e) => {
                        const name = e.name
                        const p = e.path || join(name)
                        const isDir = Boolean(e.is_dir || e.dir)
                        return (
                          <motion.div
                            key={p}
                            layout
                            initial={{ opacity: 0, y: 6 }}
                            animate={{ opacity: 1, y: 0 }}
                            exit={{ opacity: 0 }}
                            transition={{ duration: 0.16 }}
                            className="group relative"
                          >
                            <HaloButton
                              variant="ghost"
                              onClick={() => { if (isDir) { setPath(p) } else openFile(p) }}
                              className="h-auto w-full items-center justify-start gap-2.5 rounded-xl border border-border bg-card px-3 py-2.5 pr-20 text-left font-normal transition-all hover:border-foreground/15 hover:bg-card hover:shadow-sm"
                            >
                              <div className="flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-secondary text-muted-foreground">{fileIcon(name, isDir)}</div>
                              <div className="min-w-0 flex-1">
                                <div className="truncate text-[12.5px] font-medium text-foreground">{name}</div>
                                <div className="mt-0.5 text-[10.5px] text-muted-foreground">
                                  {isDir ? t("files.folder") : fmtSize(e.size)}{e.mod_time ? ` · ${String(e.mod_time).slice(0, 10)}` : ""}
                                </div>
                              </div>
                            </HaloButton>
                            <div className="absolute right-1.5 top-1/2 flex -translate-y-1/2 items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100">
                              {!isDir && (
                                <IconButton label={t("files.download")} onClick={(ev) => { ev.stopPropagation(); try { downloadVFSFile(p, name) } catch (err) { notifyError(t("files.readFailed"), err instanceof Error ? err.message : "") } }} className="size-6 [&_svg]:size-3">
                                  <Download />
                                </IconButton>
                              )}
                              <IconButton label={t("files.rename")} onClick={(ev) => renameEntry({ ...e, path: p }, ev)} className="size-6 [&_svg]:size-3">
                                <Pencil />
                              </IconButton>
                              <IconButton label={t("files.delete")} onClick={(ev) => deleteEntry(p, ev)} className="size-6 hover:text-destructive [&_svg]:size-3">
                                <Trash2 />
                              </IconButton>
                            </div>
                          </motion.div>
                        )
                      })}
                    </AnimatePresence>
                  </div>
                )}
              </>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}

export function LogsView({ onBack }: { onBack: () => void }) {
  const { t } = useI18n()
  const [logs, setLogs] = React.useState<LogEntry[]>([])
  const [loading, setLoading] = React.useState(true)
  const [filter, setFilter] = React.useState("")
  const load = React.useCallback(() => {
    setLoading(true)
    const r = callJSON<LogEntry[]>("logs")
    if (r.ok) setLogs(Array.isArray(r.data) ? r.data : [])
    setLoading(false)
  }, [])
  React.useEffect(() => { load() }, [load])
  const filtered = logs.filter((l) => !filter.trim() || `${l.level} ${l.message}`.toLowerCase().includes(filter.trim().toLowerCase()))
  const levelClass = (lv?: string) => {
    const l = (lv || "info").toLowerCase()
    if (l === "error") return "text-destructive"
    if (l === "warn" || l === "warning") return "text-amber-600 dark:text-amber-400"
    if (l === "debug") return "text-muted-foreground"
    return "text-foreground/80"
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-4">
        <IconButton label={t("settings.back")} onClick={onBack}><ChevronLeft /></IconButton>
        <div className="pointer-events-none absolute left-1/2 -translate-x-1/2 text-center">
          <div className="text-[12.5px] font-medium text-foreground">{t("logs.title")}</div>
          <div className="text-[11px] text-muted-foreground">{t("logs.subtitle")}</div>
        </div>
        <div className="flex-1" />
        <IconButton label={t("files.refresh")} onClick={load}><RefreshCw /></IconButton>
      </div>
      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-[860px] px-6 pb-16 pt-2">
          <HaloInput value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={t("logs.filterPlaceholder")} shellClassName="mb-3 bg-card" leadingSlot={<Search className="size-3.5 text-muted-foreground" />} />
          {loading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-[12px] text-muted-foreground"><Spinner /> {t("logs.loading")}</div>
          ) : filtered.length === 0 ? (
            <Empty icon={<Terminal />} title={t("logs.emptyTitle")} hint={t("logs.emptyHint")} />
          ) : (
            <HaloCard className="overflow-hidden">
              <div className="os-scroll max-h-[560px] overflow-auto p-2">
                {filtered.map((l, i) => (
                  <motion.div
                    key={i}
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    transition={{ delay: Math.min(i * 0.01, 0.2), duration: 0.15 }}
                    className="flex gap-2.5 rounded-[6px] px-2 py-1 font-mono text-[11.5px] leading-[1.55] hover:bg-secondary/60"
                  >
                    <span className="w-[54px] shrink-0 text-muted-foreground">{String(l.time || "").slice(11, 19)}</span>
                    <span className={cn("w-[44px] shrink-0 uppercase", levelClass(l.level))}>{l.level || "info"}</span>
                    <span className={cn("min-w-0 flex-1 whitespace-pre-wrap break-words", levelClass(l.level))}>{l.message}</span>
                  </motion.div>
                ))}
              </div>
            </HaloCard>
          )}
        </div>
      </div>
    </div>
  )
}

export function LinuxView({ onBack }: { onBack: () => void }) {
  const { t } = useI18n()
  const initial = getLKLStatus()
  const [status, setStatus] = React.useState<LKLStatus>(initial.status)
  const [detail, setDetail] = React.useState(initial.detail)
  const [kernelVersion, setKernelVersion] = React.useState(initial.kernelVersion)
  const [output, setOutput] = React.useState<string[]>(["> LKL Linux kernel console", "> Run `linux 'command'` from the shell tool or type below."])
  const [input, setInput] = React.useState("")
  const [busy, setBusy] = React.useState(false)
  const endRef = React.useRef<HTMLDivElement | null>(null)
  const inputRef = React.useRef<HTMLInputElement | null>(null)
  const isolated = isLKLCrossOriginIsolated()

  React.useEffect(() => {
    const off = subscribeLKLStatus((st, d) => {
      setStatus(st)
      setDetail(d || "")
      const info = getLKLStatus()
      setKernelVersion(info.kernelVersion)
    })
    return off
  }, [])

  React.useEffect(() => {
    endRef.current?.scrollIntoView({ block: "end" })
  }, [output])

  const wake = async () => {
    setBusy(true)
    try {
      const r = await runLKLCommand("uname -a")
      const info = getLKLStatus()
      setKernelVersion(info.kernelVersion)
      setStatus(info.status)
      const text = [r.stdout.trim(), r.stderr.trim()].filter(Boolean).join("\n")
      setOutput((prev) => [...prev, text || "(kernel awake)"])
    } catch (e) {
      setDetail(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const run = async () => {
    const line = input.trim()
    if (!line || busy) return
    setInput("")
    setOutput((prev) => [...prev, `$ ${line}`])
    setBusy(true)
    try {
      const r = await runLKLCommand(line)
      const text = [r.stdout, r.stderr].filter((x) => x && x.trim()).join("\n").trimEnd()
      setOutput((prev) => [...prev, text + (r.exitCode ? `\n[exit ${r.exitCode}]` : "")])
      const info = getLKLStatus()
      setStatus(info.status)
      setKernelVersion(info.kernelVersion)
    } catch (e) {
      setOutput((prev) => [...prev, `error: ${e instanceof Error ? e.message : String(e)}`])
    } finally {
      setBusy(false)
      inputRef.current?.focus()
    }
  }

  const hibernate = async () => {
    setBusy(true)
    try { await hibernateLKL(); setOutput((prev) => [...prev, "> Kernel hibernated (filesystem snapshot saved, WASM shut down)."]) }
    finally { setBusy(false); setStatus(getLKLStatus().status) }
  }

  const reset = async () => {
    setBusy(true)
    try { await resetLKL(); setOutput(["> LKL kernel reset; snapshot discarded."]); setStatus("idle"); setKernelVersion("") }
    finally { setBusy(false) }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-[47px] shrink-0 items-center gap-1 px-4">
        <IconButton label={t("settings.back")} onClick={onBack}><ChevronLeft /></IconButton>
        <div className="pointer-events-none absolute left-1/2 -translate-x-1/2 text-center">
          <div className="text-[12.5px] font-medium text-foreground">{t("linux.title")}</div>
          <div className="text-[11px] text-muted-foreground">{t("linux.subtitle")}</div>
        </div>
        <div className="flex-1" />
        <HaloBadge variant={status === "running" ? "success" : "outline"} live={status === "booting" || status === "running"}>
          {status === "running" ? t("linux.ready") : status === "booting" ? t("linux.bootingStatus") : status === "hibernated" ? t("linux.hibernated") : t("linux.notBooted")}
        </HaloBadge>
      </div>
      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[980px] flex-col gap-3 px-6 pb-16 pt-2">
          <div className="flex flex-wrap items-center gap-2 rounded-xl border border-border bg-card p-3">
            <div className="flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-secondary text-muted-foreground"><Cpu className="size-4" /></div>
            <div className="min-w-0 flex-1 text-[11.5px] leading-[1.5] text-muted-foreground">
              {t("linux.hint")}
              {kernelVersion && <span className="ml-2 font-mono text-[11px] text-foreground/80">{t("linux.kernel")}: {kernelVersion}</span>}
            </div>
            {!isolated && <div className="w-full text-[11.5px] text-destructive">{t("linux.noIsolation")}</div>}
            {status !== "running" && (
              <HaloButton variant="primary" size="sm" onClick={wake} isLoading={busy} loadingText={t("linux.booting")} className="h-[30px]">
                <Play className="size-3.5" /> {t("linux.boot")}
              </HaloButton>
            )}
            {status === "running" && (
              <HaloButton variant="outline" size="sm" onClick={hibernate} isLoading={busy} className="h-[30px]">
                {t("linux.hibernate")}
              </HaloButton>
            )}
            <HaloButton variant="ghost" size="sm" onClick={reset} disabled={busy} className="h-[30px]">{t("linux.reset")}</HaloButton>
            <HaloButton variant="ghost" size="sm" onClick={() => setOutput([])} className="h-[30px]">{t("linux.clear")}</HaloButton>
          </div>
          {detail && <div className="flex items-center gap-2 rounded-[9px] border border-destructive/25 bg-destructive/8 px-3 py-2 text-[12px] text-destructive"><AlertCircle className="size-3.5 shrink-0" /> {t("linux.bootFailed")}: {detail}</div>}
          <div className="overflow-hidden rounded-xl border border-border bg-[#0b0b0e]">
            <div className="os-scroll max-h-[460px] min-h-[320px] overflow-y-auto p-3 font-mono text-[12px] leading-[1.55] text-[#d6d6dc]">
              <pre className="whitespace-pre-wrap break-words">{output.join("\n")}</pre>
              <div ref={endRef} />
            </div>
            <div className="flex items-center gap-2 border-t border-[#22222a] bg-[#111116] px-3 py-2">
              <span className="font-mono text-[12px] text-[#8b8b94]">$</span>
              <input
                ref={inputRef}
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onKeyDown={(e) => { if (e.key === "Enter") void run() }}
                disabled={busy}
                placeholder={t("linux.placeholder")}
                className="min-w-0 flex-1 bg-transparent font-mono text-[12px] text-[#e6e6ea] outline-none placeholder:text-[#5a5a64] disabled:opacity-50"
              />
              <HaloButton variant="secondary" size="sm" onClick={() => void run()} disabled={busy || !input.trim()} className="h-[26px]">
                <SendIcon className="size-3" /> {t("linux.send")}
              </HaloButton>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
