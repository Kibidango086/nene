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
