// Wada's service worker. The build fills in BUILD and PRECACHE (see
// vite.config.ts): the app shell and its hashed assets, kept per build.
const BUILD = __BUILD__;
const PRECACHE = __PRECACHE__;
const CACHE = "wada-" + BUILD;

self.addEventListener("install", (event) => {
  // A new build waits until the page asks for it, so a running session is
  // never swapped out underneath the user.
  event.waitUntil(caches.open(CACHE).then((cache) => cache.addAll(["/", ...PRECACHE])));
});

self.addEventListener("message", (event) => {
  if (event.data === "skip-waiting") self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k.startsWith("wada-") && k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

function bytesToBase64(buffer) {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

function base64ToBytes(b64) {
  if (!b64) return new Uint8Array(0);
  const binary = atob(b64);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

function parsePreviewURL(pathname, search) {
  if (!pathname.startsWith("/_preview/")) return null;
  const rest = pathname.slice("/_preview/".length);
  const slash = rest.indexOf("/");
  const rawId = slash === -1 ? rest : rest.slice(0, slash);
  if (!rawId) return null;
  let forwardId;
  try {
    forwardId = decodeURIComponent(rawId);
  } catch {
    return null;
  }
  const path = (slash === -1 ? "/" : rest.slice(slash)) + (search || "");
  return { forwardId, path };
}

const PREVIEW_CSP_SANDBOX = "sandbox allow-scripts allow-forms allow-modals allow-popups";
const STRIPPED_REQ_HEADERS = new Set([
  "host",
  "connection",
  "content-length",
  "accept-encoding",
  "cookie",
  "authorization",
  "origin",
]);
const STRIPPED_RES_HEADERS = new Set([
  "content-encoding",
  "content-length",
  "transfer-encoding",
  "content-security-policy",
  "content-security-policy-report-only",
]);

function isPreviewClient(client) {
  if (!client || typeof client.url !== "string") return false;
  try {
    return new URL(client.url).pathname.startsWith("/_preview/");
  } catch {
    return false;
  }
}

function filterPreviewRequestHeaders(headers) {
  const out = {};
  headers.forEach((value, key) => {
    if (STRIPPED_REQ_HEADERS.has(key.toLowerCase())) return;
    out[key] = value;
  });
  return out;
}

function buildPreviewResponse(data, method) {
  if (!data || !data.ok) {
    return new Response((data && data.error) || "Preview proxy failed.", {
      status: 502,
      headers: {
        "content-type": "text/plain; charset=utf-8",
        "content-security-policy": PREVIEW_CSP_SANDBOX,
        "x-content-type-options": "nosniff",
      },
    });
  }
  const rawStatus = data.status === undefined ? 200 : data.status;
  const status = Number.isInteger(rawStatus) && rawStatus >= 200 && rawStatus <= 599 ? rawStatus : 502;
  const resHeaders = new Headers();
  if (data.headers && typeof data.headers === "object") {
    for (const [k, v] of Object.entries(data.headers)) {
      if (STRIPPED_RES_HEADERS.has(k.toLowerCase())) continue;
      resHeaders.set(k, String(v));
    }
  }
  resHeaders.set("Content-Security-Policy", PREVIEW_CSP_SANDBOX);
  resHeaders.set("X-Content-Type-Options", "nosniff");
  const noBody = status === 204 || status === 205 || status === 304 || method === "HEAD";
  const body = noBody ? null : base64ToBytes(data.bodyBase64 || "");
  return new Response(body, { status, headers: resHeaders });
}

async function selectPreviewClient(clientsAPI, clientId) {
  if (clientId && typeof clientsAPI.get === "function") {
    const direct = await clientsAPI.get(clientId);
    if (direct && !isPreviewClient(direct)) return direct;
  }
  const all = await clientsAPI.matchAll({ type: "window", includeUncontrolled: true });
  const valid = all.filter((c) => !isPreviewClient(c));
  return valid.find((c) => c.focused) || valid[0] || null;
}

async function handlePreviewFetch(req, parsed, clientId) {
  const target = await selectPreviewClient(self.clients, clientId);
  if (!target) {
    return new Response("No active Wada window to proxy this preview request.", {
      status: 503,
      headers: { "content-type": "text/plain; charset=utf-8" },
    });
  }
  const headers = filterPreviewRequestHeaders(req.headers);
  let bodyBase64 = "";
  if (req.method !== "GET" && req.method !== "HEAD") {
    const buf = await req.arrayBuffer();
    if (buf.byteLength > 0) bodyBase64 = bytesToBase64(buf);
  }

  return new Promise((resolve) => {
    const channel = new MessageChannel();
    let settled = false;
    const finish = (res) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try {
        channel.port1.close();
      } catch {
        // Ignore close errors.
      }
      resolve(res);
    };
    const timer = setTimeout(() => {
      finish(
        new Response("Preview proxy request timed out.", {
          status: 504,
          headers: { "content-type": "text/plain; charset=utf-8" },
        })
      );
    }, 25000);
    channel.port1.onmessage = (msgEv) => {
      try {
        finish(buildPreviewResponse(msgEv.data, req.method));
      } catch {
        finish(
          new Response("Invalid preview response.", {
            status: 502,
            headers: {
              "content-type": "text/plain; charset=utf-8",
              "content-security-policy": PREVIEW_CSP_SANDBOX,
              "x-content-type-options": "nosniff",
            },
          })
        );
      }
    };
    try {
      target.postMessage(
        {
          type: "wada-preview-proxy",
          forwardId: parsed.forwardId,
          method: req.method,
          path: parsed.path,
          headers,
          bodyBase64,
        },
        [channel.port2]
      );
    } catch {
      finish(
        new Response("Preview proxy could not reach Wada window.", {
          status: 502,
          headers: { "content-type": "text/plain; charset=utf-8" },
        })
      );
    }
  });
}

if (typeof globalThis !== "undefined") {
  globalThis.__wadaSwHelpers = {
    PREVIEW_CSP_SANDBOX,
    parsePreviewURL,
    filterPreviewRequestHeaders,
    buildPreviewResponse,
    selectPreviewClient,
    handlePreviewFetch,
  };
}

self.addEventListener("fetch", (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (url.origin === self.location.origin && url.pathname.startsWith("/_preview/")) {
    const parsed = parsePreviewURL(url.pathname, url.search);
    if (parsed) {
      event.respondWith(handlePreviewFetch(req, parsed, event.clientId));
      return;
    }
  }
  if (req.method !== "GET") return;
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith("/api/") || url.pathname.startsWith("/ws")) return;

  if (req.mode === "navigate") {
    // The shell: fresh when online, the cached one when not.
    event.respondWith(
      fetch(req)
        .then((res) => {
          if (res.ok) {
            const copy = res.clone();
            caches.open(CACHE).then((c) => c.put("/", copy));
          }
          return res;
        })
        .catch(() => caches.match("/"))
    );
    return;
  }
  if (url.pathname.startsWith("/assets/")) {
    // Hashed names never change: cached first.
    event.respondWith(
      caches.match(req).then(
        (hit) =>
          hit ||
          fetch(req).then((res) => {
            if (res.ok) {
              const copy = res.clone();
              caches.open(CACHE).then((c) => c.put(req, copy));
            }
            return res;
          })
      )
    );
    return;
  }
  // Icons and the manifest: the cached copy now, refreshed behind it.
  event.respondWith(
    caches.match(req).then((hit) => {
      const fresh = fetch(req)
        .then((res) => {
          if (res.ok) {
            const copy = res.clone();
            caches.open(CACHE).then((c) => c.put(req, copy));
          }
          return res;
        })
        .catch(() => hit);
      return hit || fresh;
    })
  );
});
