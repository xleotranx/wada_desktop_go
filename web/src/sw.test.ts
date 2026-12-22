import { readFileSync } from "node:fs";
import { describe, expect, it, vi } from "vitest";

type SwHelpers = {
  PREVIEW_CSP_SANDBOX: string;
  parsePreviewURL: (pathname: string, search: string) => { forwardId: string; path: string } | null;
  filterPreviewRequestHeaders: (headers: Headers) => Record<string, string>;
  buildPreviewResponse: (
    data: { ok: boolean; error?: string; status?: number; headers?: Record<string, string>; bodyBase64?: string },
    method: string
  ) => Response;
  selectPreviewClient: (
    clientsAPI: {
      get?: (id: string) => Promise<{ id: string; url: string; focused?: boolean } | undefined>;
      matchAll: (opts: { type: string; includeUncontrolled: boolean }) => Promise<Array<{ id: string; url: string; focused?: boolean }>>;
    },
    clientId?: string
  ) => Promise<{ id: string; url: string; focused?: boolean } | null>;
};

function loadSwHelpers(): SwHelpers {
  const src = readFileSync(new URL("../sw/sw.js", import.meta.url), "utf8");
  const selfMock = {
    location: { origin: "https://wada.example" },
    clients: {
      get: vi.fn(),
      matchAll: vi.fn().mockResolvedValue([]),
      claim: vi.fn(),
    },
    addEventListener: vi.fn(),
    skipWaiting: vi.fn(),
  };
  const g = globalThis as unknown as { __wadaSwHelpers?: SwHelpers };
  delete g.__wadaSwHelpers;
  const fn = new Function("__BUILD__", "__PRECACHE__", "self", src);
  fn("test-build", [], selfMock);
  if (!g.__wadaSwHelpers) throw new Error("sw.js did not expose __wadaSwHelpers");
  return g.__wadaSwHelpers;
}

describe("service worker preview proxy helpers", () => {
  it("strips credential and origin headers from proxied requests", () => {
    const sw = loadSwHelpers();
    const h = new Headers({
      Accept: "text/html",
      Cookie: "session=secret",
      Authorization: "Bearer supersecret",
      Origin: "https://wada.example",
      "X-Custom": "ok",
    });
    const out = sw.filterPreviewRequestHeaders(h);
    expect(out.accept).toBe("text/html");
    expect(out["x-custom"]).toBe("ok");
    expect(out.cookie).toBeUndefined();
    expect(out.authorization).toBeUndefined();
    expect(out.origin).toBeUndefined();
  });

  it("injects CSP sandbox and strips upstream CSP on proxied responses", async () => {
    const sw = loadSwHelpers();
    const res = sw.buildPreviewResponse(
      {
        ok: true,
        status: 200,
        headers: {
          "content-type": "text/html",
          "content-security-policy": "default-src *",
          "content-security-policy-report-only": "default-src *",
        },
        bodyBase64: btoa("<h1>hi</h1>"),
      },
      "GET"
    );
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Security-Policy")).toBe(
      "sandbox allow-scripts allow-forms allow-modals allow-popups"
    );
    expect(res.headers.get("X-Content-Type-Options")).toBe("nosniff");
    expect(res.headers.get("content-security-policy-report-only")).toBeNull();
    expect(await res.text()).toBe("<h1>hi</h1>");
  });

  it("falls back to 502 for invalid status codes", () => {
    const sw = loadSwHelpers();
    const res = sw.buildPreviewResponse({ ok: true, status: 999 }, "GET");
    expect(res.status).toBe(502);
    expect(res.headers.get("Content-Security-Policy")).toBe(
      "sandbox allow-scripts allow-forms allow-modals allow-popups"
    );
  });

  it("routes to event.clientId and excludes /_preview/ clients", async () => {
    const sw = loadSwHelpers();
    const tabA = { id: "tab-a", url: "https://wada.example/", focused: false };
    const tabB = { id: "tab-b", url: "https://wada.example/", focused: true };
    const previewTab = { id: "prev-1", url: "https://wada.example/_preview/fwd1/", focused: true };

    const chosenDirect = await sw.selectPreviewClient(
      {
        get: async (id) => (id === "tab-a" ? tabA : undefined),
        matchAll: async () => [previewTab, tabB, tabA],
      },
      "tab-a"
    );
    expect(chosenDirect?.id).toBe("tab-a");

    const chosenFallback = await sw.selectPreviewClient(
      {
        get: async () => previewTab,
        matchAll: async () => [previewTab, tabA],
      },
      "prev-1"
    );
    expect(chosenFallback?.id).toBe("tab-a");
  });
});
