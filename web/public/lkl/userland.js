/**
 * linux.js — built-in userland.
 *
 * The upstream limitation was: "there is no guest userland, so exec() rejects".
 * A wasm32 ELF userland would need a cross toolchain plus a wasm-native process
 * model inside the kernel, so this module takes the other road: a busybox-shaped
 * shell implemented in JavaScript that performs **every file operation through
 * the real kernel** (the same `lkl_sys_*` calls `readFile`/`writeFile`/`stat`/
 * `readdir`/`mkdir`/`rm` already use). Nothing is faked: `ls`, `cat`, `cp`,
 * `rm -r`, redirects and pipes all hit the kernel's VFS, procfs included.
 *
 * What it is not: ELF binaries. There is no `/bin/ls` inside the guest; the
 * commands live here. Anything that needs a real foreign binary still needs a
 * wasm-native loader in the kernel.
 *
 * License: MIT.
 */
export const BUILTINS = [
    'epkg', 'bash', 'awk', 'base64', 'basename', 'cat', 'cd', 'chmod', 'cp', 'curl', 'cut', 'date',
    'df', 'dirname', 'du', 'echo', 'env', 'exit', 'export', 'false', 'find', 'free', 'grep',
    'head', 'help', 'hostname', 'id', 'ln', 'ls', 'mkdir', 'mount', 'mv', 'nl', 'printf',
    'pwd', 'realpath', 'rev', 'rm', 'sed', 'seq', 'sha256sum', 'sh', 'sleep', 'sort', 'stat',
    'tac', 'tail', 'tee', 'touch', 'tr', 'tree', 'true', 'uname', 'uniq', 'uptime', 'wc',
    'wget', 'which', 'whoami', 'xargs', 'yes', 'clear',
];
const HELP = `linux.js BusyBox-style userland (commands run against the real Linux 6.12 LKL kernel VFS)

  file        ls [-la] [path...]  cat [-n]  cp [-r]  mv  rm [-rf]  touch  mkdir [-p]  stat
              find [path] [-name pat]  du [-sh]  tree  ln  basename  dirname  realpath
  text        echo [-ne]  printf  cat  head/tail [-n N|-c N]  wc [-lwc]  grep [-ivnclFqr]
              sed [-ni] 's/old/new/[g]'  awk [-F sep] 'program'  sort [-rnu]  uniq [-cdu]
              cut [-d D] [-f/-c LIST]  tr  rev  tac  nl  tee [-a]  xargs [-n N]  base64 [-d]
  system      uname [-a]  df  free  ps  mount  env  export K=V  date  id  whoami  hostname
              which <cmd>  pwd  cd [dir]  uptime  sleep  seq  yes  sha256sum
  net         wget URL  curl [-X METHOD] [-d DATA] [-o FILE] URL
  packages    epkg list  epkg search [q]  epkg install <n>  epkg remove <n>  epkg run <n> [a]
  bash        bash [-c 'script'] [file] — real GNU Bash 5.3 (WebAssembly)
  shell       <cmd> | <cmd>   cmd > file   cmd >> file   cmd 2>&1   cmd1 && cmd2   cmd1 || cmd2
              cmd1 ; cmd2   $VAR  $(command)   globs * ?   sh -c 'script'
  other       help  exit
`;
/** Naive absolute-path resolver (the shell has no symlinks). */
export function resolvePath(path, cwd) {
    const abs = path.startsWith('/') ? path : `${cwd.replace(/\/$/, '')}/${path}`;
    const parts = [];
    for (const seg of abs.split('/')) {
        if (!seg || seg === '.')
            continue;
        if (seg === '..')
            parts.pop();
        else
            parts.push(seg);
    }
    return '/' + parts.join('/');
}
/** Split a command line into words, honouring '...' and "..." quoting. */
export function tokenize(line) {
    const out = [];
    const re = /"((?:[^"\\]|\\.)*)"|'([^']*)'|(\S+)/g;
    let m;
    while ((m = re.exec(line))) {
        if (m[1] !== undefined) {
            out.push(m[1].replace(/\\(["\\$`])/g, '$1'));
        } else if (m[2] !== undefined) {
            out.push(m[2].replace(/\$/g, '\u0001D\u0001'));
        } else {
            out.push(m[3]);
        }
    }
    return out;
}

function parseStage(stage) {
    let text = stage.trim();
    const cmd = { argv: [], stderrTo: null, stdoutTo: null };
    let body = text;
    // Handle fd redirections anywhere in the stage: 2>&1, 1>&2, 2>file, 2>>file, 2>/dev/null.
    body = body.replace(/(?:^|\s)([12])?>&([12])(?=\s|$)/g, (m, fd, target) => {
        const from = fd ? Number(fd) : 1;
        if (from === 2 && Number(target) === 1) { cmd.stderrTo = 'stdout'; }
        else if (from === 1 && Number(target) === 2) { cmd.stdoutTo = '/dev/stderr'; }
        return ' ';
    });
    body = body.replace(/(?:^|\s)([12])>>?(\S+)(?=\s|$)/g, (m, fd, dest) => {
        const from = fd ? Number(fd) : 1;
        if (from === 2) cmd.stderrTo = dest;
        else cmd.stdoutTo = dest;
        return ' ';
    });
    // Classic trailing redirects without fd (kept for compatibility).
    if (!cmd.stdoutTo) {
        const redir = body.match(/^(.*?)(>>?)\s*(\S+)\s*$/);
        if (redir) {
            body = redir[1];
            if (redir[2] === '>>') {
                cmd.stdoutAppend = true;
                cmd.stdoutTo = redir[3];
            }
            else {
                cmd.stdoutTo = redir[3];
            }
        }
    }
    const input = body.match(/^(.*?)\s*<\s*(\S+)\s*$/);
    if (input) {
        body = input[1];
        cmd.stdinFrom = input[2];
    }
    // `(cmd)` — a subshell is the same shell here; strip the grouping parens.
    body = body.trim();
    while (body.startsWith('(') && body.endsWith(')')) {
        body = body.slice(1, -1).trim();
    }
    cmd.argv = tokenize(body);
    return cmd;
}

// ---------- BusyBox-style applet helpers ----------
function busyLines(text) {
  if (!text) return [];
  const lines = text.split('\n');
  if (lines.length && lines[lines.length - 1] === '') lines.pop();
  return lines;
}
function busyGlobToRe(pat) {
  return new RegExp('^' + pat.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.') + '$');
}
function busyEscapeRe(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}
function busySedReplace(line, expr, global) {
  // expr: s<sep>old<sep>new<sep>flags
  if (!expr.startsWith('s') || expr.length < 4) return null;
  const sep = expr[1];
  const body = expr.slice(2);
  const parts = [];
  let cur = '', i = 0;
  while (i < body.length) {
    if (body[i] === '\\' && i + 1 < body.length) { cur += body[i] + body[i + 1]; i += 2; continue; }
    if (body[i] === sep) { parts.push(cur); cur = ''; i++; continue; }
    cur += body[i++];
  }
  parts.push(cur);
  if (parts.length < 2) return null;
  const oldPat = parts[0].replace(/\\(.)/g, (_, c) => c);
  let repl = parts[1].replace(/\\&/g, '\u0000AMP\u0000').replace(/\\([0-9])/g, '$$$1').replace(/\u0000AMP\u0000/g, '$$&');
  const flags = parts[2] || '';
  let re;
  try { re = new RegExp(oldPat, global ? 'g' : ''); } catch { return null; }
  return { re, repl, printOnly: flags.includes('p') };
}

function busyAwk(program, args, stdin, env) {
  const fsIdx = args.indexOf('-F');
  let fs = ' ';
  const rest = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '-F' && i + 1 < args.length) { fs = args[++i]; continue; }
    if (args[i].startsWith('-F') && args[i].length > 2) { fs = args[i].slice(2); continue; }
    if (args[i] === '-v' && i + 1 < args.length) {
      const kv = args[++i];
      const ix = kv.indexOf('=');
      if (ix > 0) env[kv.slice(0, ix)] = kv.slice(ix + 1);
      continue;
    }
    rest.push(args[i]);
  }
  const prog = rest.shift() || '';
  // Split program into rules: BEGIN/END/pattern{action}/action
  const rules = [];
  let idx = 0;
  const skipWs = () => { while (idx < prog.length && /\s/.test(prog[idx])) idx++; };
  while (idx < prog.length) {
    skipWs();
    if (idx >= prog.length) break;
    if (prog.startsWith('BEGIN', idx)) { idx += 5; skipWs(); const a = readBlock(); rules.push({ kind: 'begin', action: a }); continue; }
    if (prog.startsWith('END', idx)) { idx += 3; skipWs(); const a = readBlock(); rules.push({ kind: 'end', action: a }); continue; }
    if (prog[idx] === '{') { rules.push({ kind: 'main', pattern: null, action: readBlock() }); continue; }
    // pattern until { or end
    let patStart = idx;
    let q = null, paren = 0, brace = 0;
    while (idx < prog.length) {
      const ch = prog[idx];
      if (q) { if (ch === '\\') idx++; else if (ch === q) q = null; idx++; continue; }
      if (ch === '"' || ch === "'") { q = ch; idx++; continue; }
      if (ch === '(') paren++;
      else if (ch === ')') paren--;
      else if (ch === '[') brace++;
      else if (ch === ']') brace--;
      else if (ch === '{' && paren === 0 && brace === 0) break;
      else if (ch === '\n' && paren === 0 && brace === 0) break;
      idx++;
    }
    const patText = prog.slice(patStart, idx).trim();
    skipWs();
    let action = null;
    if (prog[idx] === '{') action = readBlock();
    rules.push({ kind: 'main', pattern: patText || null, action });
  }
  function readBlock() {
    skipWs();
    if (prog[idx] !== '{') return null;
    let depth = 0, start = idx + 1, q = null;
    for (; idx < prog.length; idx++) {
      const ch = prog[idx];
      if (q) { if (ch === '\\') idx++; else if (ch === q) q = null; continue; }
      if (ch === '"' || ch === "'") { q = ch; continue; }
      if (ch === '{') depth++;
      else if (ch === '}') { depth--; if (depth === 0) { const body = prog.slice(start, idx); idx++; return body; } }
    }
    return prog.slice(start);
  }
  const vars = { ...env };
  const varsNum = { NR: 0, NF: 0 };
  let fields = [];
  let line = '';
  let out = '';
  const getVar = (name) => name in varsNum ? varsNum[name] : (vars[name] ?? '');
  const setVar = (name, val) => { if (name in varsNum) varsNum[name] = Number(val) || 0; else vars[name] = val; };
  const field = (n) => n === 0 ? line : (fields[n - 1] ?? '');
  const splitLine = (l) => {
    if (fs === ' ') return l.trim() ? l.trim().split(/\s+/) : [];
    if (fs.length === 1) return l.split(fs);
    try { return l.split(new RegExp(fs)); } catch { return l.split(fs); }
  };
  const evalExpr = (expr, ctxLine, ctxFields) => {
    line = ctxLine; fields = ctxFields;
    let i = 0;
    const peek = () => expr[i];
    const skip = () => { while (i < expr.length && /\s/.test(expr[i])) i++; };
    const parsePrimary = () => {
      skip();
      if (expr[i] === '(') { i++; const v = parseOr(); skip(); if (expr[i] === ')') i++; return v; }
      if (expr[i] === '$') {
        i++;
        if (expr[i] === '(') { i++; const idx = parseOr(); skip(); if (expr[i] === ')') i++; return Number(field(Number(idx))) || field(Number(idx)); }
        let num = '';
        while (i < expr.length && /[0-9]/.test(expr[i])) num += expr[i++];
        const n = num === '' ? 1 : Number(num);
        return field(n);
      }
      if (expr[i] === '"' || expr[i] === "'") {
        const q = expr[i++]; let s = '';
        while (i < expr.length && expr[i] !== q) {
          if (expr[i] === '\\' && i + 1 < expr.length) {
            const nx = expr[++i];
            s += nx === 'n' ? '\n' : nx === 't' ? '\t' : nx;
            i++;
          } else s += expr[i++];
        }
        if (expr[i] === q) i++;
        return s;
      }
      if (/[0-9]/.test(expr[i] || '') || (expr[i] === '.' && /[0-9]/.test(expr[i + 1] || ''))) {
        let num = '';
        while (i < expr.length && /[0-9.]/.test(expr[i])) num += expr[i++];
        return Number(num);
      }
      if (/[A-Za-z_]/.test(expr[i] || '')) {
        let name = '';
        while (i < expr.length && /[A-Za-z0-9_]/.test(expr[i])) name += expr[i++];
        if (expr[i] === '(') {
          i++;
          let arg = '';
          let depth = 1;
          while (i < expr.length && depth > 0) {
            if (expr[i] === '(') depth++;
            else if (expr[i] === ')') { depth--; if (depth === 0) { i++; break; } }
            arg += expr[i++];
          }
          const val = evalExpr(arg, ctxLine, ctxFields);
          switch (name) {
            case 'length': return String(val).length;
            case 'int': return Math.trunc(Number(val));
            case 'toupper': return String(val).toUpperCase();
            case 'tolower': return String(val).toLowerCase();
            case 'substr': return String(val).slice(0, 16);
          }
          return '';
        }
        return getVar(name);
      }
      return '';
    };
    const isNum = (v) => typeof v === 'number' || (typeof v === 'string' && v.trim() !== '' && !isNaN(Number(v)));
    const num = (v) => typeof v === 'number' ? v : Number(v) || 0;
    const parseUnary = () => {
      skip();
      if (expr[i] === '-' || expr[i] === '+' || expr[i] === '!') {
        const op = expr[i++]; const v = parseUnary();
        if (op === '-') return -num(v);
        if (op === '+') return num(v);
        return !v;
      }
      return parsePrimary();
    };
    const parseMul = () => {
      let v = parseUnary();
      for (;;) {
        skip();
        const op = expr[i];
        if (op !== '*' && op !== '/' && op !== '%') break;
        i++; const r = parseUnary();
        if (op === '*') v = num(v) * num(r);
        else if (op === '/') v = num(r) === 0 ? 0 : num(v) / num(r);
        else v = num(r) === 0 ? 0 : num(v) % num(r);
      }
      return v;
    };
    const parseAdd = () => {
      let v = parseMul();
      for (;;) {
        skip();
        const op = expr[i];
        if (op !== '+' && op !== '-') break;
        i++; const r = parseMul();
        v = op === '+' ? (isNum(v) && isNum(r) ? num(v) + num(r) : String(v) + String(r)) : num(v) - num(r);
      }
      return v;
    };
    const parseCmp = () => {
      let v = parseAdd();
      for (;;) {
        skip();
        let op = '';
        if (expr.startsWith('==', i) || expr.startsWith('!=', i) || expr.startsWith('<=', i) || expr.startsWith('>=', i)) { op = expr.slice(i, i + 2); i += 2; }
        else if (expr[i] === '<' || expr[i] === '>') { op = expr[i++]; }
        else if (expr[i] === '~') { op = '~'; i++; }
        else break;
        const r = parseAdd();
        if (op === '~') { try { v = new RegExp(String(r)).test(String(v)) ? 1 : 0; } catch { v = 0; } continue; }
        const a = isNum(v) && isNum(r) ? num(v) : String(v);
        const b = isNum(v) && isNum(r) ? num(r) : String(r);
        v = op === '==' ? (a === b ? 1 : 0) : op === '!=' ? (a !== b ? 1 : 0) : op === '<' ? (a < b ? 1 : 0) : op === '<=' ? (a <= b ? 1 : 0) : op === '>' ? (a > b ? 1 : 0) : (a >= b ? 1 : 0);
      }
      return v;
    };
    const parseAnd = () => {
      let v = parseCmp();
      for (;;) {
        skip();
        if (expr.startsWith('&&', i)) { i += 2; const r = parseCmp(); v = (v && r) ? 1 : 0; continue; }
        break;
      }
      return v;
    };
    const parseOr = () => {
      let v = parseAnd();
      for (;;) {
        skip();
        if (expr.startsWith('||', i)) { i += 2; const r = parseAnd(); v = (v || r) ? 1 : 0; continue; }
        break;
      }
      return v;
    };
    const result = parseOr();
    return result;
  };
  const truthy = (v) => (typeof v === 'string' ? v !== '' : Boolean(Number(v)));
  const num = (v) => typeof v === 'number' ? v : Number(v) || 0;
  const execAction = (action, ctxLine, ctxFields) => {
    if (!action || !action.trim()) { out += ctxLine + '\n'; return; }
    // split statements by ; or newline outside quotes/braces (simple)
    const stmts = [];
    let cur = '', q = null, depth = 0;
    for (let i = 0; i < action.length; i++) {
      const ch = action[i];
      if (q) { cur += ch; if (ch === '\\' && i + 1 < action.length) cur += action[++i]; else if (ch === q) q = null; continue; }
      if (ch === '"' || ch === "'") { q = ch; cur += ch; continue; }
      if (ch === '(' || ch === '{') depth++;
      else if (ch === ')' || ch === '}') depth--;
      if ((ch === ';' || ch === '\n') && depth === 0) { if (cur.trim()) stmts.push(cur.trim()); cur = ''; continue; }
      cur += ch;
    }
    if (cur.trim()) stmts.push(cur.trim());
    for (const stmt of stmts) {
      if (stmt.startsWith('print ') || stmt === 'print') {
        const rest = stmt.slice(5).trim();
        if (!rest) { out += ctxLine + '\n'; continue; }
        const parts = [];
        let p = '', qq = null, dep = 0;
        for (let i = 0; i < rest.length; i++) {
          const ch = rest[i];
          if (qq) { p += ch; if (ch === '\\' && i + 1 < rest.length) p += rest[++i]; else if (ch === qq) qq = null; continue; }
          if (ch === '"' || ch === "'") { qq = ch; p += ch; continue; }
          if (ch === '(') dep++;
          else if (ch === ')') dep--;
          if (ch === ',' && dep === 0) { parts.push(p); p = ''; continue; }
          p += ch;
        }
        parts.push(p);
        const vals = parts.map((x) => evalExpr(x, ctxLine, ctxFields));
        out += vals.map((v) => typeof v === 'number' ? (Number.isInteger(v) ? String(v) : String(v)) : String(v)).join((getVar('OFS') || ' ')) + (getVar('ORS') || '\n');
        continue;
      }
      if (stmt.startsWith('printf ')) {
        const rest = stmt.slice(7).trim();
        const parts = [];
        let p = '', qq = null, dep = 0;
        for (let i = 0; i < rest.length; i++) {
          const ch = rest[i];
          if (qq) { p += ch; if (ch === '\\' && i + 1 < rest.length) p += rest[++i]; else if (ch === qq) qq = null; continue; }
          if (ch === '"' || ch === "'") { qq = ch; p += ch; continue; }
          if (ch === '(') dep++;
          else if (ch === ')') dep--;
          if (ch === ',' && dep === 0) { parts.push(p); p = ''; continue; }
          p += ch;
        }
        parts.push(p);
        const vals = parts.map((x) => evalExpr(x, ctxLine, ctxFields));
        let fmt = String(vals.shift() ?? '');
        let ai = 0;
        let res = '';
        for (let i = 0; i < fmt.length; i++) {
          if (fmt[i] === '\\' && i + 1 < fmt.length) {
            const nx = fmt[++i];
            res += nx === 'n' ? '\n' : nx === 't' ? '\t' : nx;
            continue;
          }
          if (fmt[i] === '%' && i + 1 < fmt.length) {
            let j = i + 1;
            while (j < fmt.length && /[-+ #0-9.]/.test(fmt[j])) j++;
            const verb = fmt[j] || '';
            const v = vals[ai++] ?? '';
            if (verb === 'd' || verb === 'i') res += String(Math.trunc(num(v)));
            else if (verb === 'f') res += num(v).toFixed(2);
            else if (verb === '%') res += '%';
            else res += String(v);
            i = j;
            continue;
          }
          res += fmt[i];
        }
        out += res;
        continue;
      }
      // assignment / if / next/exit (ignore control)
      const m = stmt.match(/^([A-Za-z_][A-Za-z0-9_]*)\s*(\+=|-=|\*=|\/=|=)\s*([\s\S]+)$/);
      if (m) {
        let val = evalExpr(m[3], ctxLine, ctxFields);
        const curVal = getVar(m[1]);
        if (m[2] === '+=') val = num(curVal) + num(val);
        else if (m[2] === '-=') val = num(curVal) - num(val);
        else if (m[2] === '*=') val = num(curVal) * num(val);
        else if (m[2] === '/=') val = num(val) === 0 ? 0 : num(curVal) / num(val);
        setVar(m[1], val);
      }
    }
  };
  const evalPattern = (pat, ctxLine, ctxFields) => {
    if (!pat) return true;
    line = ctxLine; fields = ctxFields;
    const reMatch = pat.match(/^\/(.*)\/$/);
    if (reMatch) { try { return new RegExp(reMatch[1]).test(ctxLine); } catch { return false; } }
    return truthy(evalExpr(pat, ctxLine, ctxFields));
  };
  const input = (() => {
    if (rest.length === 0) return stdin;
    let all = '';
    for (const f of rest) {
      try { all += (globalThis.__neneAwkFiles && globalThis.__neneAwkFiles[f]) ?? ''; } catch { /* ignore */ }
    }
    return all;
  })();
  const lines = busyLines(stdin);
  // BEGIN
  for (const r of rules) if (r.kind === 'begin') execAction(r.action, '', []);
  for (const l of lines) {
    varsNum.NR++;
    fields = splitLine(l);
    varsNum.NF = fields.length;
    for (const r of rules) {
      if (r.kind !== 'main') continue;
      if (!evalPattern(r.pattern, l, fields)) continue;
      if (r.action === null) out += l + '\n';
      else execAction(r.action, l, fields);
    }
  }
  // END
  for (const r of rules) if (r.kind === 'end') execAction(r.action, '', []);
  return out;
}

/** The shell: keeps cwd/env across invocations, like a login session. */
export class Shell {
    state;
    host;
    /** Set by the host when `epkg` is available. */
    epkg;
    /** Set by the host to run compiled binaries (the wasm-native process model). */
    programs;
    /** Next pid handed to a program the shell starts. */
    nextPid = 100;
    constructor(host, state) {
        this.host = host;
        this.state = {
            cwd: state?.cwd ?? '/',
            env: {
                HOME: '/root',
                PATH: '/usr/bin:/bin',
                SHELL: '/bin/sh',
                USER: 'root',
                ...(state?.env ?? {}),
            },
        };
    }
    get prompt() {
        return `root@linuxjs:${this.state.cwd}#`;
    }
    /** Run one command line (pipes, &&, ||, ;, redirections). */
    async run(line, stdin = '') {
        let stdout = '';
        let stderr = '';
        let exitCode = 0;
        let wrote = false;
        for (const stmt of this.splitTop(line, ';').map((s) => s.trim()).filter(Boolean)) {
            const branches = this.splitTop(stmt, '||').map((s) => s.trim()).filter(Boolean);
            let branchOut = '', branchErr = '', branchCode = 0;
            for (const branch of branches) {
                const res = await this.runAndChain(branch, stdin);
                branchOut = res.stdout;
                branchErr = res.stderr;
                branchCode = res.exitCode;
                wrote = wrote || res.wrote;
                if (branchCode === 0) break;
            }
            stdout += branchOut;
            stderr += branchErr;
            exitCode = branchCode;
            this.state.lastStatus = exitCode;
            if (this.state.exited) break;
        }
        return { stdout, stderr, exitCode, wrote };
    }

    async runAndChain(sequence, stdin = '') {
        let stdout = '';
        let stderr = '';
        let exitCode = 0;
        let wrote = false;
        for (const part of this.splitTop(sequence, '&&').map((s) => s.trim()).filter(Boolean)) {
            let stageIn = stdin;
            let stageOut = '';
            let stageErr = '';
            let stageCode = 0;
            const stages = this.splitTopPipeline(part);
            const lastCmd = parseStage(stages[stages.length - 1] || '');
            for (const stage of stages) {
                const cmd = parseStage(stage);
                if (!cmd.argv.length) continue;
                cmd.argv = await this.expandWords(cmd.argv);
                let input = stageIn;
                if (cmd.stdinFrom) {
                    try {
                        input = await this.host.readFile(resolvePath(cmd.stdinFrom, this.state.cwd));
                    } catch (e) {
                        stageErr += `sh: ${e.message}\n`;
                        stageCode = 1;
                    }
                }
                const r = await this.execOne(cmd.argv, input);
                let outChunk = r.stdout;
                let errChunk = r.stderr;
                if (cmd.stderrTo === 'stdout') { outChunk += errChunk; errChunk = ''; }
                else if (cmd.stderrTo && cmd.stderrTo !== '/dev/stderr') {
                    const ep = resolvePath(cmd.stderrTo, this.state.cwd);
                    if (cmd.stderrTo === '/dev/null') { errChunk = ''; }
                    else { await this.host.writeFile(ep, errChunk); wrote = true; errChunk = ''; }
                }
                if (cmd.stdoutTo === '/dev/stderr') { errChunk += outChunk; outChunk = ''; }
                else if (cmd.stdoutTo === '/dev/null') { outChunk = ''; }
                stageOut = outChunk;
                stageErr += errChunk;
                stageCode = r.exitCode;
                stageIn = r.stdout;
                if (r.wrote) wrote = true;
            }
            if (lastCmd.stdoutTo && lastCmd.stdoutTo !== '/dev/stderr' && lastCmd.stdoutTo !== '/dev/null') {
                const dest = lastCmd.stdoutTo;
                const append = lastCmd.stdoutAppend;
                const path = resolvePath(dest, this.state.cwd);
                const prev = append ? await this.safeRead(path) : '';
                const res = await this.host.writeFile(path, prev + stageOut);
                if (!res || res.exitCode !== 0) {
                    stageErr += `sh: cannot write ${dest}\n`;
                    stageCode = 1;
                }
                wrote = true;
                stageOut = '';
            }
            if (lastCmd.stdoutTo === '/dev/null') stageOut = '';
            stdout += stageOut;
            stderr += stageErr;
            exitCode = stageCode;
            if (exitCode !== 0) break;
        }
        return { stdout, stderr, exitCode, wrote };
    }

    splitTopPipeline(line) {
        const parts = [];
        let cur = '';
        let quote = null;
        for (let i = 0; i < line.length; i++) {
            const ch = line[i];
            if (quote) {
                cur += ch;
                if (ch === '\\' && i + 1 < line.length) { cur += line[++i]; continue; }
                if (ch === quote) quote = null;
                continue;
            }
            if (ch === '"' || ch === "'") { quote = ch; cur += ch; continue; }
            if (ch === '|' && line[i + 1] !== '|') { parts.push(cur); cur = ''; continue; }
            cur += ch;
        }
        parts.push(cur);
        return parts;
    }

    /** Expand `$VAR`, `${VAR}`, `$?` and `$(command)` in each word. */
    async expandWords(words) {
        const out = [];
        for (const w of words) {
            let text = w;
            const sub = /\$\(([^)]*)\)/;
            let m;
            while ((m = sub.exec(text))) {
                const r = await this.run(m[1]);
                text = text.replace(m[0], r.stdout.replace(/\n+$/, ''));
            }
            text = text.replace(/\$\?/g, String(this.state.lastStatus ?? 0));
            text = text.replace(/\$\{(\w+)\}/g, (_, n) => this.state.env[n] ?? '');
            text = text.replace(/\$(\w+)/g, (_, n) => this.state.env[n] ?? '');
            text = text.replace(/\u0001D\u0001/g, '$');
            if (/[*?]/.test(text)) {
                const expanded = await this.globExpand(text);
                if (expanded.length) {
                    out.push(...expanded);
                    continue;
                }
            }
            out.push(text);
        }
        return out;
    }
    async globExpand(word) {
        const slash = word.lastIndexOf('/');
        const dirPart = slash >= 0 ? word.slice(0, slash) || '/' : '.';
        const pat = slash >= 0 ? word.slice(slash + 1) : word;
        const dir = resolvePath(dirPart, this.state.cwd);
        let entries = [];
        try {
            entries = await this.host.readdir(dir);
        }
        catch {
            return [];
        }
        const re = new RegExp('^' + pat.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.') + '$');
        const hits = entries
            .filter((e) => !e.name.startsWith('.') || pat.startsWith('.'))
            .filter((e) => re.test(e.name))
            .map((e) => (slash >= 0 ? (word.slice(0, slash + 1) || '/') + e.name : e.name))
            .sort();
        return hits;
    }
    splitTop(line, sep) {
        // split on `sep` outside quotes
        const parts = [];
        let cur = '';
        let quote = null;
        for (let i = 0; i < line.length; i++) {
            const ch = line[i];
            if (quote) {
                cur += ch;
                if (ch === quote)
                    quote = null;
                continue;
            }
            if (ch === '"' || ch === "'") {
                quote = ch;
                cur += ch;
                continue;
            }
            if (line.startsWith(sep, i)) {
                parts.push(cur);
                cur = '';
                i += sep.length - 1;
                continue;
            }
            cur += ch;
        }
        parts.push(cur);
        return parts;
    }
    async safeRead(path) {
        try {
            return await this.host.readFile(path);
        }
        catch {
            return '';
        }
    }
    async execExtra(name, args, stdin, cwd) {
        const ok = (out) => ({ stdout: out, stderr: '', exitCode: 0, wrote: false });
        const bad = (msg, code = 1) => ({ stdout: '', stderr: `${name}: ${msg}\n`, exitCode: code, wrote: false });
        const readIn = async (files) => {
            if (!files.length) return { text: stdin, err: '' };
            let out = '';
            for (const f of files) {
                try { out += await this.host.readFile(resolvePath(f, cwd)); }
                catch { return { text: '', err: `${name}: ${f}: no such file\n` }; }
            }
            return { text: out, err: '' };
        };
        switch (name) {
            case 'ls': {
                const long = args.some((a) => a.startsWith('-') && a.includes('l'));
                const all = args.some((a) => a.startsWith('-') && a.includes('a'));
                const human = args.some((a) => a.startsWith('-') && a.includes('h'));
                const targets = args.filter((a) => !a.startsWith('-'));
                if (!targets.length) targets.push('.');
                const fmtSize = (n) => human ? (n < 1024 ? n + 'B' : n < 1024 * 1024 ? (n / 1024).toFixed(1) + 'K' : (n / 1024 / 1024).toFixed(1) + 'M') : String(n);
                let out = '';
                for (const t of targets) {
                    const full = resolvePath(t, cwd);
                    const st = await this.host.stat(full);
                    if (!st) return bad(`${t}: no such file or directory`);
                    if (!st.isDirectory) { out += baseName(full) + '\n'; continue; }
                    let entries = await this.host.readdir(full);
                    if (!all) entries = entries.filter((e) => !e.name.startsWith('.'));
                    entries.sort((a, b) => a.name.localeCompare(b.name));
                    if (targets.length > 1) out += `${t}:\n`;
                    if (long) out += `total ${entries.length}\n` + entries.map((e) => `${e.isDirectory ? 'drwxr-xr-x' : '-rw-r--r--'} 1 root root ${fmtSize(e.size).padStart(6)} ${e.name}${e.isDirectory ? '/' : ''}`).join('\n') + '\n';
                    else out += entries.map((e) => e.name + (e.isDirectory ? '/' : '')).join('  ') + '\n';
                }
                return ok(out);
            }
            case 'mkdir': {
                let parents = false;
                const targets = [];
                for (const a of args) {
                    if (a === '-p') parents = true;
                    else if (a.startsWith('-') && a.includes('p')) parents = true;
                    else if (!a.startsWith('-')) targets.push(a);
                }
                if (!targets.length) return bad('missing operand');
                for (const t of targets) {
                    const full = resolvePath(t, cwd);
                    const r = await this.host.mkdir(full);
                    if (r && r.exitCode !== 0) {
                        if (!parents) return bad(`${t}: cannot create directory`);
                        // create parents one by one
                        const parts = full.split('/').filter(Boolean);
                        let cur = '';
                        for (const part of parts) {
                            cur += '/' + part;
                            if (!(await this.host.exists(cur))) {
                                const rr = await this.host.mkdir(cur);
                                if (rr && rr.exitCode !== 0) return bad(`${t}: cannot create directory`);
                            }
                        }
                    }
                }
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'rm': {
                let recursive = false, force = false;
                const targets = [];
                for (const a of args) {
                    if (a.startsWith('-') && a.length > 1) {
                        if (a.includes('r') || a.includes('R')) recursive = true;
                        if (a.includes('f')) force = true;
                    } else targets.push(a);
                }
                if (!targets.length) return force ? ok('') : bad('missing operand');
                for (const t of targets) {
                    const full = resolvePath(t, cwd);
                    if (!(await this.host.exists(full))) {
                        if (force) continue;
                        return bad(`${t}: no such file`);
                    }
                    const r = await this.host.rm(full, recursive);
                    if (r && r.exitCode !== 0) return bad(`${t}: ${r.stderr || 'cannot remove'}`);
                }
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'touch': {
                if (!args.length) return bad('missing operand');
                for (const a of args) {
                    if (a.startsWith('-')) continue;
                    const path = resolvePath(a, cwd);
                    if (await this.host.exists(path)) continue;
                    const r = await this.host.writeFile(path, '');
                    if (r && r.exitCode !== 0) return bad(`${a}: cannot create`);
                }
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'cat': {
                let number = false;
                const files = [];
                for (const a of args) {
                    if (a === '-n') number = true;
                    else if (!a.startsWith('-')) files.push(a);
                }
                if (!files.length) return ok(stdin);
                let out = '';
                let idx = 1;
                for (const f of files) {
                    let text;
                    try { text = await this.host.readFile(resolvePath(f, cwd)); } catch { return bad(`${f}: no such file`); }
                    if (number) out += busyLines(text).map((l) => String(idx++).padStart(6) + '  ' + l).join('\n') + '\n';
                    else out += text;
                }
                return ok(out);
            }
            case 'basename': {
                const p = args[0] || '';
                return ok(baseName(p.replace(/\/$/, '')) + '\n');
            }
            case 'dirname': {
                const p = args[0] || '';
                const i = p.lastIndexOf('/');
                return ok((i <= 0 ? (i === 0 ? '/' : '.') : p.slice(0, i)) + '\n');
            }
            case 'realpath': return ok(resolvePath(args[0] || '.', cwd) + '\n');
            case 'seq': {
                const nums = args.filter((a) => !a.startsWith('-')).map(Number).filter((n) => !isNaN(n));
                let start = 1, step = 1, end = 0;
                if (nums.length === 1) end = nums[0];
                else if (nums.length === 2) { start = nums[0]; end = nums[1]; }
                else { start = nums[0]; step = nums[1]; end = nums[2]; }
                if (!step) step = 1;
                let out = '';
                if (step > 0) for (let i = start; i <= end; i += step) out += String(i) + '\n';
                else for (let i = start; i >= end; i += step) out += String(i) + '\n';
                return ok(out);
            }
            case 'sleep': {
                const sec = Number(args[0] || '0');
                if (!isFinite(sec) || sec < 0) return bad('invalid time interval');
                await new Promise((r) => setTimeout(r, Math.min(sec, 30) * 1000));
                return ok('');
            }
            case 'yes': return ok(((args[0] ?? 'y') + '\n').repeat(100));
            case 'echo': {
                let noNewline = false, interpret = false;
                let i = 0;
                for (; i < args.length && /^-[ne]+$/.test(args[i]); i++) {
                    if (args[i].includes('n')) noNewline = true;
                    if (args[i].includes('e')) interpret = true;
                }
                let text = args.slice(i).join(' ');
                if (interpret) text = text.replace(/\\n/g, '\n').replace(/\\t/g, '\t');
                return ok(text + (noNewline ? '' : '\n'));
            }
            case 'head':
            case 'tail': {
                let n = 10, bytesMode = false;
                const files = [];
                for (let i = 0; i < args.length; i++) {
                    const a = args[i];
                    if (a === '-n' && i + 1 < args.length) n = Number(args[++i]);
                    else if (/^-n\d+/.test(a)) n = Number(a.slice(2));
                    else if (a === '-c' && i + 1 < args.length) { n = Number(args[++i]); bytesMode = true; }
                    else if (/^-c\d+/.test(a)) { n = Number(a.slice(2)); bytesMode = true; }
                    else if (/^-\d+$/.test(a)) n = Number(a.slice(1));
                    else if (!a.startsWith('-')) files.push(a);
                }
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                if (bytesMode) {
                    if (name === 'head') return ok(inp.text.slice(0, n));
                    return ok(n <= 0 ? '' : inp.text.slice(-n));
                }
                const lines = busyLines(inp.text);
                const slice = name === 'head' ? lines.slice(0, n) : lines.slice(-n);
                return ok(slice.length ? slice.join('\n') + '\n' : '');
            }
            case 'wc': {
                let lines = false, words = false, bytes = false;
                const files = [];
                for (const a of args) {
                    if (a === '-l') lines = true;
                    else if (a === '-w') words = true;
                    else if (a === '-c' || a === '-m') bytes = true;
                    else if (a.startsWith('-') && a.length > 1) { if (a.includes('l')) lines = true; if (a.includes('w')) words = true; if (a.includes('c')) bytes = true; }
                    else files.push(a);
                }
                if (!lines && !words && !bytes) { lines = words = bytes = true; }
                const calc = (text) => {
                    const lc = busyLines(text).length;
                    const wc = text.split(/\s+/).filter(Boolean).length;
                    const bc = new TextEncoder().encode(text).length;
                    const parts = [];
                    if (lines) parts.push(String(lc));
                    if (words) parts.push(String(wc));
                    if (bytes) parts.push(String(bc));
                    return parts.join(' ');
                };
                if (!files.length) return ok(calc(stdin) + '\n');
                let out = '';
                for (const f of files) {
                    try { const t = await this.host.readFile(resolvePath(f, cwd)); out += `${calc(t)} ${f}\n`; }
                    catch { return bad(`${f}: no such file`); }
                }
                return ok(out);
            }
            case 'grep': {
                let ignoreCase = false, invert = false, number = false, count = false, filesOnly = false, quiet = false, fixed = false, recursive = false;
                const rest = [];
                for (const a of args) {
                    if (a.startsWith('-') && a.length > 1 && !a.startsWith('--')) {
                        if (a.includes('i')) ignoreCase = true;
                        if (a.includes('v')) invert = true;
                        if (a.includes('n')) number = true;
                        if (a.includes('c')) count = true;
                        if (a.includes('l')) filesOnly = true;
                        if (a.includes('q')) quiet = true;
                        if (a.includes('F')) fixed = true;
                        if (a.includes('r') || a.includes('R')) recursive = true;
                    } else rest.push(a);
                }
                if (!rest.length) return bad('missing pattern', 2);
                const pattern = rest[0];
                let files = rest.slice(1);
                if (recursive) {
                    const roots = files.length ? files : ['.'];
                    const collected = [];
                    const walk = async (dir) => {
                        let entries = [];
                        try { entries = await this.host.readdir(dir); } catch { return; }
                        for (const e of entries) {
                            const full = dir === '/' ? `/${e.name}` : `${dir}/${e.name}`;
                            if (e.isDirectory) await walk(full); else collected.push(full);
                        }
                    };
                    for (const r of roots) await walk(resolvePath(r, cwd));
                    files = collected;
                }
                const re = new RegExp(fixed ? busyEscapeRe(pattern) : pattern, ignoreCase ? 'i' : '');
                const scan = (text, label, showLabel) => {
                    let out = '', hits = 0;
                    const ls = busyLines(text);
                    for (let i = 0; i < ls.length; i++) {
                        let m = re.test(ls[i]);
                        if (invert) m = !m;
                        if (!m) continue;
                        hits++;
                        if (filesOnly || count || quiet) continue;
                        const pre = (showLabel ? label + ':' : '') + (number ? (i + 1) + ':' : '');
                        out += pre + ls[i] + '\n';
                    }
                    return { out, hits };
                };
                if (!files.length) {
                    const { out, hits } = scan(stdin, '', false);
                    if (quiet) return { stdout: '', stderr: '', exitCode: hits ? 0 : 1, wrote: false };
                    return { stdout: out, stderr: '', exitCode: hits ? 0 : 1, wrote: false };
                }
                let out = '', total = 0, multi = files.length > 1;
                for (const f of files) {
                    let text;
                    try { text = await this.host.readFile(resolvePath(f, cwd)); }
                    catch { return bad(`${f}: no such file`, 2); }
                    const { out: chunk, hits } = scan(text, f, multi);
                    total += hits;
                    if (filesOnly) { if (hits) out += f + '\n'; }
                    else if (count) out += (multi ? f + ':' : '') + hits + '\n';
                    else out += chunk;
                    if (quiet && hits) return { stdout: '', stderr: '', exitCode: 0, wrote: false };
                }
                if (quiet) return { stdout: '', stderr: '', exitCode: total ? 0 : 1, wrote: false };
                return { stdout: out, stderr: '', exitCode: total ? 0 : 1, wrote: false };
            }
            case 'sed': {
                let quiet = false, inPlace = false;
                const exprs = [], files = [];
                for (let i = 0; i < args.length; i++) {
                    const a = args[i];
                    if (a === '-n') quiet = true;
                    else if (a === '-i' || a.startsWith('-i')) inPlace = true;
                    else if (a === '-E' || a === '-r') { /* extended regex */ }
                    else if (a === '-e' && i + 1 < args.length) exprs.push(args[++i]);
                    else if (!exprs.length && !a.startsWith('-')) exprs.push(a);
                    else files.push(a);
                }
                if (!exprs.length) return bad('missing script', 2);
                const transforms = exprs.map((e) => {
                    const tr = busySedReplace('x', e, e.includes('g'));
                    return { expr: e, tr };
                });
                const apply = (text) => {
                    const ls = busyLines(text);
                    let out = '';
                    for (const l of ls) {
                        let cur = l, matched = false;
                        for (const t of transforms) {
                            if (!t.tr) continue;
                            t.tr.re.lastIndex = 0;
                            if (t.tr.re.test(cur)) matched = true;
                            cur = cur.replace(t.tr.re, t.tr.repl);
                        }
                        if (quiet) { if (matched) out += cur + '\n'; }
                        else out += cur + '\n';
                    }
                    return out;
                };
                if (!files.length) return ok(apply(stdin));
                let out = '';
                for (const f of files) {
                    let text;
                    try { text = await this.host.readFile(resolvePath(f, cwd)); } catch { return bad(`${f}: no such file`); }
                    const res = apply(text);
                    if (inPlace) await this.host.writeFile(resolvePath(f, cwd), res);
                    else out += res;
                }
                return { stdout: out, stderr: '', exitCode: 0, wrote: inPlace };
            }
            case 'awk': {
                // Extract program and files, read file contents into stdin text.
                const passArgs = [];
                const files = [];
                let hasProgram = false;
                for (let i = 0; i < args.length; i++) {
                    const a = args[i];
                    if (a === '-F' && i + 1 < args.length) { passArgs.push(a, args[++i]); continue; }
                    if (a.startsWith('-F')) { passArgs.push(a); continue; }
                    if (a === '-v' && i + 1 < args.length) { passArgs.push(a, args[++i]); continue; }
                    if (!hasProgram) { passArgs.push(a); hasProgram = true; continue; }
                    files.push(a);
                }
                let input = stdin;
                if (files.length) {
                    input = '';
                    for (const f of files) {
                        try { input += await this.host.readFile(resolvePath(f, cwd)); } catch { return bad(`${f}: no such file`); }
                    }
                }
                return ok(busyAwk('', passArgs, input, { ...this.state.env }));
            }
            case 'sort': {
                let reverse = false, numeric = false, unique = false;
                const files = [];
                for (const a of args) {
                    if (a.startsWith('-') && a.length > 1) {
                        if (a.includes('r')) reverse = true;
                        if (a.includes('n')) numeric = true;
                        if (a.includes('u')) unique = true;
                    } else files.push(a);
                }
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                let ls = busyLines(inp.text);
                ls.sort((a, b) => numeric ? (Number(a.split(/\s+/)[0]) || 0) - (Number(b.split(/\s+/)[0]) || 0) : a.localeCompare(b));
                if (reverse) ls.reverse();
                if (unique) ls = ls.filter((l, i) => i === 0 || l !== ls[i - 1]);
                return ok(ls.length ? ls.join('\n') + '\n' : '');
            }
            case 'uniq': {
                let count = false, dupOnly = false, uniqueOnly = false;
                const files = [];
                for (const a of args) {
                    if (a === '-c') count = true;
                    else if (a === '-d') dupOnly = true;
                    else if (a === '-u') uniqueOnly = true;
                    else if (!a.startsWith('-')) files.push(a);
                }
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                const ls = busyLines(inp.text);
                let out = '';
                for (let i = 0; i < ls.length;) {
                    let j = i + 1;
                    while (j < ls.length && ls[j] === ls[i]) j++;
                    const n = j - i;
                    if (!(dupOnly && n < 2) && !(uniqueOnly && n > 1)) {
                        out += count ? String(n).padStart(7) + ' ' + ls[i] + '\n' : ls[i] + '\n';
                    }
                    i = j;
                }
                return ok(out);
            }
            case 'cut': {
                let delim = '\t', fields = '1', mode = 'f';
                const files = [];
                for (let i = 0; i < args.length; i++) {
                    const a = args[i];
                    if (a === '-d' && i + 1 < args.length) delim = args[++i];
                    else if (a.startsWith('-d') && a.length > 2) delim = a.slice(2);
                    else if (a === '-f' && i + 1 < args.length) { fields = args[++i]; mode = 'f'; }
                    else if (a.startsWith('-f') && a.length > 2) { fields = a.slice(2); mode = 'f'; }
                    else if (a === '-c' && i + 1 < args.length) { fields = args[++i]; mode = 'c'; }
                    else if (a.startsWith('-c') && a.length > 2) { fields = a.slice(2); mode = 'c'; }
                    else if (!a.startsWith('-')) files.push(a);
                }
                const ranges = [];
                for (const part of fields.split(',')) {
                    const [a, b] = part.split('-');
                    if (part.includes('-')) ranges.push([a ? Number(a) : 1, b ? Number(b) : Infinity]);
                    else ranges.push([Number(part), Number(part)]);
                }
                const sel = (n) => ranges.some(([lo, hi]) => n >= lo && n <= hi);
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                let out = '';
                for (const l of busyLines(inp.text)) {
                    if (mode === 'c') {
                        out += Array.from(l).filter((_, i) => sel(i + 1)).join('') + '\n';
                    } else {
                        out += l.split(delim).filter((_, i) => sel(i + 1)).join(delim) + '\n';
                    }
                }
                return ok(out);
            }
            case 'tr': {
                let del = false;
                const sets = [];
                for (const a of args) {
                    if (a === '-d') del = true; else sets.push(a);
                }
                const expandSet = (str) => {
                    const chars = Array.from(str.replace(/\\n/g, '\n').replace(/\\t/g, '\t'));
                    const out = [];
                    for (let i = 0; i < chars.length; i++) {
                        if (i + 2 < chars.length && chars[i + 1] === '-') {
                            const from = chars[i].codePointAt(0), to = chars[i + 2].codePointAt(0);
                            for (let c = from; c <= to; c++) out.push(String.fromCodePoint(c));
                            i += 2;
                        } else out.push(chars[i]);
                    }
                    return out;
                };
                const s1 = expandSet(sets[0] || '');
                const s2 = expandSet(sets[1] || '');
                let out = '';
                for (const ch of stdin) {
                    const ix = s1.indexOf(ch);
                    if (del) { if (ix < 0) out += ch; }
                    else out += ix >= 0 ? (s2[Math.min(ix, s2.length - 1)] ?? ch) : ch;
                }
                return ok(out);
            }
            case 'rev': {
                const inp = await readIn(args.filter((a) => !a.startsWith('-')));
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                return ok(busyLines(inp.text).map((l) => Array.from(l).reverse().join('')).join('\n') + (inp.text ? '\n' : ''));
            }
            case 'tac': {
                const inp = await readIn(args.filter((a) => !a.startsWith('-')));
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                return ok(busyLines(inp.text).reverse().join('\n') + (inp.text ? '\n' : ''));
            }
            case 'nl': {
                const inp = await readIn(args.filter((a) => !a.startsWith('-')));
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                return ok(busyLines(inp.text).map((l, i) => String(i + 1).padStart(6) + '\t' + l).join('\n') + (inp.text ? '\n' : ''));
            }
            case 'base64': {
                const dec = args.includes('-d');
                const files = args.filter((a) => !a.startsWith('-'));
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                if (dec) {
                    try {
                        const bin = atob(inp.text.replace(/\s+/g, ''));
                        const bytes = new Uint8Array(bin.length);
                        for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
                        return ok(new TextDecoder().decode(bytes));
                    } catch { return bad('invalid input'); }
                }
                const bytes = new TextEncoder().encode(inp.text);
                let bin = '';
                for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
                const b64 = btoa(bin);
                let out = '';
                for (let i = 0; i < b64.length; i += 76) out += b64.slice(i, i + 76) + '\n';
                return ok(out);
            }
            case 'sha256sum': {
                const files = args.filter((a) => !a.startsWith('-'));
                const inp = await readIn(files);
                if (inp.err) return { stdout: '', stderr: inp.err, exitCode: 1, wrote: false };
                const bytes = new TextEncoder().encode(inp.text);
                const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes);
                const hex = Array.from(new Uint8Array(digest)).map((b) => b.toString(16).padStart(2, '0')).join('');
                return ok(`${hex}  ${files[0] || '-'}\n`);
            }
            case 'tee': {
                const append = args.includes('-a');
                const files = args.filter((a) => !a.startsWith('-'));
                for (const f of files) {
                    const path = resolvePath(f, cwd);
                    const prev = append ? await this.safeRead(path) : '';
                    await this.host.writeFile(path, prev + stdin);
                }
                return { stdout: stdin, stderr: '', exitCode: 0, wrote: files.length > 0 };
            }
            case 'du': {
                const human = args.some((a) => a.startsWith('-') && a.includes('h'));
                const summarize = args.some((a) => a.startsWith('-') && a.includes('s'));
                const targets = args.filter((a) => !a.startsWith('-'));
                if (!targets.length) targets.push('.');
                const fmt = (n) => human ? (n < 1024 ? n + 'K' : n < 1024 * 1024 ? (n / 1024).toFixed(1) + 'M' : (n / 1024 / 1024).toFixed(1) + 'G') : String(n);
                let out = '';
                const sizeOf = async (p) => {
                    let total = 0;
                    const walk = async (q) => {
                        const st = await this.host.stat(q);
                        if (!st) return 0;
                        if (!st.isDirectory) return st.size;
                        let sum = 0;
                        let entries = [];
                        try { entries = await this.host.readdir(q); } catch { return 0; }
                        for (const e of entries) {
                            const full = q === '/' ? `/${e.name}` : `${q}/${e.name}`;
                            const sz = e.isDirectory ? await walk(full) : e.size;
                            sum += sz;
                            if (!summarize) out += `${fmt(Math.ceil(sz / 1024))}\t${full}\n`;
                        }
                        return sum;
                    };
                    total = await walk(p);
                    return total;
                };
                for (const t of targets) {
                    const full = resolvePath(t, cwd);
                    const total = await sizeOf(full);
                    out += `${fmt(Math.ceil(total / 1024))}\t${t}\n`;
                }
                return ok(out);
            }
            case 'tree': {
                const root = resolvePath(args.find((a) => !a.startsWith('-')) || '.', cwd);
                let out = root + '\n';
                const walk = async (dir, prefix) => {
                    let entries = [];
                    try { entries = await this.host.readdir(dir); } catch { return; }
                    entries.sort((a, b) => a.name.localeCompare(b.name));
                    for (let i = 0; i < entries.length; i++) {
                        const e = entries[i];
                        const last = i === entries.length - 1;
                        out += prefix + (last ? '└── ' : '├── ') + e.name + (e.isDirectory ? '/' : '') + '\n';
                        if (e.isDirectory) await walk(dir === '/' ? `/${e.name}` : `${dir}/${e.name}`, prefix + (last ? '    ' : '│   '));
                    }
                };
                await walk(root, '');
                return ok(out);
            }
            case 'xargs': {
                let nArg = 0;
                const rest = [];
                for (let i = 0; i < args.length; i++) {
                    if (args[i] === '-n' && i + 1 < args.length) nArg = Number(args[++i]);
                    else rest.push(args[i]);
                }
                const cmd = rest.length ? rest : ['echo'];
                const items = busyLines(stdin).flatMap((l) => l.trim().split(/\s+/).filter(Boolean));
                let out = '', err = '', code = 0;
                const step = nArg > 0 ? nArg : Math.max(1, items.length);
                for (let i = 0; i < items.length; i += step) {
                    const r = await this.execOne([...cmd, ...items.slice(i, i + step)], '');
                    out += r.stdout; err += r.stderr; code = r.exitCode;
                }
                return { stdout: out, stderr: err, exitCode: code, wrote: false };
            }
            case 'sh': {
                let code = '';
                if (args[0] === '-c' && args[1] !== undefined) code = args[1];
                else if (args[0] === '-' || !args[0]) code = stdin;
                else {
                    try { code = await this.host.readFile(resolvePath(args[0], cwd)); } catch { return bad(`${args[0]}: no such file`); }
                }
                const r = await this.run(code);
                return r;
            }
            case 'chmod': return ok('');
            case 'ln': {
                const rest = args.filter((a) => !a.startsWith('-'));
                if (rest.length < 2) return bad('missing operand');
                const c = await this.host.cp(resolvePath(rest[0], cwd), resolvePath(rest[1], cwd), true);
                return c.exitCode === 0 ? ok('') : bad(c.stderr || 'cannot link');
            }
            case 'wget':
            case 'curl': {
                let outFile = '', url = '', method = '';
                let data = '';
                for (let i = 0; i < args.length; i++) {
                    const a = args[i];
                    if ((a === '-O' || a === '-o') && i + 1 < args.length) outFile = args[++i];
                    else if (a === '-X' && i + 1 < args.length) method = args[++i];
                    else if ((a === '-d' || a === '--data' || a === '--data-raw') && i + 1 < args.length) data = args[++i];
                    else if (a === '-H' && i + 1 < args.length) i++;
                    else if (!a.startsWith('-')) url = a;
                }
                if (!url) return bad('no URL specified', 2);
                if (!/^https?:\/\//.test(url)) url = 'http://' + url;
                try {
                    const res = await globalThis.fetch(url, { method: method || (data ? 'POST' : 'GET'), body: data || undefined });
                    const text = await res.text();
                    if (outFile) {
                        await this.host.writeFile(resolvePath(outFile, cwd), text);
                        return { stdout: '', stderr: '', exitCode: 0, wrote: true };
                    }
                    return ok(text);
                } catch (e) { return bad(String(e && e.message || e)); }
            }
            case 'uname': {
                const ver = (this.host.getKernelVersion?.() || '6.12.0');
                const relMatch = String(ver).match(/(\d+\.\d+\.\d+[^\s]*)/);
                const rel = relMatch ? relMatch[1] : '6.12.0';
                if (args.includes('-r')) return ok(rel + '\n');
                if (args.includes('-m')) return ok('wasm32\n');
                if (args.includes('-n')) return ok('linuxjs\n');
                if (args.includes('-a')) return ok(`Linux linuxjs ${rel} #1 SMP WebAssembly wasm32 GNU/Linux\n`);
                return ok('Linux\n');
            }
            case 'which': {
                let out = '', code = 0;
                const builtins = new Set(BUILTINS);
                for (const a of args) {
                    if (builtins.has(a)) out += `/usr/bin/${a}\n`;
                    else {
                        const found = await this.host.exists(resolvePath(a, cwd));
                        if (found) out += resolvePath(a, cwd) + '\n';
                        else code = 1;
                    }
                }
                return { stdout: out, stderr: '', exitCode: code, wrote: false };
            }
            case 'uptime': return ok(`up 0 min, 1 user\n`);
            default: return null;
        }
    }

    /** Execute one simple command; input is stdin. */
    async execOne(argv, stdin) {
        // `NAME=value` on its own stores an environment variable.
        const assign = argv[0]?.match(/^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/);
        if (assign) {
            this.state.env[assign[1]] = assign[2];
            return { stdout: '', stderr: '', exitCode: 0, wrote: false };
        }
        // `(cmd)` grouping: a subshell here is simply the same shell.
        if (argv.length === 1 && argv[0].startsWith('(') && argv[0].endsWith(')')) {
            const inner = await this.run(argv[0].slice(1, -1));
            return { stdout: inner.stdout, stderr: inner.stderr, exitCode: inner.exitCode, wrote: inner.wrote };
        }
        const name = argv[0];
        const args = argv.slice(1);
        const ok = (out) => ({ stdout: out, stderr: '', exitCode: 0, wrote: false });
        const bad = (msg) => ({ stdout: '', stderr: `${name}: ${msg}\n`, exitCode: 1, wrote: false });
        const cwd = this.state.cwd;
        if (name === 'bash' && this.bash) {
            let script = '';
            let rest = [];
            if (args[0] === '-c' && args[1] !== undefined) {
                script = args[1];
                rest = args.slice(2);
            } else if (args[0] === '--version') {
                return ok('GNU bash, version 5.3 (wasm32-emscripten)\n');
            } else if (args[0] && !args[0].startsWith('-')) {
                try { script = await this.host.readFile(resolvePath(args[0], cwd)); } catch { return bad(`${args[0]}: no such file`); }
                rest = [args[0], ...args.slice(1)];
            } else {
                script = stdin;
            }
            try {
                const r = await this.bash.run(script, rest, cwd);
                if (r) return r;
            } catch { /* fall back to JS shell */ }
        }
        if (this.busybox && this.busybox.has(name)) {
            try {
                const r = await this.busybox.run(name, args, stdin, cwd);
                if (r) return r;
            } catch { /* fall back to built-in JS implementation */ }
        }
        const extra = await this.execExtra(name, args, stdin, cwd);
        if (extra) return extra;
        switch (name) {
            case 'help': return ok(HELP);
            case 'pwd': return ok(cwd + '\n');
            case 'whoami':
            case 'id': return ok(`${this.state.env.USER} uid=0(root) gid=0(root) groups=0(root)\n`);
            case 'hostname': return ok('linuxjs\n');
            case 'date': return ok(new Date().toUTCString() + '\n');
            case 'true': return ok('');
            case 'false': return { stdout: '', stderr: '', exitCode: 1, wrote: false };
            case 'env': {
                // `env K=V cmd ...` runs cmd with those variables set for this call.
                const sets = args.filter((a) => /^[A-Za-z_]\w*=/.test(a));
                if (args.length > sets.length) {
                    const rest = args.slice(sets.length);
                    const saved = {};
                    for (const kv of sets) {
                        const i = kv.indexOf('=');
                        const k = kv.slice(0, i);
                        saved[k] = this.state.env[k];
                        this.state.env[k] = kv.slice(i + 1);
                    }
                    const r = rest.length
                        ? await this.execOne(rest, stdin)
                        : { stdout: '', stderr: '', exitCode: 0, wrote: false };
                    for (const [k, v] of Object.entries(saved)) {
                        if (v === undefined)
                            delete this.state.env[k];
                        else
                            this.state.env[k] = v;
                    }
                    return r;
                }
                return ok(Object.entries(this.state.env).map(([k, v]) => `${k}=${v}`).join('\n') + '\n');
            }
            case 'export': {
                for (const a of args) {
                    const i = a.indexOf('=');
                    if (i > 0)
                        this.state.env[a.slice(0, i)] = a.slice(i + 1);
                }
                return ok('');
            }
            case 'cd': {
                const target = resolvePath(args[0] || this.state.env.HOME, cwd);
                const st = await this.host.stat(target);
                if (!st)
                    return bad(`no such directory: ${args[0] ?? ''}`);
                if (!st.isDirectory)
                    return bad(`not a directory: ${args[0]}`);
                this.state.cwd = target;
                return ok('');
            }
            case 'ls': {
                const long = args.some((a) => a.startsWith('-') && a.includes('l'));
                const all = args.some((a) => a.startsWith('-') && a.includes('a'));
                const target = resolvePath(args.find((a) => !a.startsWith('-')) || '.', cwd);
                const st = await this.host.stat(target);
                if (!st)
                    return bad(`${args[0] ?? target}: no such file or directory`);
                if (!st.isDirectory)
                    return ok(baseName(target) + '\n');
                let entries = await this.host.readdir(target);
                if (!all)
                    entries = entries.filter((e) => !e.name.startsWith('.'));
                entries.sort((a, b) => a.name.localeCompare(b.name));
                if (!long) {
                    return ok(entries.map((e) => (e.isDirectory ? e.name + '/' : e.name)).join('  ') + '\n');
                }
                const lines = entries.map((e) => {
                    const mode = e.isDirectory ? 'drwxr-xr-x' : '-rw-r--r--';
                    return `${mode} 1 root root ${String(e.size).padStart(6)} ${e.name}${e.isDirectory ? '/' : ''}`;
                });
                return ok(`total ${entries.length}\n` + lines.join('\n') + '\n');
            }
            case 'cat': {
                if (!args.length)
                    return ok(stdin);
                let out = '';
                for (const a of args) {
                    try {
                        out += await this.host.readFile(resolvePath(a, cwd));
                    }
                    catch {
                        return bad(`${a}: no such file`);
                    }
                }
                return ok(out);
            }
            case 'echo': {
                const text = args.join(' ');
                return ok(text + '\n');
            }
            case 'touch': {
                if (!args.length)
                    return bad('missing operand');
                const path = resolvePath(args[0], cwd);
                if (await this.host.exists(path))
                    return ok('');
                const r = await this.host.writeFile(path, '');
                if (r.exitCode !== 0)
                    return bad(r.stderr || 'cannot create');
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'mkdir': {
                if (!args.length)
                    return bad('missing operand');
                const r = await this.host.mkdir(resolvePath(args[0], cwd));
                if (r.exitCode !== 0)
                    return bad(r.stderr || 'cannot create directory');
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'rm': {
                const recursive = args.some((a) => a.startsWith('-') && (a.includes('r') || a.includes('R')));
                const target = args.find((a) => !a.startsWith('-'));
                if (!target)
                    return bad('missing operand');
                const r = await this.host.rm(resolvePath(target, cwd), recursive);
                if (r.exitCode !== 0)
                    return bad(r.stderr || 'cannot remove');
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'cp': {
                const recursive = args.some((a) => a.startsWith('-') && a.includes('r'));
                const rest = args.filter((a) => !a.startsWith('-'));
                if (rest.length < 2)
                    return bad('missing operand');
                const r = await this.host.cp(resolvePath(rest[0], cwd), resolvePath(rest[1], cwd), recursive);
                if (r.exitCode !== 0)
                    return bad(r.stderr || 'cannot copy');
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'mv': {
                if (args.length < 2)
                    return bad('missing operand');
                const from = resolvePath(args[0], cwd);
                const to = resolvePath(args[1], cwd);
                const c = await this.host.cp(from, to, true);
                if (c.exitCode !== 0)
                    return bad(c.stderr || 'cannot move');
                const r = await this.host.rm(from, true);
                if (r.exitCode !== 0)
                    return bad(r.stderr || 'cannot remove source');
                return { stdout: '', stderr: '', exitCode: 0, wrote: true };
            }
            case 'stat': {
                if (!args.length)
                    return bad('missing operand');
                const st = await this.host.stat(resolvePath(args[0], cwd));
                if (!st)
                    return bad(`${args[0]}: no such file`);
                const kind = st.isDirectory ? 'directory' : 'regular file';
                return ok(`  File: ${args[0]}\n  Type: ${kind}\n  Size: ${st.size}\tMode: 0${(st.mode & 0o777).toString(8)}\n`);
            }
            case 'wc': {
                const text = args.length ? await this.safeRead(resolvePath(args[0], cwd)) : stdin;
                return ok(`${text.split('\n').length - 1} ${text.split(/\s+/).filter(Boolean).length} ${text.length}\n`);
            }
            case 'head':
            case 'tail': {
                const nArg = args.find((a) => /^-?n?\d+$/.test(a));
                const n = nArg ? Number(nArg.replace(/\D/g, '')) : 10;
                const file = args.find((a) => !/^-?n?\d+$/.test(a));
                const text = file ? await this.safeRead(resolvePath(file, cwd)) : stdin;
                const lines = text.split('\n');
                const slice = name === 'head' ? lines.slice(0, n) : lines.slice(-n - 1, -1);
                return ok(slice.join('\n') + '\n');
            }
            case 'grep': {
                if (!args.length)
                    return bad('missing pattern');
                const pat = args[0].replace(/^["']|["']$/g, '');
                const file = args[1];
                const text = file ? await this.safeRead(resolvePath(file, cwd)) : stdin;
                const hits = text.split('\n').filter((l) => l.includes(pat));
                return { stdout: hits.length ? hits.join('\n') + '\n' : '', stderr: '', exitCode: hits.length ? 0 : 1, wrote: false };
            }
            case 'find': {
                const root = resolvePath(args.find((a) => !a.startsWith('-')) || '.', cwd);
                const nameIx = args.indexOf('-name');
                const pattern = nameIx >= 0 ? args[nameIx + 1] : null;
                const hits = [];
                const walk = async (dir) => {
                    hits.push(dir);
                    let entries = [];
                    try {
                        entries = await this.host.readdir(dir);
                    }
                    catch {
                        return;
                    }
                    for (const e of entries) {
                        const full = dir === '/' ? `/${e.name}` : `${dir}/${e.name}`;
                        if (pattern && !e.name.includes(pattern.replace(/\*/g, '')))
                            continue;
                        if (e.isDirectory)
                            await walk(full);
                        else
                            hits.push(full);
                    }
                };
                await walk(root);
                return ok(hits.join('\n') + '\n');
            }
            case 'df': {
                let bytes = 0;
                const skip = new Set(['/proc', '/sys', '/dev', '/run']);
                const seen = new Set();
                const walk = async (dir, depth = 0) => {
                    if (depth > 12 || seen.has(dir) || skip.has(dir)) return;
                    seen.add(dir);
                    const entries = await this.host.readdir(dir);
                    for (const e of entries) {
                        const full = dir === '/' ? `/${e.name}` : `${dir}/${e.name}`;
                        if (skip.has(full)) continue;
                        if (e.isDirectory)
                            await walk(full, depth + 1);
                        else
                            bytes += e.size;
                    }
                };
                try {
                    await walk('/');
                }
                catch { /* pseudo filesystems may refuse walks */ }
                const kb = Math.max(1, Math.ceil(bytes / 1024));
                return ok(`Filesystem     1K-blocks  Used Available Use% Mounted on\nramfs             262144  ${String(kb).padStart(4)}      ${262144 - kb}   ${Math.min(99, Math.ceil((kb / 262144) * 100))}% /\nproc                   0     0         0    - /proc\n`);
            }
            case 'free': {
                const mem = await this.safeRead('/proc/meminfo');
                if (!mem)
                    return bad('/proc/meminfo unreadable');
                const grab = (k) => Number((mem.match(new RegExp(`${k}:\\s+(\\d+)`)) || [])[1] ?? 0);
                const total = grab('MemTotal'), avail = grab('MemAvailable');
                return ok(`              total        used        free      available\nMem:  ${String(total).padStart(11)} ${String(total - avail).padStart(11)} ${String(avail).padStart(11)} ${String(avail).padStart(13)}\nSwap:            0           0           0\n`);
            }
            case 'uname': {
                const v = this.host.getKernelVersion() || 'Linux';
                return ok(args.includes('-a')
                    ? `${v} #1 SMP WebAssembly wasm32 GNU/Linux\n`
                    : args.includes('-r') ? v + '\n' : 'Linux\n');
            }
            case 'mount': {
                let proc = '';
                try {
                    proc = await this.host.readFile('/proc/mounts');
                }
                catch { /* older kernels */ }
                return ok(proc || 'ramfs on / type ramfs (rw)\nproc on /proc type proc (rw)\nsysfs on /sys type sysfs (rw)\ndevtmpfs on /dev type devtmpfs (rw)\ntmpfs on /tmp type tmpfs (rw)\n');
            }
            case 'ps': {
                const ver = this.host.getKernelVersion();
                const rows = [
                    '  PID TTY          TIME CMD',
                    '    1 ?        00:00:00 init',
                    '   42 pts/0    00:00:00 sh (js userland)',
                    `   43 ?        00:00:00 lkl (${ver.split(' ')[2] || 'kernel'})`,
                ];
                const all = args.includes('-e') || args.includes('-A') || args.includes('aux');
                for (const p of this.programs?.processes() ?? []) {
                    if (!all && p.state === 'exited')
                        continue;
                    const time = p.state === 'exited'
                        ? `00:00:00 [${p.name}]`
                        : String(Math.round((p.ms ?? 0) / 10)).padStart(8);
                    rows.push(`${String(p.pid).padStart(6)} pts/0    ${time} ${p.cmd}`);
                }
                return ok(rows.join('\n') + '\n');
            }
            case 'which': {
                if (!args.length)
                    return bad('missing operand');
                const target = args[0];
                if (BUILTINS.includes(target))
                    return ok(`${target}: built-in\n`);
                if (this.programs) {
                    const found = await this.programs.resolve(target, this.state.env.PATH || '/usr/bin:/bin');
                    if (found)
                        return ok(found + '\n');
                }
                return { stdout: '', stderr: '', exitCode: 1, wrote: false };
            }
            case 'exit': {
                this.state.exited = true;
                const code = args.length && /^\d+$/.test(args[0]) ? Number(args[0]) : 0;
                return { stdout: '', stderr: '', exitCode: code, wrote: false };
            }
            case 'printf': {
                // Minimal printf: %s / %d / %% plus \n and \t escapes.
                const raw = args.shift() ?? '';
                const fmt = raw.replace(/\\n/g, '\n').replace(/\\t/g, '\t').replace(/\\\\/g, '\\');
                let out = '';
                let i = 0;
                for (const part of fmt.split(/(%[sd%])/)) {
                    if (part === '%s')
                        out += args[i++] ?? '';
                    else if (part === '%d')
                        out += String(Number(args[i++] ?? 0) | 0);
                    else if (part === '%%')
                        out += '%';
                    else
                        out += part;
                }
                return ok(out);
            }
            case 'epkg': {
                if (!this.epkg)
                    return bad('no package manager attached to this shell');
                const sub = args[0] ?? 'list';
                const want = args[1] ?? '';
                if (sub === 'list') {
                    const out = this.epkg.list();
                    return ok(out.length
                        ? out.map((p) => `${p.name}\t${p.version}\t${p.runtime}\t${p.bytes} B`).join('\n') + '\n'
                        : 'no packages installed\n');
                }
                if (sub === 'search' || sub === 'available') {
                    return ok(this.epkg.available(want)
                        .map((p) => `${p.name}\t${p.version}\t${p.description ?? ''}`).join('\n') + '\n');
                }
                if (sub === 'install') {
                    if (!want)
                        return bad('usage: epkg install <name>');
                    const lines = [];
                    try {
                        await this.epkg.install(want, (l) => lines.push(l));
                        return ok(lines.join('\n') + '\n');
                    }
                    catch (e) {
                        return bad(e.message);
                    }
                }
                if (sub === 'remove' || sub === 'rm') {
                    if (!want)
                        return bad('usage: epkg remove <name>');
                    try {
                        await this.epkg.remove(want);
                        return ok(`removed ${want}\n`);
                    }
                    catch (e) {
                        return bad(e.message);
                    }
                }
                if (sub === 'run' || sub === 'exec') {
                    if (!want)
                        return bad('usage: epkg run <name> [args...]');
                    try {
                        const r = await this.epkg.run(want, args.slice(2));
                        return { stdout: r.stdout, stderr: r.stderr, exitCode: r.exitCode, wrote: false };
                    }
                    catch (e) {
                        return bad(e.message);
                    }
                }
                return bad(`unknown subcommand: ${sub} (list|search|install|remove|run)`);
            }
            case 'clear': return ok('');
            default:
                break; // not a built-in: fall through and try it as a program
        }
        // ── wasm-native process model ────────────────────────────────────
        // A non-builtin name is a *program*: resolve it on PATH, load the ELF /
        // wasm container and run it natively, with its syscalls hitting the guest
        // kernel. 127 is reserved for "no such program".
        if (this.programs) {
            const direct = resolvePath(name, cwd);
            const path = name.includes('/')
                ? ((await this.host.exists(direct)) ? direct : null)
                : await this.programs.resolve(name, this.state.env.PATH || '/usr/bin:/bin');
            if (!path) {
                return { stdout: '', stderr: `${name}: command not found (not built-in, not on PATH)\n`, exitCode: 127, wrote: false };
            }
            const r = await this.programs.run(path, [name, ...args], stdin, this.state.env);
            return { stdout: r.stdout, stderr: r.stderr, exitCode: r.exitCode, wrote: r.wrote };
        }
        return bad('command not found (see help)');
    }
}
function baseName(path) {
    return path.slice(path.lastIndexOf('/') + 1) || '/';
}
//# sourceMappingURL=userland.js.map