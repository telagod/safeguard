import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import vm from "node:vm";

const source = readFileSync(new URL("../public/sw.js", import.meta.url), "utf8");
const manifest = JSON.parse(readFileSync(new URL("../public/manifest.webmanifest", import.meta.url), "utf8"));
const origin = "https://app.example.test";

function worker() {
  const handlers = {};
  let claims = 0;
  const removed = [];
  const stores = new Map();
  const entries = [
    "safeguard-pages-v1",
    "safeguard-static-v1",
    "unrelated",
    "safeguard-settings",
    "safeguard-static-notes",
  ];
  const caches = {
    keys: async () => [...entries, ...stores.keys()],
    delete: async (key) => removed.push(key),
    open: async (name) => {
      if (!stores.has(name)) stores.set(name, new Map());
      const cache = stores.get(name);
      return {
        add: async (key) => cache.set(key.url, "shell"),
        match: async (key) => cache.get(key.url ?? origin + key),
        put: async (key, value) => cache.set(key.url, value),
      };
    },
  };
  const self = {
    location: { origin },
    addEventListener: (key, handler) => {
      handlers[key] = handler;
    },
    clients: {
      async claim() {
        claims++;
      },
    },
  };
  let result;
  const fetch = async () => {
    if (!result) throw new Error("offline");
    return result;
  };
  // Service workers resolve a relative path against their own location.
  class WorkerRequest extends Request {
    constructor(path, init) {
      super(new URL(path, origin), init);
    }
  }
  vm.runInNewContext(source, { self, caches, fetch, Request: WorkerRequest, Response, URL });
  function dispatch(key, request) {
    let response;
    const respond = (promise) => {
      response = promise;
    };
    handlers[key]({ request, waitUntil: respond, respondWith: respond });
    return response;
  }
  function request(path, options = {}) {
    return dispatch("fetch", {
      method: "GET",
      url: new URL(path, origin).href,
      ...options,
      headers: new Headers(options.headers),
    });
  }
  function reply(text, control = "public") {
    result = text
      ? {
          ok: true,
          type: "basic",
          headers: new Headers({ "cache-control": control, "content-type": "text/html" }),
          clone: () => text,
        }
      : null;
  }
  return { dispatch, request, reply, removed, stores, claims: () => claims };
}

test("the installed app opens the workbench, and upgrades replace only this app's old caches", async () => {
  const w = worker();
  assert.equal(manifest.start_url, "/dashboard/");
  await w.dispatch("install");
  assert.equal(w.claims(), 0);
  await w.dispatch("activate");
  assert.equal(w.claims(), 1);
  assert.deepEqual(w.removed.sort(), ["safeguard-pages-v1", "safeguard-static-v1"]);
  assert.ok([...w.stores.values()].some((store) => store.has(`${origin}/manifest.webmanifest`)));
});

test("credentials, API paths, partial reads and unrelated files bypass the service worker", () => {
  const w = worker();
  for (const [path, options] of [
    ["/api", { mode: "navigate" }],
    ["/api/items/preview.js", { mode: "navigate" }],
    ["/_next/static/chunk.js", { headers: { authorization: "synthetic" } }],
    ["/_next/static/chunk.js", { headers: { range: "bytes=0-" } }],
    ["/dashboard/", { mode: "navigate", cache: "no-store" }],
    ["https://other.example.test/logo.png"],
    ["/uploads/image.png"],
    ["/logo-other.js"],
    ["/icons/icon-192.png", { method: "POST" }],
  ]) {
    assert.equal(w.request(path, options), undefined, path);
  }
  assert.equal(w.stores.size, 0);
});

test("offline shell drops query parameters and never reuses a private response", async () => {
  const w = worker();
  await w.dispatch("install");
  const navigation = { mode: "navigate" };
  w.reply("workbench");
  await w.request("/dashboard/?review=12", navigation);
  w.reply("private page", "private, max-age=60");
  await w.request("/dashboard/?review=15", navigation);
  w.reply("private script", "no-store");
  await w.request("/_next/static/translations.js");
  w.reply(null);
  assert.equal(await w.request("/dashboard/", navigation), "workbench");
  assert.equal(await w.request("/login/", navigation), "shell");
  assert.equal((await w.request("/_next/static/translations.js")).status, 504);
  for (const store of w.stores.values()) {
    assert.ok([...store.keys()].every((key) => !key.includes("review=")));
  }
});
