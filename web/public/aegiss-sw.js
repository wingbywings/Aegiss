/* The offline response contains only static text. Private requests always go
   directly to the network, and mutations use the browser's normal fetch path. */
const offline = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Aegiss · Offline</title>
<style>body{margin:0;background:#f7f8fa;color:#142437;font:16px system-ui,sans-serif}
main{max-width:28rem;margin:14vh auto 0;padding:1.5rem}h1{font-size:2rem}
a{display:inline-block;margin-top:1rem;padding:.7rem 1rem;border-radius:.5rem;background:#142437;color:#fff;text-decoration:none}
p{line-height:1.5}</style></head>
<body><main><h1>Aegiss</h1><h2>当前离线</h2>
<p>恢复连接后重新打开工作台。</p><p lang="en">You’re offline. Reconnect to open the workbench.</p>
<a href="/tasks/">重新连接 · Reconnect</a></main></body></html>`;

self.addEventListener("install", (event) => event.waitUntil(self.skipWaiting()));
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

self.addEventListener("fetch", (event) => {
  if (event.request.method !== "GET" || event.request.mode !== "navigate") return;
  const url = new URL(event.request.url);
  if (
    url.origin !== self.location.origin ||
    !/^\/(?:tasks|chat|materials|artifacts|knowledge(?:\/guide)?|mcp|skills|approvals|settings)?\/?$/.test(url.pathname)
  )
    return;
  event.respondWith(
    fetch(event.request).catch(
      () =>
        new Response(offline, {
          status: 503,
          headers: {
            "Content-Type": "text/html; charset=utf-8",
            "Cache-Control": "no-store",
            "Content-Security-Policy":
              "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'",
          },
        }),
    ),
  );
});
