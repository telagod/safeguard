/* SAFEGUARD service worker: app-shell caching for installable PWA / offline fallback.
 * API responses are never cached; navigation is network-first with cached shell fallback. */
const VERSION = "v2";
const STATIC_CACHE = `safeguard-static-${VERSION}`;
const PAGES_CACHE = `safeguard-pages-${VERSION}`;
const OFFLINE_URL = "/offline.html";
const KEEP_CACHES = new Set([STATIC_CACHE, PAGES_CACHE]);
const OWN_CACHE = /^safeguard-(?:static|pages)-v\d+$/;

const PRECACHE = [
  OFFLINE_URL,
  "/manifest.webmanifest",
  "/icons/icon-192.png",
  "/icons/icon-512.png",
  "/icons/icon-maskable-512.png",
  "/icons/apple-touch-icon.png",
  "/logo.svg",
  "/logo.webp",
  "/logo.png",
];

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(STATIC_CACHE)
      .then((cache) => Promise.allSettled(PRECACHE.map((url) => cache.add(new Request(url, { cache: "reload" }))))),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys.filter((key) => OWN_CACHE.test(key) && !KEEP_CACHES.has(key)).map((key) => caches.delete(key)),
        ),
      )
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("message", (event) => {
  if (event.data && event.data.type === "SKIP_WAITING") {
    self.skipWaiting();
  }
});

function isStaticAsset(pathname) {
  return (
    pathname.startsWith("/_next/static/") ||
    PRECACHE.includes(pathname) ||
    pathname === "/favicon.ico" ||
    pathname === "/x-badge.svg" ||
    pathname === "/x-badge-big.svg"
  );
}

function canCache(response) {
  return (
    response.ok &&
    response.type === "basic" &&
    !response.redirected &&
    !/\b(?:no-store|private)\b/i.test(response.headers.get("cache-control") || "")
  );
}

async function cacheFirst(request) {
  const cache = await caches.open(STATIC_CACHE);
  const hit = await cache.match(request);
  if (hit) return hit;
  try {
    const response = await fetch(request);
    if (canCache(response)) {
      cache.put(request, response.clone()).catch(() => undefined);
    }
    return response;
  } catch {
    return new Response("", { status: 504, statusText: "Service Unavailable" });
  }
}

async function networkFirstPage(request) {
  const cache = await caches.open(PAGES_CACHE);
  const url = new URL(request.url);
  const pageKey = new Request(url.origin + url.pathname);
  try {
    const response = await fetch(request);
    if (canCache(response) && (response.headers.get("content-type") || "").includes("text/html")) {
      cache.put(pageKey, response.clone()).catch(() => undefined);
    }
    return response;
  } catch {
    const cached = await cache.match(pageKey);
    if (cached) return cached;
    const offline = await (await caches.open(STATIC_CACHE)).match(OFFLINE_URL);
    if (offline) return offline;
    return new Response(
      "<!doctype html><meta charset='utf-8'><title>Offline</title><body style='font-family:system-ui;display:grid;place-items:center;height:100vh;margin:0'><p>You are offline.</p></body>",
      {
        status: 503,
        headers: { "Content-Type": "text/html; charset=utf-8" },
      },
    );
  }
}

self.addEventListener("fetch", (event) => {
  const request = event.request;
  if (request.method !== "GET") return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname === "/api" || url.pathname.startsWith("/api/")) return;
  if (request.cache === "no-store" || request.headers.has("authorization")) return;
  // Range requests (video/blob streaming) must reach the network unchanged.
  if (request.headers.has("range")) return;

  if (request.mode === "navigate") {
    event.respondWith(networkFirstPage(request));
    return;
  }
  if (isStaticAsset(url.pathname)) {
    event.respondWith(cacheFirst(request));
  }
});
