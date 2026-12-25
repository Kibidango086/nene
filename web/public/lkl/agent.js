/**
 * linux.js — AI agent sandbox API.
 *
 * Built on top of `Linux` to give agent frameworks the shape they want:
 *   - File staging confined to a workdir (`putFile`, `getFile`, `listFiles`)
 *   - LLM file tools (`fileToolDefinitions`, `handleToolCall`)
 *   - Command policy (allow/deny lists) and output caps
 *
 * ```ts
 * const linux = await Linux.create({ memory: 256 });
 * const agent = linux.agent({ workdir: '/workspace' });
 *
 * // Hand these to your model's `tools`, route its calls back:
 * const tools = agent.fileToolDefinitions();
 * const reply = await agent.handleToolCall('write_file', { path: 'a.txt', content: 'hi' });
 * ```
 *
 * `run` / `stream` / `session` keep their signatures but reject with
 * the built-in userland (src/userland.ts), which does every file operation
 * through real kernel syscalls.
 *
 * License: MIT.
 */
/**
 * The agent sandbox. Build one via `linux.agent(config)`.
 *
 * All methods enforce the configured policy (allowedCommands, deniedCommands,
 * defaultTimeout, maxOutputBytes) before delegating to the underlying Linux.
 */
export class AgentSandbox {
    linux;
    cfg;
    workdirReady = false;
    constructor(linux, cfg) {
        this.linux = linux;
        this.cfg = cfg;
    }
    /** One-shot exec with policy + output cap applied. */
    async run(command, opts = {}) {
        this.checkPolicy(command);
        await this.ensureWorkdir();
        const cwd = opts.cwd ?? this.cfg.workdir;
        const wrapped = this.wrapWithEnvAndCwd(command, cwd);
        const startedAt = Date.now();
        const timeout = opts.timeout ?? this.cfg.defaultTimeout;
        const result = await this.linux.exec(wrapped, timeout);
        let stdout = result.stdout;
        let truncated = false;
        if (stdout.length > this.cfg.maxOutputBytes) {
            stdout = stdout.slice(0, this.cfg.maxOutputBytes);
            truncated = true;
        }
        return {
            stdout,
            stderr: result.stderr,
            exitCode: result.exitCode,
            duration: Date.now() - startedAt,
            truncated,
            killed: result.timedOut,
            command,
        };
    }
    /**
     * Stream stdout chunks for a long-running command. The returned iterator
     * yields whatever new bytes arrive between polls; consumers can break early
     * to "kill" the command (best-effort — the timeout still applies).
     */
    async *stream(command, opts = {}) {
        this.checkPolicy(command);
        await this.ensureWorkdir();
        const cwd = opts.cwd ?? this.cfg.workdir;
        const timeout = opts.timeout ?? this.cfg.defaultTimeout;
        const wrapped = this.wrapWithEnvAndCwd(command, cwd);
        // Run the whole command, then yield its stdout in chunks. True streaming
        // requires a kernel-side pty fan-out; that's a follow-up once lkl.wasm
        // exposes a second output channel. The chunked yield still lets agents
        // react quickly because exec returns as soon as the sentinel arrives.
        const result = await this.linux.exec(wrapped, timeout);
        let remaining = result.stdout;
        if (remaining.length > this.cfg.maxOutputBytes) {
            remaining = remaining.slice(0, this.cfg.maxOutputBytes);
        }
        const CHUNK = 8192;
        while (remaining.length > 0) {
            yield remaining.slice(0, CHUNK);
            remaining = remaining.slice(CHUNK);
        }
    }
    /**
     * Open a long-lived session. State (cwd, env, shell variables) persists
     * across `send()` calls. Backed by the same Linux instance — multiple
     * sessions share the underlying guest shell, so they're serialized.
     */
    async session() {
        this.checkPolicy('true'); // policy precheck: ensure sessions are allowed
        await this.ensureWorkdir();
        const cfg = this.cfg;
        const linux = this.linux;
        let cwd = cfg.workdir;
        let closed = false;
        let busy = Promise.resolve();
        return {
            get closed() { return closed; },
            async send(command, timeout) {
                if (closed)
                    throw new Error('session closed');
                // Serialize to preserve cwd transitions across `cd`.
                const myTurn = busy.then(async () => {
                    const startedAt = Date.now();
                    const wrapped = wrapForSession(command, cwd, cfg.env);
                    const result = await linux.exec(wrapped, timeout ?? cfg.defaultTimeout);
                    let stdout = result.stdout;
                    let truncated = false;
                    // Extract the trailing __PWD__ marker so we can track cwd.
                    const pwdMatch = stdout.match(/\n__PWD__:([^\n]+)\s*$/);
                    if (pwdMatch) {
                        cwd = pwdMatch[1].trim();
                        stdout = stdout.slice(0, pwdMatch.index ?? stdout.length);
                    }
                    if (stdout.length > cfg.maxOutputBytes) {
                        stdout = stdout.slice(0, cfg.maxOutputBytes);
                        truncated = true;
                    }
                    return {
                        stdout,
                        stderr: result.stderr,
                        exitCode: result.exitCode,
                        duration: Date.now() - startedAt,
                        truncated,
                        killed: result.timedOut,
                        command,
                    };
                });
                busy = myTurn.then(() => { }, () => { });
                return myTurn;
            },
            async cwd() { return cwd; },
            async close() {
                if (closed)
                    return;
                closed = true;
                // Nothing to free at the guest level — sessions are pure host bookkeeping.
            },
        };
    }
    /** Upload a file (string or bytes) to the workdir. */
    async putFile(relativePath, content) {
        await this.ensureWorkdir();
        const path = this.resolveInWorkdir(relativePath);
        await this.linux.writeFile(path, content);
    }
    /** Read a file from the workdir as text. */
    async getFile(relativePath) {
        const path = this.resolveInWorkdir(relativePath);
        return this.linux.readFile(path);
    }
    /** List the workdir contents (non-recursive). */
    async listFiles(relativePath = '') {
        const path = relativePath ? this.resolveInWorkdir(relativePath) : this.cfg.workdir;
        const entries = await this.linux.readdir(path);
        return entries.map((e) => ({ name: e.name, size: e.size, isDirectory: e.isDirectory }));
    }
    /**
     * Function-call schema for the shell tool (OpenAI / Anthropic format).
     *
     * The command runs in the built-in userland over the real kernel VFS; guest
     * ELF binaries are not executable, so the description says exactly which
     * commands exist. {@link fileToolDefinitions} + {@link handleToolCall} remain
     * available for narrower, path-scoped tools.
     */
    toolDefinition() {
        return {
            name: 'run_shell',
            description: 'Run a shell command in the sandbox. The built-in userland implements ls, cat, cp, mv, rm, '
                + 'mkdir, touch, stat, find, wc, head, tail, grep, echo, env, export, uname, df, free, ps, '
                + 'mount, date, id, whoami, hostname, which, pwd, cd — over the real kernel VFS, with pipes, '
                + 'redirection and && sequencing. Guest ELF binaries cannot be executed.',
            input_schema: {
                type: 'object',
                properties: {
                    command: { type: 'string', description: 'Shell command line to execute.' },
                    cwd: { type: 'string', description: `Working directory (defaults to ${this.cfg.workdir}).` },
                },
                required: ['command'],
            },
        };
    }
    /**
     * Function-call schemas for the filesystem tools that work in this build
     * (read_file, write_file, list_files), confined to the workdir. Dispatch
     * the model's calls with {@link handleToolCall}.
     */
    fileToolDefinitions() {
        const path = { type: 'string', description: `Path relative to ${this.cfg.workdir} (or absolute inside it).` };
        return [
            {
                name: 'read_file',
                description: `Read a UTF-8 text file from the sandbox. Output is truncated past ${this.cfg.maxOutputBytes} bytes.`,
                input_schema: { type: 'object', properties: { path }, required: ['path'] },
            },
            {
                name: 'write_file',
                description: 'Create or overwrite a text file in the sandbox (parent directories are created).',
                input_schema: {
                    type: 'object',
                    properties: { path, content: { type: 'string', description: 'Full file contents.' } },
                    required: ['path', 'content'],
                },
            },
            {
                name: 'list_files',
                description: 'List a directory in the sandbox. Directories end with "/".',
                input_schema: { type: 'object', properties: { path: { ...path, description: path.description + ' Defaults to the workdir.' } } },
            },
        ];
    }
    /**
     * Execute one tool call produced from {@link fileToolDefinitions}. Returns
     * the text to hand back to the model; errors are returned as text too
     * (prefixed "error:") so the model can recover.
     */
    async handleToolCall(name, input) {
        try {
            switch (name) {
                case 'read_file': {
                    const text = await this.getFile(String(input.path ?? ''));
                    return text.length > this.cfg.maxOutputBytes
                        ? text.slice(0, this.cfg.maxOutputBytes) + '\n[truncated]'
                        : text;
                }
                case 'write_file':
                    await this.putFile(String(input.path ?? ''), String(input.content ?? ''));
                    return 'ok';
                case 'list_files': {
                    const entries = await this.listFiles(input.path === undefined ? '.' : String(input.path));
                    return entries.map((e) => (e.isDirectory ? `${e.name}/` : e.name)).sort().join('\n');
                }
                default:
                    return `error: unknown tool '${name}'`;
            }
        }
        catch (err) {
            return `error: ${err.message}`;
        }
    }
    // ─── Internals ───────────────────────────────────────────────────────
    checkPolicy(command) {
        const head = firstToken(command);
        if (!head)
            throw new Error('agent: empty command');
        if (this.cfg.allowedCommands && this.cfg.allowedCommands.length > 0 &&
            !this.cfg.allowedCommands.includes(head)) {
            throw new Error(`agent: command '${head}' is not in the allowlist`);
        }
        if (this.cfg.deniedCommands.includes(head)) {
            throw new Error(`agent: command '${head}' is denied`);
        }
    }
    async ensureWorkdir() {
        if (this.workdirReady)
            return;
        const exists = await this.linux.exists(this.cfg.workdir);
        if (!exists)
            await this.linux.mkdir(this.cfg.workdir);
        this.workdirReady = true;
    }
    wrapWithEnvAndCwd(command, cwd) {
        const envPart = Object.entries(this.cfg.env)
            .map(([k, v]) => `${k}=${shQuote(v)}`)
            .join(' ');
        const prefix = envPart ? `env ${envPart} ` : '';
        return `cd ${shQuote(cwd)} && ${prefix}${command}`;
    }
    /**
     * Resolve a caller path against the workdir and confine it there.
     * Normalizes `.`/`..` first — a plain prefix check let
     * `../etc/passwd` and `/workspace/../etc/passwd` escape.
     */
    resolveInWorkdir(rel) {
        const root = normalizePosix(this.cfg.workdir);
        const full = normalizePosix(rel.startsWith('/') ? rel : `${root}/${rel}`);
        if (full !== root && !full.startsWith(root === '/' ? '/' : `${root}/`)) {
            throw new Error(`agent: path '${rel}' is outside the workdir`);
        }
        return full;
    }
}
/* ─── Helpers ─────────────────────────────────────────────────────────── */
/** Collapse `.`, `..` and duplicate slashes in an absolute POSIX path. */
function normalizePosix(path) {
    const out = [];
    for (const seg of path.split('/')) {
        if (seg === '' || seg === '.')
            continue;
        if (seg === '..')
            out.pop();
        else
            out.push(seg);
    }
    return '/' + out.join('/');
}
function firstToken(command) {
    const trimmed = command.trim();
    // Strip leading env assignments (FOO=bar BAZ=qux real-cmd ...).
    let i = 0;
    while (i < trimmed.length) {
        const space = trimmed.indexOf(' ', i);
        const token = space === -1 ? trimmed.slice(i) : trimmed.slice(i, space);
        if (!/^[A-Za-z_][A-Za-z0-9_]*=/.test(token)) {
            // Strip a leading path: `/bin/cat` -> `cat`.
            const slash = token.lastIndexOf('/');
            return slash >= 0 ? token.slice(slash + 1) : token;
        }
        if (space === -1)
            break;
        i = space + 1;
    }
    return '';
}
function shQuote(s) {
    return `'${s.replace(/'/g, `'\\''`)}'`;
}
function wrapForSession(command, cwd, env) {
    const envPart = Object.entries(env)
        .map(([k, v]) => `${k}=${shQuote(v)}`)
        .join(' ');
    const prefix = envPart ? `env ${envPart} ` : '';
    return `cd ${shQuote(cwd)} && (${prefix}${command}); __agent_rc=$?; printf '\\n__PWD__:%s' "$(pwd)"; exit $__agent_rc`;
}
/** Build an AgentSandbox with fully-resolved defaults. */
export function buildAgent(linux, cfg = {}) {
    const resolved = {
        workdir: cfg.workdir ?? '/workspace',
        allowedCommands: cfg.allowedCommands ?? [],
        deniedCommands: cfg.deniedCommands ?? [],
        defaultTimeout: cfg.defaultTimeout ?? 30_000,
        maxOutputBytes: cfg.maxOutputBytes ?? 1_048_576,
        env: cfg.env ?? {},
    };
    return new AgentSandbox(linux, resolved);
}
//# sourceMappingURL=agent.js.map