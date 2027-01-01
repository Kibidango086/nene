import type { Metadata } from "next"
import "./globals.css"

export const metadata: Metadata = {
  title: "Nene",
  description: "Nene — your personal AI agent in the browser",
  icons: {
    icon: [{ url: "/icon.svg", type: "image/svg+xml" }],
    shortcut: "/favicon.svg",
    apple: "/icon.svg",
  },
}

const themeBootstrap = `(function(){try{
  var raw=null;
  for(var i=0;i<localStorage.length;i++){
    var k=localStorage.key(i);
    if(k&&k.endsWith("/etc/nene.json")){raw=localStorage.getItem(k);break}
  }
  if(!raw)return;
  var bytes=Uint8Array.from(atob(raw),function(c){return c.charCodeAt(0)});
  var cfg=JSON.parse(new TextDecoder().decode(bytes));
  var ui=cfg&&cfg.ui||{};
  var dark=ui.theme==="dark"||ui.theme==="soft-dark";
  document.documentElement.classList.toggle("dark",dark);
  document.documentElement.style.colorScheme=dark?"dark":"light";
  if(ui.language==="en"){document.documentElement.lang="en"}
}catch(e){}})();`

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="zh-CN" suppressHydrationWarning>
      <head>
        <meta name="nene-os" content="true" />
        <meta httpEquiv="Content-Security-Policy" content="default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval' blob: https://cdn.jsdelivr.net; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; connect-src 'self' blob: data: https://cdn.jsdelivr.net https:; font-src 'self' data:; media-src 'self' blob: data:; object-src 'none'; base-uri 'self'; form-action 'none'" />
        <style>{`html{background:#f4f4f6;color-scheme:light}html.dark{background:#1a1a1e;color-scheme:dark}`}</style>
        <script dangerouslySetInnerHTML={{ __html: themeBootstrap }} />
      </head>
      <body>{children}</body>
    </html>
  )
}
