// agyhub service worker: cache-first static assets, instant stale-while-revalidate shell.
const VERSION = "__VERSION__";
const PRECACHE = __PRECACHE__;
const STATIC_CACHE = "agyhub-static-" + VERSION;
const SHELL_CACHE = "agyhub-shell-" + VERSION;
const SHELL_KEY = "/__agyhub_shell";
const STATIC_RE = /\.(?:js|mjs|css|map|woff2?|ttf|otf|png|jpe?g|gif|svg|webp|ico|wasm)$/i;
const CDN_RE = /(?:^|\.)(?:fonts\.googleapis\.com|fonts\.gstatic\.com|fonts\.googleusercontent\.com|www\.gstatic\.com|ssl\.gstatic\.com)$/;

function shellVersionOf(html) {
  const m1 = /\/main\.js\?v=([a-zA-Z0-9_-]+)/.exec(html || "");
  const m2 = /name="agyhub-shell"\s+content="([a-zA-Z0-9_-]+)"/.exec(html || "");
  return (m1 ? m1[1] : "") + ":" + (m2 ? m2[1] : "");
}

async function fetchFreshShell() {
  const res = await fetch("/", { cache: "no-store", credentials: "same-origin" });
  if (!res) return null;
  if (res.status === 401 || res.status === 403) {
    const sc = await caches.open(SHELL_CACHE);
    await sc.delete(SHELL_KEY);
    return { res, unauthorized: true, text: "" };
  }
  if (!res.ok) return { res, unauthorized: false, text: "" };
  const ctype = (res.headers.get("content-type") || "").toLowerCase();
  if (!ctype.includes("text/html")) return { res, unauthorized: false, text: "" };
  const text = await res.clone().text();
  // Do not cache the login page as the app shell.
  if (text.includes('action="/agyhub/login"')) {
    const sc = await caches.open(SHELL_CACHE);
    await sc.delete(SHELL_KEY);
    return { res, unauthorized: true, text };
  }
  const sc = await caches.open(SHELL_CACHE);
  await sc.put(SHELL_KEY, res.clone());
  return { res, unauthorized: false, text };
}

async function handleShell(event, forceFresh) {
  const sc = await caches.open(SHELL_CACHE);
  const cached = forceFresh ? null : await sc.match(SHELL_KEY);
  const netPromise = fetchFreshShell().catch(() => null);

  if (cached) {
    const oldText = await cached.clone().text();
    event.waitUntil(
      netPromise.then(async (fresh) => {
        if (!fresh) return;
        if (fresh.unauthorized) {
          const clients = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
          for (const c of clients) {
            try { c.postMessage({ type: "agyhub-auth-required" }); } catch (_) {}
          }
          return;
        }
        // Reload if agy upgraded OR agyhub shell/shim updated; never reload on hub CSRF rotation.
        const oldVer = shellVersionOf(oldText);
        const newVer = shellVersionOf(fresh.text);
        if (oldVer && newVer && oldVer !== newVer) {
          const clients = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
          for (const c of clients) {
            try { c.postMessage({ type: "agyhub-app-updated" }); } catch (_) {}
          }
        }
      }).catch(() => {})
    );
    return cached;
  }

  const fresh = await netPromise;
  if (fresh && fresh.res) return fresh.res;
  return new Response("Offline", { status: 503, headers: { "content-type": "text/plain" } });
}

self.addEventListener("install", (event) => {
  event.waitUntil((async () => {
    const cache = await caches.open(STATIC_CACHE);
    await Promise.all(PRECACHE.map(async (u) => {
      try {
        const hit = await cache.match(u, { ignoreVary: true });
        if (hit) return;
        const res = await fetch(u, { credentials: "same-origin" });
        if (res && res.ok) await cache.put(u, res);
      } catch (_) {}
    }));
    await self.skipWaiting();
  })());
});

self.addEventListener("activate", (event) => {
  event.waitUntil((async () => {
    const keys = await caches.keys();
    await Promise.all(
      keys
        .filter((k) => k.startsWith("agyhub-") && k !== STATIC_CACHE && k !== SHELL_CACHE)
        .map((k) => caches.delete(k))
    );
    await self.clients.claim();
  })());
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  if (req.method !== "GET") return;
  let url;
  try { url = new URL(req.url); } catch (_) { return; }

  // Never intercept agyhub auth/control routes or WebSocket endpoints.
  if (url.origin === self.location.origin) {
    if (url.pathname.startsWith("/agyhub/") || url.pathname === "/connect-websocket") {
      return;
    }
    if (req.mode === "navigate" && url.pathname === "/") {
      event.respondWith(handleShell(event, url.searchParams.has("_fresh")));
      return;
    }
    const isI18n = url.pathname.startsWith("/i18n/") && url.pathname.endsWith(".json");
    if (!STATIC_RE.test(url.pathname) && !isI18n) return;
  } else if (!CDN_RE.test(url.hostname)) {
    return;
  }

  if (req.headers.has("range")) return;

  event.respondWith((async () => {
    const cache = await caches.open(STATIC_CACHE);
    const hit = await cache.match(req, { ignoreVary: true });
    if (hit) return hit;
    try {
      const res = await fetch(req);
      if (res && (res.ok || res.type === "opaque")) {
        cache.put(req, res.clone()).catch(() => {});
      }
      return res;
    } catch (_) {
      return Response.error();
    }
  })());
});
