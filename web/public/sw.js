// Minimal PWA service worker for k9w.
// Never caches API responses, WebSockets, Secrets, or cluster state.
self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener("fetch", (event) => {
  if (event.request.mode !== "navigate") return;
  event.respondWith(
    fetch(event.request).catch(
      () =>
        new Response(
          "<!doctype html><html lang=en><meta charset=utf-8><meta name=viewport content='width=device-width,initial-scale=1'><title>k9w — Offline</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0a0e14;color:#e6edf3;font:14px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace}main{padding:24px;border:1px solid #30363d;border-radius:8px;max-width:360px;text-align:center}p{color:#8b949e}a{display:inline-block;margin-top:8px;padding:6px 14px;background:#ffa500;color:#000;border-radius:4px;font-weight:600;text-decoration:none}</style><main><strong>k9w is offline</strong><p>Cannot reach the k9w server right now.</p><a href=''>Retry</a></main></html>",
          {
            status: 503,
            headers: {
              "Content-Type": "text/html; charset=utf-8",
              "Cache-Control": "no-store",
            },
          },
        ),
    ),
  );
});
