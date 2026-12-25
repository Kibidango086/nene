export type ThemeMode = "light" | "dark" | "soft-dark"

export interface ProviderConfig {
  id?: string
  type?: string
  api_key?: string
  base_url?: string
  model?: string
  models?: string[]
  timeout?: number
  max_tokens?: number
  api_version?: string
  deployment?: string
  [k: string]: unknown
}

export interface TelegramConfig {
  token?: string
  allow_from?: string[]
  stream_mode?: boolean
  [k: string]: unknown
}

export interface AgentConfig {
  system_prompt?: string
  max_iterations?: number
  compact_threshold?: number
  compact_keep_recent?: number
  agents_files?: boolean
  [k: string]: unknown
}

export interface MemorySleepConfig {
  enabled?: boolean
  interval_hours?: number
  temporary_ttl_days?: number
  archive_retention_days?: number
  similarity_threshold?: number
  [k: string]: unknown
}

export interface MemoryConfig {
  enabled?: boolean
  auto_retrieve?: boolean
  auto_extract?: boolean
  max_retrieved?: number
  sleep?: MemorySleepConfig
  [k: string]: unknown
}

export interface Config {
  version?: number
  telegram?: TelegramConfig
  providers?: ProviderConfig[]
  default_provider?: string
  default_model?: string
  agent?: AgentConfig
  memory?: MemoryConfig
  tools?: { disabled?: string[]; [k: string]: unknown }
  vision?: { enabled?: boolean; provider?: string; model?: string; [k: string]: unknown }
  ui?: { theme?: ThemeMode | string; accent?: string; language?: string; [k: string]: unknown }
  log_level?: string
  [k: string]: unknown
}

export interface StoredToolCall {
  id?: string
  type?: string
  name?: string
  arguments?: string
  function?: { name?: string; arguments?: string }
}

export interface Message {
  role: string
  content: string
  tool_calls?: StoredToolCall[]
  tool_call_id?: string
  name?: string
  created_at?: string
  [k: string]: unknown
}

export type TimelineItem =
  | { type: "text"; content: string }
  | { type: "tool"; id?: string; name: string; args?: string; result?: string; done?: boolean; error?: boolean }

export interface ChatState {
  session?: Session
  session_id?: string
  messages?: Message[] | null
  busy?: boolean
  streaming?: boolean
  model?: string
  provider?: string
  [k: string]: unknown
}

export interface Session {
  id: string
  title?: string
  created_at?: string
  updated_at?: string
  message_count?: number
  model?: string
  provider?: string
  locked?: boolean
  [k: string]: unknown
}

export interface MemoryItem {
  id?: string | number
  content?: string
  text?: string
  type?: string
  tags?: string[]
  created_at?: string
  score?: number
  [k: string]: unknown
}

export interface MemoryStats {
  total?: number
  active?: number
  archived?: number
  by_type?: Record<string, number>
  [k: string]: unknown
}

export interface FileEntry {
  name: string
  path?: string
  is_dir?: boolean
  dir?: boolean
  size?: number
  mod_time?: string
  [k: string]: unknown
}

export interface LogEntry {
  time?: string
  level?: string
  message?: string
  [k: string]: unknown
}

export interface ModelCatalog {
  providers?: { id?: string; name?: string; models?: (string | { id?: string; name?: string })[]; [k: string]: unknown }[]
  default_provider?: string
  default_model?: string
  [k: string]: unknown
}

export interface TelegramStatus {
  enabled?: boolean
  running?: boolean
  username?: string
  error?: string
  [k: string]: unknown
}

export interface OSInfo {
  version?: string
  build?: string
  mode?: string
  [k: string]: unknown
}

export type ApiResult<T> = { ok: true; data: T } | { ok: false; error: string }
