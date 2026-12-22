import { describe, expect, it, vi } from "vitest";
import { parsePreviewPath } from "../pwa";
import {
  EV_APP_OPEN,
  EV_APP_UPDATED,
  EV_PORTS_CHANGED,
  type DaemonEvent,
} from "./protocol";
import { WadaClient } from "./wadaClient";

describe("parsePreviewPath", () => {
  it("parses forwardId and root path", () => {
    expect(parsePreviewPath("/_preview/fwd-1")).toEqual({
      forwardId: "fwd-1",
      path: "/",
    });
    expect(parsePreviewPath("/_preview/fwd-1/")).toEqual({
      forwardId: "fwd-1",
      path: "/",
    });
  });

  it("preserves nested path and query string", () => {
    expect(parsePreviewPath("/_preview/fwd-1/api/items", "?limit=10&sort=asc")).toEqual({
      forwardId: "fwd-1",
      path: "/api/items?limit=10&sort=asc",
    });
  });

  it("decodes URI-encoded forward IDs", () => {
    expect(parsePreviewPath("/_preview/ws%3Aweb/index.html")).toEqual({
      forwardId: "ws:web",
      path: "/index.html",
    });
  });

  it("rejects missing, malformed, or non-preview paths", () => {
    expect(parsePreviewPath("/other/path")).toBeNull();
    expect(parsePreviewPath("/_preview/")).toBeNull();
    expect(parsePreviewPath("/_preview/%E0%A4%A/foo")).toBeNull();
  });
});

describe("WadaClient feature RPC methods", () => {
  it("dispatches mini-app, memory, config, and port RPCs with expected names and payloads", async () => {
    const cli = new WadaClient({ endpoint: "ws://127.0.0.1:1" });
    const callSpy = vi.spyOn(cli, "call").mockResolvedValue({});

    await cli.listMiniApps("ws-1");
    expect(callSpy).toHaveBeenLastCalledWith("app.list", { workspace: "ws-1" });

    await cli.getMiniApp("app-1");
    expect(callSpy).toHaveBeenLastCalledWith("app.get", { id: "app-1" });

    await cli.deleteMiniApp("app-1");
    expect(callSpy).toHaveBeenLastCalledWith("app.delete", { id: "app-1" });

    await cli.searchMessages("codemode", { workspace: "ws-1", limit: 12 });
    expect(callSpy).toHaveBeenLastCalledWith("search.messages", {
      query: "codemode",
      workspace: "ws-1",
      session: undefined,
      limit: 12,
    });

    await cli.inspectSession("sess-1");
    expect(callSpy).toHaveBeenLastCalledWith("session.inspect", { session: "sess-1" });

    await cli.getEffectiveConfig({ project: "proj-1", workspace: "ws-1", session: "sess-1" });
    expect(callSpy).toHaveBeenLastCalledWith("config.effective", {
      project: "proj-1",
      workspace: "ws-1",
      session: "sess-1",
    });

    await cli.setScopedConfig("workspace", "ws-1", "codemode", "override", false);
    expect(callSpy).toHaveBeenLastCalledWith("config.set", {
      scopeKind: "workspace",
      scopeId: "ws-1",
      key: "codemode",
      mode: "override",
      value: false,
    });

    await cli.clearScopedConfig("global", "", "instructions");
    expect(callSpy).toHaveBeenLastCalledWith("config.clear", {
      scopeKind: "global",
      scopeId: undefined,
      key: "instructions",
    });

    await cli.listPorts();
    expect(callSpy).toHaveBeenLastCalledWith("ports.list", {});

    await cli.openPort({ port: 3000, name: "web", workspace: "ws-1", trustedService: true });
    expect(callSpy).toHaveBeenLastCalledWith("ports.open", {
      port: 3000,
      name: "web",
      workspace: "ws-1",
      trustedService: true,
    });

    await cli.closePort({ id: "fwd-1" });
    expect(callSpy).toHaveBeenLastCalledWith("ports.close", { id: "fwd-1" });

    await cli.proxyPortHTTP({ id: "fwd-1", method: "GET", path: "/health" });
    expect(callSpy).toHaveBeenLastCalledWith("ports.http_proxy", {
      id: "fwd-1",
      method: "GET",
      path: "/health",
    });
  });
});

describe("feature event constants", () => {
  it("matches wire event names and shapes", () => {
    expect(EV_APP_UPDATED).toBe("app_updated");
    expect(EV_APP_OPEN).toBe("app_open");
    expect(EV_PORTS_CHANGED).toBe("ports_changed");

    const appEvent: DaemonEvent = {
      kind: EV_APP_OPEN,
      app: {
        id: "app-1",
        workspace: "ws-1",
        title: "Checklist",
        source: "Text(\"hi\")",
        revision: 1,
        updatedAt: 1000,
      },
    };
    const portsEvent: DaemonEvent = {
      kind: EV_PORTS_CHANGED,
      ports: [{ id: "fwd-1", port: 3000, name: "web", createdAt: 1000 }],
    };
    expect(appEvent.app?.id).toBe("app-1");
    expect(portsEvent.ports?.[0].port).toBe(3000);
  });
});
