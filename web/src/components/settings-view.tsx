"use client"
import * as React from "react"
import { motion } from "motion/react"
import { Save, Plus, Trash2, RefreshCw, AlertTriangle, KeyRound, Bot, Send, Wrench, SlidersHorizontal, Palette, ChevronLeft, Network, Download, ExternalLink, Brain, FileText, RotateCcw, Eye, Bell } from "lucide-react"
import type { Config, TelegramStatus } from "@/lib/types"
import { callOS, callJSON, recheckBridge } from "@/lib/host"
import { notify, notifyError } from "@/lib/notice"
import { HaloTabs, HaloTabsList, HaloTabsTrigger, HaloTabsContent, HaloTabsIndicator } from "@/components/ui/halo-tabs"
import { HaloCard } from "@/components/ui/halo-card"
import { HaloInput, HaloTextarea } from "@/components/ui/halo-input"
import { SelectControl } from "@/components/select-control"
import { HaloSwitch } from "@/components/ui/halo-switch"
import { HaloButton } from "@/components/ui/halo-button"
import { HaloBadge } from "@/components/ui/halo-badge"
import { HaloField, HaloFieldLabel, HaloFieldDescription } from "@/components/ui/halo-field"
import { IconButton } from "@/components/ui-bits"
import { useI18n } from "@/lib/i18n"
import { cn } from "@/lib/utils"

interface SettingsProps {
  config: Config
  onBack: () => void
  onSaved: (cfg: Config) => void
  bridgeInstalled: boolean
  onRecheckBridge: () => void
}

const TOOL_KEYS = [
  "shell", "read_file", "write_file", "list_files", "web_search", "web_fetch", "think",
  "memory_store", "memory_recall", "memory_forget", "memory_note", "message",
  "history_search", "history_read", "spawn", "schedule", "notify",
]

function Section({ icon, title, description, children }: { icon: React.ReactNode; title: string; description?: string; children: React.ReactNode }) {
  return (
    <HaloCard padding="md">
      <div className="mb-3 flex items-start gap-2.5">
        <div className="mt-0.5 flex size-6 items-center justify-center rounded-[7px] bg-secondary text-muted-foreground [&_svg]:size-3.5">{icon}</div>
        <div className="min-w-0">
          <h3 className="text-[13px] font-semibold text-foreground">{title}</h3>
          {description && <p className="mt-0.5 text-[11.5px] leading-[1.45] text-muted-foreground">{description}</p>}
        </div>
      </div>
      <div className="flex flex-col gap-3">{children}</div>
    </HaloCard>
  )
}

function Row({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-4">
      <div className="min-w-0">
        <div className="text-[12.5px] font-medium text-foreground">{label}</div>
        {hint && <div className="mt-0.5 text-[11px] leading-[1.4] text-muted-foreground">{hint}</div>}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  )
}

function num(v: string): number {
  const n = Number(v)
  return Number.isFinite(n) ? n : 0
}
function fnum(v: string): number {
  const n = Number(v)
  return Number.isFinite(n) ? n : 0
}
function parseList(v: string): string[] {
  return v.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean)
}

export function SettingsView({ config, onBack, onSaved, bridgeInstalled, onRecheckBridge }: SettingsProps) {
  const { t, setLang } = useI18n()
  const [draft, setDraft] = React.useState<Config>(() => JSON.parse(JSON.stringify(config || {})))
  const [tab, setTab] = React.useState("general")
  const [saving, setSaving] = React.useState(false)
  const [tg, setTg] = React.useState<TelegramStatus | null>(null)
  const [resettingTelegram, setResettingTelegram] = React.useState(false)
  const [notifyPermission, setNotifyPermission] = React.useState<string>(() => {
    if (typeof window === "undefined" || typeof Notification === "undefined") return "unsupported"
    return Notification.permission
  })

  React.useEffect(() => { setDraft(JSON.parse(JSON.stringify(config || {}))) }, [config])
  React.useEffect(() => {
    if (tab === "telegram") {
      const r = callJSON<TelegramStatus>("telegramStatus")
      if (r.ok) setTg(r.data)
    }
  }, [tab])

  const providers = Array.isArray(draft.providers) ? draft.providers : []
  const disabledList: string[] = Array.isArray(draft.tools?.disabled) ? draft.tools!.disabled! : []
  const telegram = draft.telegram || {}
  const agent = draft.agent || {}
  const memory = draft.memory || {}
  const vision = draft.vision || {}
  const sleep = memory.sleep || {}
  const ui = draft.ui || {}

  const update = (patch: Partial<Config>) => setDraft((d) => ({ ...d, ...patch }))
  const updateProvider = (idx: number, patch: Record<string, unknown>) => {
    update({ providers: providers.map((p, i) => (i === idx ? { ...p, ...patch } : p)) })
  }
  const addProvider = () => {
    update({ providers: [...providers, { id: `provider-${providers.length + 1}`, type: "openai", base_url: "", api_key: "", model: "", models: [], timeout: 120, max_tokens: 0 }] })
  }
  const removeProvider = (idx: number) => update({ providers: providers.filter((_, i) => i !== idx) })

  const currentProvider = providers.find((p) => p.id === draft.default_provider) || providers[0]
  const currentModels: string[] = (() => {
    if (!currentProvider) return []
    const ms = Array.isArray(currentProvider.models) ? currentProvider.models : []
    const single = currentProvider.model ? [currentProvider.model] : []
    return Array.from(new Set([...ms, ...single].filter(Boolean))) as string[]
  })()

  const toggleTool = (name: string, enabled: boolean) => {
    const next = new Set(disabledList)
    if (enabled) next.delete(name)
    else next.add(name)
    update({ tools: { ...(draft.tools || {}), disabled: Array.from(next) } })
  }

  const save = () => {
    setSaving(true)
    const res = callOS("saveConfig", JSON.stringify(draft))
    setSaving(false)
    if (!res.ok) { notifyError(t("notify.settingsSaveFailed"), res.error); return }
    notify(t("notify.settingsSaved"), t("notify.settingsSavedDesc"), "success")
    onSaved(draft)
    if (tab === "telegram") {
      setTimeout(() => {
        const r = callJSON<TelegramStatus>("telegramStatus")
        if (r.ok) setTg(r.data)
      }, 250)
    }
  }

  const restart = () => {
    const res = callOS("restart")
    if (res.ok) notify(t("settings.restartDone"), undefined, "success")
    else notifyError(t("settings.restartFailed"), res.error)
  }
  const resetTelegram = () => {
    if (!window.confirm(t("settings.telegramResetConfirm"))) return
    setResettingTelegram(true)
    const res = callOS("resetTelegramContext")
    setResettingTelegram(false)
    if (!res.ok) { notifyError(t("settings.telegramResetFailed"), res.error); return }
    notify(t("settings.telegramResetDone"), undefined, "success")
  }
  const factoryReset = () => {
    if (!window.confirm(t("settings.resetConfirm"))) return
    const res = callOS("factoryReset")
    if (res.ok) { notify(t("settings.resetDone"), undefined, "success"); window.location.reload() }
    else notifyError(t("settings.resetFailed"), res.error)
  }
  const downloadBridge = () => {
    const a = document.createElement("a")
    a.href = "/nene-bridge.user.js"
    a.download = "nene-bridge.user.js"
    document.body.appendChild(a)
    a.click()
    a.remove()
  }
  const recheck = () => {
    recheckBridge()
    setTimeout(() => onRecheckBridge(), 450)
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="relative flex h-[47px] shrink-0 items-center px-4">
        <IconButton label={t("settings.back")} onClick={onBack}><ChevronLeft /></IconButton>
        <div className="pointer-events-none absolute left-1/2 -translate-x-1/2 text-center">
          <div className="text-[12.5px] font-medium text-foreground">{t("settings.title")}</div>
          <div className="text-[11px] text-muted-foreground">{t("settings.subtitle")}</div>
        </div>
        <div className="flex-1" />
        <HaloButton variant="primary" size="sm" onClick={save} isLoading={saving} className="h-[28px] gap-1.5 px-3">
          <Save className="size-3.5" /> {t("settings.save")}
        </HaloButton>
      </div>

      <div className="os-scroll min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-[760px] px-6 pb-16 pt-2">
          <HaloTabs value={tab} onValueChange={(v) => setTab(String(v))}>
            <HaloTabsList variant="pill" className="mb-4">
              <HaloTabsIndicator variant="pill" />
              <HaloTabsTrigger value="general"><Palette className="size-3.5" /> {t("settings.tabGeneral")}</HaloTabsTrigger>
              <HaloTabsTrigger value="models"><Bot className="size-3.5" /> {t("settings.tabModels")}</HaloTabsTrigger>
              <HaloTabsTrigger value="telegram"><Send className="size-3.5" /> {t("settings.tabTelegram")}</HaloTabsTrigger>
              <HaloTabsTrigger value="tools"><Wrench className="size-3.5" /> {t("settings.tabTools")}</HaloTabsTrigger>
              <HaloTabsTrigger value="advanced"><SlidersHorizontal className="size-3.5" /> {t("settings.tabAdvanced")}</HaloTabsTrigger>
            </HaloTabsList>

            <HaloTabsContent value="general" className="flex flex-col gap-3">
              <Section icon={<Palette />} title={t("settings.appearance")} description={t("settings.appearanceDesc")}>
                <Row label={t("settings.theme")} hint={t("settings.themeHint")}>
                  <SelectControl
                    value={String(ui.theme || "light")}
                    onValueChange={(v) => update({ ui: { ...ui, theme: v } })}
                    options={[
                      { value: "light", label: t("settings.themeLight") },
                      { value: "dark", label: t("settings.themeDark") },
                      { value: "soft-dark", label: t("settings.themeSoftDark") },
                    ]}
                    className="w-[150px]"
                  />
                </Row>
                <Row label={t("settings.language")} hint={t("settings.languageHint")}>
                  <SelectControl
                    value={String(ui.language || "zh")}
                    onValueChange={(v) => {
                      update({ ui: { ...ui, language: v } })
                      setLang(v === "en" ? "en" : "zh")
                    }}
                    options={[
                      { value: "zh", label: t("settings.langZh") },
                      { value: "en", label: t("settings.langEn") },
                    ]}
                    className="w-[150px]"
                  />
                </Row>
                <Row label={t("settings.accent")} hint={t("settings.accentHint")}>
                  <div className="flex items-center gap-2">
                    <span className="size-[22px] rounded-[6px] border border-border" style={{ background: /^#[0-9a-fA-F]{3,8}$/.test(String(ui.accent || "")) ? String(ui.accent) : "transparent" }} />
                    <HaloInput
                      value={String(ui.accent || "")}
                      onChange={(e) => update({ ui: { ...ui, accent: e.target.value } })}
                      placeholder="#45474e"
                      shellClassName="h-[32px] w-[130px]"
                    />
                  </div>
                </Row>
              </Section>

              <Section icon={<Network />} title={t("bridge.title")} description={t("bridge.settingsDesc")}>
                <Row label={t("settings.bridgeStatus")} hint={t("bridge.steps")}>
                  <HaloBadge variant={bridgeInstalled ? "success" : "outline"} live={!bridgeInstalled}>
                    {bridgeInstalled ? t("bridge.installed") : t("bridge.notInstalled")}
                  </HaloBadge>
                </Row>
                <div className="flex flex-wrap items-center gap-2">
                  <HaloButton variant="primary" size="sm" onClick={downloadBridge} className="h-[28px]">
                    <Download className="size-3.5" /> {t("bridge.install")}
                  </HaloButton>
                  <HaloButton variant="outline" size="sm" onClick={() => window.open("https://www.tampermonkey.net/", "_blank", "noopener")} className="h-[28px]">
                    <ExternalLink className="size-3.5" /> {t("bridge.tampermonkey")}
                  </HaloButton>
                  <HaloButton variant="ghost" size="sm" onClick={recheck} className="h-[28px]">
                    <RefreshCw className="size-3.5" /> {t("bridge.recheck")}
                  </HaloButton>
                </div>
              </Section>

              <Section icon={<Bell />} title={t("settings.notifyTitle")} description={t("settings.notifyDesc")}>
                <Row
                  label={
                    notifyPermission === "granted" ? t("settings.notifyGranted")
                      : notifyPermission === "denied" ? t("settings.notifyDenied")
                        : notifyPermission === "unsupported" ? t("settings.notifyUnsupported")
                          : t("settings.notifyDefault")
                  }
                >
                  <HaloButton
                    variant="outline"
                    size="sm"
                    disabled={notifyPermission === "unsupported" || notifyPermission === "denied"}
                    onClick={() => {
                      if (typeof Notification === "undefined") return
                      void Notification.requestPermission().then((p) => setNotifyPermission(p))
                    }}
                    className="h-[28px]"
                  >
                    <Bell className="size-3.5" /> {t("settings.notifyEnable")}
                  </HaloButton>
                </Row>
              </Section>
              <Section icon={<KeyRound />} title={t("settings.defaults")} description={t("settings.defaultsDesc")}>
                <Row label={t("settings.defaultProvider")}>
                  <SelectControl
                    value={String(draft.default_provider || "")}
                    onValueChange={(v) => update({ default_provider: v })}
                    options={providers.map((p) => ({ value: String(p.id || ""), label: String(p.id || "provider") }))}
                    className="w-[180px]"
                  />
                </Row>
                <Row label={t("settings.defaultModel")}>
                  <SelectControl
                    value={String(draft.default_model || "")}
                    onValueChange={(v) => update({ default_model: v })}
                    options={currentModels.map((m) => ({ value: m, label: m }))}
                    className="w-[180px]"
                  />
                </Row>
              </Section>
            </HaloTabsContent>

            <HaloTabsContent value="models" className="flex flex-col gap-3">
              {providers.map((p, idx) => (
                <Section
                  key={idx}
                  icon={<Bot />}
                  title={String(p.id || `Provider ${idx + 1}`)}
                  description={t("settings.modelsDesc", { type: String(p.type || "openai") })}
                >
                  <div className="flex items-center justify-between gap-2">
                    <HaloBadge variant="outline">{String(p.type || "openai")}</HaloBadge>
                    <HaloButton variant="ghost" size="icon" className="size-7 text-muted-foreground hover:text-destructive" onClick={() => removeProvider(idx)} aria-label={t("settings.removeProvider")}>
                      <Trash2 className="size-3.5" />
                    </HaloButton>
                  </div>
                  <div className="grid grid-cols-2 gap-3">
                    <HaloField>
                      <HaloFieldLabel>{t("settings.providerId")}</HaloFieldLabel>
                      <HaloInput value={String(p.id || "")} onChange={(e) => updateProvider(idx, { id: e.target.value })} placeholder="provider-id" />
                    </HaloField>
                    <HaloField>
                      <HaloFieldLabel>{t("settings.providerType")}</HaloFieldLabel>
                      <SelectControl
                        value={String(p.type || "openai")}
                        onValueChange={(v) => updateProvider(idx, { type: v })}
                        options={[
                          { value: "openai", label: t("settings.typeOpenai") },
                          { value: "openai-compatible", label: "OpenAI-compatible" },
                          { value: "anthropic", label: t("settings.typeAnthropic") },
                          { value: "azure", label: t("settings.typeAzure") },
                          { value: "echo", label: t("settings.typeEcho") },
                        ]}
                      />
                    </HaloField>
                  </div>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.baseUrl")}</HaloFieldLabel>
                    <HaloInput value={String(p.base_url || "")} onChange={(e) => updateProvider(idx, { base_url: e.target.value })} placeholder="https://api.openai.com/v1" />
                  </HaloField>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.apiKey")}</HaloFieldLabel>
                    <HaloInput type="password" value={String(p.api_key || "")} onChange={(e) => updateProvider(idx, { api_key: e.target.value })} placeholder="sk-..." />
                  </HaloField>
                  <div className="grid grid-cols-2 gap-3">
                    <HaloField>
                      <HaloFieldLabel>{t("settings.providerModel")}</HaloFieldLabel>
                      <HaloInput value={String(p.model || "")} onChange={(e) => updateProvider(idx, { model: e.target.value })} placeholder="gpt-4o-mini" />
                    </HaloField>
                    <HaloField>
                      <HaloFieldLabel>{t("settings.modelsField")}</HaloFieldLabel>
                      <HaloInput
                        value={(Array.isArray(p.models) ? p.models : []).join(", ")}
                        onChange={(e) => updateProvider(idx, { models: e.target.value.split(",").map((s) => s.trim()).filter(Boolean) })}
                        placeholder="gpt-4o-mini, gpt-4o"
                      />
                    </HaloField>
                  </div>
                  <HaloFieldDescription>{t("settings.modelsHint")}</HaloFieldDescription>
                  <div className="grid grid-cols-2 gap-3">
                    <HaloField>
                      <HaloFieldLabel>{t("settings.providerTimeout")}</HaloFieldLabel>
                      <HaloInput type="number" min={1} value={String(p.timeout ?? 120)} onChange={(e) => updateProvider(idx, { timeout: num(e.target.value) })} />
                    </HaloField>
                    <HaloField>
                      <HaloFieldLabel>{t("settings.providerMaxTokens")}</HaloFieldLabel>
                      <HaloInput type="number" min={0} value={String(p.max_tokens ?? 0)} onChange={(e) => updateProvider(idx, { max_tokens: num(e.target.value) })} />
                    </HaloField>
                  </div>
                  {(p.type === "azure" || p.api_version || p.deployment) && (
                    <div className="grid grid-cols-2 gap-3">
                      <HaloField>
                        <HaloFieldLabel>{t("settings.providerApiVersion")}</HaloFieldLabel>
                        <HaloInput value={String(p.api_version || "")} onChange={(e) => updateProvider(idx, { api_version: e.target.value })} placeholder="2024-02-01" />
                      </HaloField>
                      <HaloField>
                        <HaloFieldLabel>{t("settings.providerDeployment")}</HaloFieldLabel>
                        <HaloInput value={String(p.deployment || "")} onChange={(e) => updateProvider(idx, { deployment: e.target.value })} placeholder="deployment-name" />
                      </HaloField>
                    </div>
                  )}
                </Section>
              ))}
              <HaloButton variant="outline" size="sm" onClick={addProvider} className="self-start">
                <Plus className="size-3.5" /> {t("settings.addProvider")}
              </HaloButton>

              <Section icon={<Eye />} title={t("settings.visionTitle")} description={t("settings.visionDesc")}>
                <Row label={t("settings.visionEnabled")} hint={t("settings.visionHint")}>
                  <HaloSwitch
                    checked={Boolean(vision.enabled)}
                    onCheckedChange={(v) => update({ vision: { ...vision, enabled: v } })}
                  />
                </Row>
                <Row label={t("settings.visionProvider")}>
                  <SelectControl
                    value={String(vision.provider || "")}
                    onValueChange={(v) => {
                      const p = providers.find((x) => x.id === v)
                      const firstModel = p ? (Array.isArray(p.models) && p.models.length ? p.models[0] : p.model || "") : ""
                      update({ vision: { ...vision, provider: v, model: firstModel } })
                    }}
                    options={providers.map((p) => ({ value: String(p.id || ""), label: String(p.id || "provider") }))}
                    className="w-[180px]"
                  />
                </Row>
                <Row label={t("settings.visionModel")}>
                  <SelectControl
                    value={String(vision.model || "")}
                    onValueChange={(v) => update({ vision: { ...vision, model: v } })}
                    options={(() => {
                      const vp = providers.find((p) => p.id === vision.provider) || providers[0]
                      if (!vp) return []
                      const ms = Array.isArray(vp.models) ? vp.models : []
                      const single = vp.model ? [vp.model] : []
                      return Array.from(new Set([...ms, ...single].filter(Boolean) as string[])).map((m) => ({ value: m, label: m }))
                    })()}
                    className="w-[180px]"
                  />
                </Row>
              </Section>
            </HaloTabsContent>

            <HaloTabsContent value="telegram" className="flex flex-col gap-3">
              <Section icon={<Send />} title={t("settings.telegramTitle")} description={t("settings.telegramDesc")}>
                <Row label={t("settings.telegramStatus")} hint={tg?.running ? t("settings.tgRunning") : tg?.configured ? t("settings.tgConfigured") : t("settings.tgNotConfigured")}>
                  <HaloBadge variant={tg?.running ? "success" : "outline"} live={Boolean(tg?.running)}>
                    {tg?.running ? t("settings.tgRunning") : tg?.configured ? t("settings.tgConfigured") : t("settings.tgNotConfigured")}
                  </HaloBadge>
                </Row>
                <HaloField>
                  <HaloFieldLabel>{t("settings.botToken")}</HaloFieldLabel>
                  <HaloFieldDescription>{t("settings.telegramTokenHint")}</HaloFieldDescription>
                  <HaloInput
                    type="password"
                    value={String(telegram.token || "")}
                    onChange={(e) => update({ telegram: { ...telegram, token: e.target.value } })}
                    placeholder="123456:ABC-DEF..."
                  />
                </HaloField>
                <HaloField>
                  <HaloFieldLabel>{t("settings.telegramAllowFrom")}</HaloFieldLabel>
                  <HaloFieldDescription>{t("settings.telegramAllowFromHint")}</HaloFieldDescription>
                  <HaloTextarea
                    rows={3}
                    value={(Array.isArray(telegram.allow_from) ? telegram.allow_from : []).join("\n")}
                    onChange={(e) => update({ telegram: { ...telegram, allow_from: parseList(e.target.value) } })}
                    placeholder={"123456789\n987654321"}
                    shellClassName="rounded-[7px] border border-input bg-transparent p-2.5 transition-colors focus-within:border-foreground/35 focus-within:ring-2 focus-within:ring-ring/15"
                    className="min-h-[72px] font-mono text-[12px] leading-[1.55]"
                  />
                </HaloField>
                <Row label={t("settings.telegramStream")} hint={t("settings.telegramStreamHint")}>
                  <HaloSwitch
                    checked={telegram.stream_mode !== false}
                    onCheckedChange={(v) => update({ telegram: { ...telegram, stream_mode: v } })}
                  />
                </Row>
                <Row label={t("settings.telegramReset")} hint={t("settings.telegramResetHint")}>
                  <HaloButton variant="outline" size="sm" onClick={resetTelegram} isLoading={resettingTelegram} className="h-[28px]">
                    <RotateCcw className="size-3.5" /> {t("settings.telegramResetBtn")}
                  </HaloButton>
                </Row>
              </Section>
            </HaloTabsContent>

            <HaloTabsContent value="tools" className="flex flex-col gap-3">
              <Section icon={<Wrench />} title={t("settings.toolsTitle")} description={t("settings.toolsDesc")}>
                <div className="grid grid-cols-2 gap-x-5 gap-y-2.5">
                  {TOOL_KEYS.map((name) => (
                    <div key={name} className="flex items-center justify-between gap-2 rounded-[7px] px-1 py-1">
                      <div>
                        <div className="text-[12.5px] text-foreground">{t(`tools.${name}`)}</div>
                        <div className="font-mono text-[10.5px] text-muted-foreground">{name}</div>
                      </div>
                      <HaloSwitch checked={!disabledList.includes(name)} onCheckedChange={(v) => toggleTool(name, v)} size="sm" />
                    </div>
                  ))}
                </div>
              </Section>
            </HaloTabsContent>

            <HaloTabsContent value="advanced" className="flex flex-col gap-3">
              <Section icon={<FileText />} title={t("settings.agentTitle")} description={t("settings.agentDesc")}>
                <HaloField>
                  <HaloFieldLabel>{t("settings.systemPrompt")}</HaloFieldLabel>
                  <HaloFieldDescription>{t("settings.systemPromptHint")}</HaloFieldDescription>
                  <HaloTextarea
                    rows={8}
                    value={String(agent.system_prompt || "")}
                    onChange={(e) => update({ agent: { ...agent, system_prompt: e.target.value } })}
                    shellClassName="rounded-[7px] border border-input bg-transparent p-2.5 transition-colors focus-within:border-foreground/35 focus-within:ring-2 focus-within:ring-ring/15"
                    className="min-h-[180px] font-mono text-[11.5px] leading-[1.6]"
                  />
                </HaloField>
                <div className="grid grid-cols-2 gap-3">
                  <HaloField>
                    <HaloFieldLabel>{t("settings.maxIterations")}</HaloFieldLabel>
                    <HaloInput type="number" min={1} value={String(agent.max_iterations ?? 32)} onChange={(e) => update({ agent: { ...agent, max_iterations: num(e.target.value) } })} />
                  </HaloField>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.compactThreshold")}</HaloFieldLabel>
                    <HaloFieldDescription>{t("settings.compactThresholdHint")}</HaloFieldDescription>
                    <HaloInput type="number" min={1000} value={String(agent.compact_threshold ?? 120000)} onChange={(e) => update({ agent: { ...agent, compact_threshold: num(e.target.value) } })} />
                  </HaloField>
                </div>
                <div className="grid grid-cols-2 gap-3">
                  <HaloField>
                    <HaloFieldLabel>{t("settings.compactKeepRecent")}</HaloFieldLabel>
                    <HaloInput type="number" min={0} value={String(agent.compact_keep_recent ?? 6)} onChange={(e) => update({ agent: { ...agent, compact_keep_recent: num(e.target.value) } })} />
                  </HaloField>
                </div>
                <Row label={t("settings.agentsFiles")} hint={t("settings.agentsFilesHint")}>
                  <HaloSwitch checked={agent.agents_files !== false} onCheckedChange={(v) => update({ agent: { ...agent, agents_files: v } })} />
                </Row>
              </Section>

              <Section icon={<Brain />} title={t("settings.memorySection")} description={t("settings.memoryHint")}>
                <Row label={t("settings.memory")} hint={t("settings.memoryHint")}>
                  <HaloSwitch checked={memory.enabled !== false} onCheckedChange={(v) => update({ memory: { ...memory, enabled: v } })} />
                </Row>
                <Row label={t("settings.autoRetrieve")} hint={t("settings.autoRetrieveHint")}>
                  <HaloSwitch checked={memory.auto_retrieve !== false} onCheckedChange={(v) => update({ memory: { ...memory, auto_retrieve: v } })} />
                </Row>
                <Row label={t("settings.autoExtract")} hint={t("settings.autoExtractHint")}>
                  <HaloSwitch checked={memory.auto_extract !== false} onCheckedChange={(v) => update({ memory: { ...memory, auto_extract: v } })} />
                </Row>
                <div className="grid grid-cols-2 gap-3">
                  <HaloField>
                    <HaloFieldLabel>{t("settings.maxRetrieved")}</HaloFieldLabel>
                    <HaloInput type="number" min={1} max={50} value={String(memory.max_retrieved ?? 5)} onChange={(e) => update({ memory: { ...memory, max_retrieved: num(e.target.value) } })} />
                  </HaloField>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.similarityThreshold")}</HaloFieldLabel>
                    <HaloInput type="number" min={0} max={1} step={0.05} value={String(sleep.similarity_threshold ?? 0.9)} onChange={(e) => update({ memory: { ...memory, sleep: { ...sleep, similarity_threshold: fnum(e.target.value) } } })} />
                  </HaloField>
                </div>
                <Row label={t("settings.sleepEnabled")}>
                  <HaloSwitch checked={sleep.enabled !== false} onCheckedChange={(v) => update({ memory: { ...memory, sleep: { ...sleep, enabled: v } } })} />
                </Row>
                <div className="grid grid-cols-3 gap-3">
                  <HaloField>
                    <HaloFieldLabel>{t("settings.sleepInterval")}</HaloFieldLabel>
                    <HaloInput type="number" min={1} value={String(sleep.interval_hours ?? 24)} onChange={(e) => update({ memory: { ...memory, sleep: { ...sleep, interval_hours: num(e.target.value) } } })} />
                  </HaloField>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.tempTTL")}</HaloFieldLabel>
                    <HaloInput type="number" min={1} value={String(sleep.temporary_ttl_days ?? 30)} onChange={(e) => update({ memory: { ...memory, sleep: { ...sleep, temporary_ttl_days: num(e.target.value) } } })} />
                  </HaloField>
                  <HaloField>
                    <HaloFieldLabel>{t("settings.archiveRetention")}</HaloFieldLabel>
                    <HaloInput type="number" min={1} value={String(sleep.archive_retention_days ?? 30)} onChange={(e) => update({ memory: { ...memory, sleep: { ...sleep, archive_retention_days: num(e.target.value) } } })} />
                  </HaloField>
                </div>
              </Section>

              <Section icon={<SlidersHorizontal />} title={t("settings.maintenance")}>
                <Row label={t("settings.logLevel")}>
                  <SelectControl
                    value={String(draft.log_level || "info")}
                    onValueChange={(v) => update({ log_level: v })}
                    options={["debug", "info", "warn", "error"].map((v) => ({ value: v, label: v }))}
                    className="w-[130px]"
                  />
                </Row>
                <Row label={t("settings.configVersion")}>
                  <HaloBadge variant="outline">v{String(draft.version ?? 2)}</HaloBadge>
                </Row>
                <Row label={t("settings.restart")} hint={t("settings.restartHint")}>
                  <HaloButton variant="outline" size="sm" onClick={restart}><RefreshCw className="size-3.5" /> {t("settings.restartBtn")}</HaloButton>
                </Row>
                <Row label={t("settings.factoryReset")} hint={t("settings.factoryResetHint")}>
                  <HaloButton variant="destructive" size="sm" onClick={factoryReset}><AlertTriangle className="size-3.5" /> {t("settings.resetBtn")}</HaloButton>
                </Row>
              </Section>
            </HaloTabsContent>
          </HaloTabs>
        </div>
      </div>
    </div>
  )
}
