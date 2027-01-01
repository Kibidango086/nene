// ==UserScript==
// @name         Nene Network Bridge
// @namespace    https://nene.kibidango.top/bridge
// @version      4.0.0
// @description  Bridges Nene network requests through GM_xmlhttpRequest over a dedicated MessagePort handshake.
// @author       Nene
// @match        https://nene.kibidango.top/*
// @match        http://localhost:8080/*
// @grant        GM_xmlhttpRequest
// @grant        GM.xmlHttpRequest
// @connect      *
// @run-at       document-start
// @noframes
// ==/UserScript==

(function () {
  "use strict";

  const ALLOWED_ORIGINS = new Set([
    "https://nene.kibidango.top",
    "http://localhost:8080",
  ]);

  // The userscript only runs on @match origins, and additionally verifies the
  // exact origin. The page's <meta> tag is never treated as a credential.
  if (!ALLOWED_ORIGINS.has(location.origin)) return;

  let pagePort = null;

  function post(type, payload) {
    if (!pagePort) return;
    pagePort.postMessage(Object.assign({ source: "nene-bridge", type }, payload || {}));
  }

  function b64ToBytes(b64) {
    const binary = atob(b64);
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
    return out;
  }

  function bytesToB64(bytes) {
    let binary = "";
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(binary);
  }

  function utf8ToB64(str) {
    return bytesToB64(new TextEncoder().encode(str));
  }

  function decodeBody(b64) {
    const bytes = b64ToBytes(b64);
    try {
      return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    } catch {
      return bytes.buffer;
    }
  }

  function parseHeaders(raw) {
    const headers = {};
    if (!raw) return headers;
    for (const line of String(raw).split(/\r?\n/)) {
      const idx = line.indexOf(":");
      if (idx <= 0) continue;
      const key = line.slice(0, idx).trim();
      const value = line.slice(idx + 1).trim();
      if (!key) continue;
      if (headers[key] !== undefined) {
        headers[key] = Array.isArray(headers[key]) ? headers[key].concat(value) : [headers[key], value];
      } else {
        headers[key] = value;
      }
    }
    return headers;
  }

  const active = new Map();

  function sendRequest(id, req) {
    let sentTextLen = 0;
    let headersSent = false;

    function sendHeaders(resp) {
      if (headersSent) return;
      headersSent = true;
      post("net-headers", { id, status: resp.status || 0, headers: parseHeaders(resp.responseHeaders) });
    }

    function sendTextDelta(resp) {
      if (typeof resp.responseText !== "string") return;
      const full = resp.responseText;
      if (full.length > sentTextLen) {
        const delta = full.slice(sentTextLen);
        sentTextLen = full.length;
        post("net-chunk", { id, data: utf8ToB64(delta) });
      }
    }

    const data = req.body ? decodeBody(req.body) : undefined;
    const binary = !!req.binary;
    const details = {
      method: (req.method || "GET").toUpperCase(),
      url: req.url,
      headers: req.headers || {},
      data,
      timeout: 0,
      responseType: binary ? "arraybuffer" : undefined,
      onprogress(resp) {
        if (binary) return;
        if (!headersSent && (resp.status || resp.responseText)) sendHeaders(resp);
        sendTextDelta(resp);
      },
      onload(resp) {
        sendHeaders(resp);
        if (binary) {
          try {
            const raw = resp.response;
            let bytes;
            if (raw instanceof ArrayBuffer) bytes = new Uint8Array(raw);
            else if (ArrayBuffer.isView(raw)) bytes = new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength);
            else if (typeof raw === "string") bytes = new TextEncoder().encode(raw);
            else bytes = new Uint8Array(0);
            post("net-chunk", { id, data: bytesToB64(bytes) });
          } catch (err) {
            post("net-error", { id, error: String(err && err.message ? err.message : err) });
            active.delete(id);
            return;
          }
        } else {
          sendTextDelta(resp);
        }
        post("net-end", { id });
        active.delete(id);
      },
      onerror(resp) {
        post("net-error", { id, error: resp && resp.error ? String(resp.error) : "network error" });
        active.delete(id);
      },
      ontimeout() {
        post("net-error", { id, error: "request timeout" });
        active.delete(id);
      },
      onabort() {
        post("net-error", { id, error: "request aborted" });
        active.delete(id);
      },
    };

    try {
      const handle = GM_xmlhttpRequest(details);
      active.set(id, handle);
    } catch (err) {
      post("net-error", { id, error: String(err && err.message ? err.message : err) });
    }
  }

  function handlePortMessage(ev) {
    const d = ev.data;
    if (!d || d.source !== "nene-os") return;
    if (d.type === "net-start" && d.id && d.req) {
      sendRequest(d.id, d.req);
      return;
    }
    if (d.type === "net-abort" && d.id) {
      const handle = active.get(d.id);
      if (handle && typeof handle.abort === "function") {
        try {
          handle.abort();
        } catch {
          /* ignore */
        }
      }
      active.delete(d.id);
    }
  }

  window.addEventListener("message", (ev) => {
    // Verify source window and exact origin before accepting the handshake.
    if (ev.source !== window) return;
    if (ev.origin !== location.origin) return;
    if (!ALLOWED_ORIGINS.has(ev.origin)) return;
    const d = ev.data;
    if (!d || d.source !== "nene-os" || d.type !== "handshake") return;
    if (typeof d.nonce !== "string" || d.nonce.length < 16) return;
    if (!ev.ports || ev.ports.length !== 1) return;
    const port = ev.ports[0];
    if (!port) return;
    if (pagePort) {
      try { pagePort.onmessage = null; pagePort.close(); } catch { /* ignore */ }
    }
    pagePort = port;
    pagePort.onmessage = handlePortMessage;
    if (typeof pagePort.start === "function") pagePort.start();
    post("pong", { nonce: d.nonce, version: "4.0", origin: location.origin });
  });
})();
