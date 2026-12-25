# Nene

Nene is a personal AI agent that runs in your browser. It is not a coding agent: it helps with everyday questions, planning, writing, research, notes, files and remembering what matters. Under the hood it runs inside a small WebAssembly runtime environment that provides a virtual filesystem, persistence, networking and the browser host; the runtime is an implementation detail.

The browser interface is a single personal workspace with sections for chat, memory, files, logs and settings. It is built with [Cult UI](https://www.cult-ui.com) components pulled from the official registry.

## Build and run

```bash
./scripts/build.sh
./scripts/serve.sh 8080
# scripts/serve.sh serves web/out with the COOP/COEP headers LKL requires
```

Open http://localhost:8080.

To allow network requests from WebAssembly, install `userscript/nene-bridge.user.js` in Tampermonkey. The userscript only activates on pages with `<meta name="nene-os" content="true">`.

The default provider is the offline `echo` provider. Add an OpenAI, Anthropic, Azure or OpenAI-compatible provider in Settings to use a real model.

## Deploy to Vercel

The frontend is a static Next.js export in `web/`, and the prebuilt WebAssembly runtime lives in `web/public/nene.wasm`, `web/public/wasm_exec.js` and `web/public/nene-bridge.user.js`.

1. Run `./scripts/build.sh` locally whenever Go code or the kernel changes, so the committed WASM assets are up to date.
2. Import this repository in Vercel. The root `vercel.json` already sets the install/build commands and `outputDirectory: "web/out"`.
3. If you instead set the Vercel Root Directory to `web`, `web/vercel.json` provides the same configuration for that directory.
4. Deploy. No environment variables or serverless functions are required.

The root `vercel.json` sets the `application/wasm` MIME type, revalidation headers for `nene.wasm`, `wasm_exec.js` and `lkl/lkl.wasm`, and the `Cross-Origin-Opener-Policy: same-origin` + `Cross-Origin-Embedder-Policy: credentialless` headers required for `SharedArrayBuffer` (LKL kernel threads). The frontend also appends a build-time content hash (`?v=<wasm hash>`) when loading the WASM runtime so browsers never keep a stale kernel after a new deployment.

## Interface features

- Chinese / English interface switch in Settings → General, persisted in `/etc/nene.json` under `ui.language`.
- The saved light/dark/soft-dark theme is applied by an inline bootstrap script in the document head before first paint (reading `/etc/nene.json` from localStorage), so the startup screen never flashes the wrong theme.
- Network bridge reminder: when the Tampermonkey userscript is not detected, the main view shows a dismissible banner with download / Tampermonkey / recheck actions; Settings → General also shows bridge status and recheck.
- Settings covers every field in `/etc/nene.json`: theme, accent, language, default provider/model, all provider fields (id, type, base URL, API key, model, models, timeout, max tokens, API version, deployment), Telegram token / `allow_from` / `stream_mode`, tool toggles, agent prompt and compaction limits, memory and sleep settings, log level and config version.
- The Tampermonkey bridge uses the userscript v3 `postMessage` protocol (`ping/pong`, `net-start`, streaming `net-headers`/`net-chunk`/`net-end`, `net-error`, `net-abort`), with fetch streaming as fallback when the userscript is absent.
- The WASM build appends an inline `sourceMappingURL` custom section so browser DevTools no longer logs the invalid `wasm:` source map URL error.
- Cult UI components from the official registry: HaloCard, HaloButton, HaloInput, HaloTextarea, HaloSelect, HaloSwitch, HaloTabs, HaloBadge, HaloToast, HaloField and PromptLibrary.
- Conversation archive: hover a conversation to archive it, toggle the archive button in the sidebar to view archived threads, and restore them with one click.
- Composer attachments: the paperclip button accepts any file (multiple, drag-and-drop supported). Text files are stored as-is in `/workspace/uploads`; binary files are stored as base64 with a readable descriptor, and both insert an `@file:` mention with a removable chip.
- Composer tools: the sliders button opens a live tool toggle popover and saves `tools.disabled` immediately.
- Composer prompts: the sparkles button opens the Cult UI PromptLibrary with personal-assistant prompts for planning, summarizing, drafting replies, research, notes, explaining and translating.
- File manager: places sidebar, clickable breadcrumbs, parent navigation, filter, upload, new file, new folder, rename, copy path, download, delete, text editor with save, and binary file preview.
- Nene's default system prompt was overhauled after reviewing Alma's prompt set (turn prompt, persona/SOUL, personal voice, mood/personality evolution, judgment): it now emphasizes a warm human voice, texting-like rhythm, real opinions, no filler openings, commitment to acting, proactive updates, judgment, honest limitations, memory-driven personal growth, and human reply examples. Config version 3 migrates existing default prompts to the new one.
- Assistant replies can embed images with Markdown `![caption](https://...)` or VFS paths like `![caption](vfs:/workspace/chart.svg)`. The web chat resolves VFS images (including SVG via canvas conversion) and renders them inline through markstream-vue; Telegram sends remote/VFS images as photos.
- Vision fallback model (Settings → Models → "Vision fallback model", config `/etc/nene.json` `vision.enabled/provider/model`, inspired by Alma's `visionModel` setting): when the main model is known text-only (e.g. DeepSeek) or rejects image input, images are first described by the configured vision model (with verbatim text transcription and full scene description) and the text description is passed to the main model instead of the raw image; descriptions are cached per image for the session.
- Image data URLs are validated (magic-byte MIME sniffing + base64 check) before sending; if an OpenAI-compatible provider/model rejects image input with a 400 (for example DeepSeek chat models), the request is retried once as text-only with an explicit "[Image omitted: ...]" note so the conversation continues instead of failing.
- Incoming Telegram photos and image documents are downloaded, saved under `/workspace/uploads/telegram-<chat>-<message>.<ext>`, and passed to vision-capable providers as data URLs (OpenAI-compatible `image_url` parts and Anthropic `image` blocks); session history stores the VFS path so the model can see earlier images after resume.
- Telegram Markdown tables are detected and rendered to PNG with the browser canvas host (`neneRenderTablePNG`), then sent as photos instead of raw pipe text.
- When the user sends an image, the system prompt tells Nene to treat it as content (react to screenshots, memes, photos) rather than doing OCR-style transcription.
- Telegram file delivery is explicit-only: only Markdown links using the `vfs:` scheme (`[report.txt](vfs:/workspace/report.txt)`) are sent as documents. Bare absolute paths mentioned in prose are not auto-attached, and sensitive paths (`/etc/*`, `/var/*`) are blocked. VFS `.b64`, data URLs, SVG, and text files are supported.
- Tool failures never abort the turn: tool errors are converted into tool-result messages (including panics), fed back to the model, and the agent loop continues even if a provider returns `finish_reason: stop` alongside tool calls.
- Streaming and final assistant replies are rendered with [markstream-vue](https://github.com/Simon-He95/markstream-vue) (`MarkdownRender`, `mode="chat"`, progressive `final` state, smooth streaming and code-block streaming) mounted inside a small React/Vue island.
- Live and historical replies render as a chronological timeline: text paragraphs and tool-call rows keep their real order, and later events always append at the end instead of grouping all tools separately. During a turn the UI hides persisted partial assistant/tool rows and renders the in-flight timeline once, preventing duplicate or out-of-order text. Historical tool results are matched to tool calls by id with a name/order fallback so a single call never renders twice (one pending and one completed). Partial persisted messages are never polled into the history while the live timeline is active, and tool arguments are JSON-stringified for both live and historical rows so they render as readable JSON instead of [object Object].
- User disk accounting is explicit: `quota` reports `user_disk_roots=/workspace,/home,/tmp,/mnt` and per-root byte breakdown plus `system_partition_roots=/etc,/var,/prompts,/skills`.
- LKL should only be used by the agent when micro-system tools (shell/python) genuinely cannot do the job; the system prompt and shell tool description enforce this preference.
- Micro shell enhancements: `help --json` capability manifest, `json`/`jq`, `$(command)` and `$((arithmetic))` expansion, `awk`, `diff -u`, `tar` (gzip list/extract/create), `head/tail -c`, `cut -c`, `sed -E`, `grep -c` with loud failures, `find` error reporting, `stat -c`, explicit VFS file quota (`max_file_bytes=1048576`, system state `8 MiB`) with chunked append `>>`, and `python`/`python3` backed by the official Pyodide CPython WebAssembly runtime (v0.28.3, loaded lazily from the jsDelivr CDN). A `linux` command runs real Linux kernel syscalls via LKL (Linux kernel library) compiled to WebAssembly (`linux.js` 0.4.0, `lkl.wasm`): it lazy-loads on first use, provides a persistent shell userland over the real kernel VFS/procfs, syncs VFS files, runs wasm-native ELF programs via `linux --file /workspace/program.wasm`, attaches the `epkg` package manager (`epkg list/search/install/remove`), reconciles VFS files both ways on every command so deleted files never linger in the kernel view, and hibernates after 20 s idle by snapshotting the guest filesystem and shutting the WASM kernel down (waking from the snapshot on the next command). The Python bridge mounts only changed files incrementally into Pyodide (skipping files over 8 MiB or exceeding a 24 MiB mount budget, and refusing to sync back files over 8 MiB with an explicit warning). On an out-of-memory/abort error the Pyodide instance is reset and the command returns a clear "Python 实例因内存不足已重置（OOM）" message instead of hanging. The VFS is mounted into Pyodide's virtual filesystem at its real paths: `/workspace`, `/home`, `/etc`, `/prompts`, `/skills`, `/var` and `/tmp` (with `/vfs/tmp` kept as a symlink alias to `/tmp`). Pyodide/Python temporary files are redirected to `/pyodide-tmp` via `TMPDIR` and `tempfile.tempdir`, keeping them separate from the VFS `/tmp`. Python-created/modified/deleted files are synced back into the Go VFS after each run.
- Original cat mascot app icon (`icon.svg` / `favicon.svg`) with no letter monogram.
- Starting a new conversation keeps all previous conversations active in the sidebar (it no longer archives them); only an explicit archive action or `/reset` moves a conversation to the archive.
- Starting a new conversation while already on an empty new conversation keeps the existing empty conversation instead of creating another one.
- Settings → Telegram includes a "Reset Telegram context" action that archives every Telegram session and resets live workers/streams; the bot also registers `/new`, `/reset`, `/help`, `/sessions`, `/resume`, `/rename`, `/model`, `/compact`, `/handoff`, `/export`, `/memory`, `/status`, `/skills` and `/templates` via `setMyCommands`.

## Networking

The Go kernel uses a custom `http.RoundTripper` (`pkg/netbridge`). In the browser it sends requests to the host, which first tries streaming `fetch`. If fetch fails because of CORS or network policy, the host forwards the request to the Tampermonkey userscript; the userscript performs `GM_xmlhttpRequest` and streams progress chunks back. Providers, Telegram polling, `websearch` and `webfetch` all use this path.

## Storage

The runtime keeps an in-memory virtual filesystem (`pkg/vfs`) persisted to `localStorage`:

| Path | Content |
|------|---------|
| `/etc/nene.json` | Configuration |
| `/workspace/` | Agent working directory |
| `/workspace/.nene/skills`, `/skills` | Skills (`SKILL.md`) |
| `/workspace/.nene/prompts`, `/prompts` | Prompt templates |
| `/etc/AGENTS.md`, `/AGENTS.md`, `/workspace/AGENTS.md` | Prompt instructions |
| `/home/MEMORY.md` | Curated long-term file memory |
| `/home/memory/YYYY-MM-DD.md` | Daily notes |
| `/home/people/<name>.md` | People profiles |
| `/var/memory/state.json` | Structured memories, archive, sleep runs |
| `/var/sessions/state.json` | Conversations and messages |

Configuration is a single JSON file edited in Settings or Files. Legacy configuration compatibility, SQLite and native CLI operation have been removed.


## Architecture

```
web/                    Next.js static export (Cult UI) + host bridge
  src/app/              App Router layout, page and global Alma theme tokens
  src/lib/host.ts       localStorage VFS backend, fetch + Tampermonkey net bridge
  src/lib/i18n.tsx      Chinese / English UI translations
  src/components/       Chat, composer, sidebar, settings, memory, files, logs
  src/components/ui/    Cult UI components from the official registry
  public/               icon.svg, favicon.svg, prebuilt nene.wasm, wasm_exec.js, userscript
userscript/
  nene-bridge.user.js   GM_xmlhttpRequest bridge
cmd/nene/               js/wasm kernel entrypoint (native build prints a WASM-only notice)
pkg/
├── kernel/             Runtime kernel: boot, agent runtime, JS API, events
├── vfs/                Virtual filesystem + localStorage backend
├── config/             /etc/nene.json
├── memory/             Structured + file memory, archive, sleep, extraction
├── sessions/           Session/message store, search, compaction
├── prompt/             AGENTS.md, skills, templates, mentions
├── agent/              Agent loop, compaction, dispatcher, commands
├── model/              OpenAI, Anthropic, Azure, echo providers + SSE parser
├── netbridge/          http.Client via host bridge (WASM) or net/http (native tests)
├── telegram/           Telegram channel
├── bus/                Inbound/outbound/stream message bus
└── tool/               Agent tools
scripts/build.sh        Build nene.wasm + wasm_exec.js + Next static export (web/out)
scripts/serve.sh        Serve web/out locally
```

## Development

```bash
go test ./...
GOOS=js GOARCH=wasm go build ./...
./scripts/build.sh
```

## License

MIT — see [LICENSE](LICENSE).
