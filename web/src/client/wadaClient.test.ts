import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ENV_EVENT, ENV_PING, ENV_PONG, ENV_RPC_REQUEST, ENV_RPC_RESPONSE, ENV_SERVER_INFO, type Envelope } from "./protocol";
import { WadaClient } from "./wadaClient";

type Reply = (req: Envelope) => Envelope | undefined;

// FakeSocket is a direct (unencrypted) daemon connection that answers hello
// with server_info and every rpc.request through reply.
class FakeSocket extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
  static last: FakeSocket;
  static reply: Reply = () => ({ type: ENV_RPC_RESPONSE, payload: {} });
  static answerPings = true;

  readyState = FakeSocket.CONNECTING;
  binaryType = "blob";
  closeCalls = 0;
  requests: Envelope[] = [];

  constructor(readonly url: string) {
    super();
    FakeSocket.last = this;
    queueMicrotask(() => {
      this.readyState = FakeSocket.OPEN;
      this.dispatchEvent(new Event("open"));
    });
  }

  send(data: unknown): void {
    if (typeof data !== "string") return;
    const env = JSON.parse(data) as Envelope;
    if (env.type === "hello") {
      this.deliverLater({ type: ENV_SERVER_INFO, requestId: env.requestId, payload: { serverId: "srv" } });
      return;
    }
    if (env.type === ENV_PING) {
      if (FakeSocket.answerPings) this.deliverLater({ type: ENV_PONG, requestId: env.requestId });
      return;
    }
    if (env.type !== ENV_RPC_REQUEST) return;
    this.requests.push(env);
    const resp = FakeSocket.reply(env);
    if (resp) this.deliverLater({ ...resp, requestId: env.requestId });
  }

  close(): void {
    this.closeCalls++;
    if (this.readyState === FakeSocket.CLOSED) return;
    this.readyState = FakeSocket.CLOSED;
    this.dispatchEvent(new Event("close"));
  }

  deliver(env: Envelope): void {
    this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(env) }));
  }

  deliverBinary(bytes: number[]): void {
    this.dispatchEvent(new MessageEvent("message", { data: new Uint8Array(bytes).buffer }));
  }

  private deliverLater(env: Envelope): void {
    setTimeout(() => this.deliver(env), 0);
  }
}

function subscribeOK(req: Envelope): Envelope | undefined {
  if (req.method === "events.subscribe") {
    return { type: ENV_RPC_RESPONSE, payload: { subscriptionId: "sub_1" } };
  }
  return { type: ENV_RPC_RESPONSE, payload: {} };
}

describe("WadaClient", () => {
  it("uses the session continuation cursor", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const call = vi.spyOn(cli, "call").mockResolvedValueOnce({ sessions: [{ id: "recent" }], next: "older" })
      .mockResolvedValueOnce({ sessions: [{ id: "old" }] });
    const first = await cli.listSessions();
    const second = await cli.listSessions(first.next);
    expect(call).toHaveBeenNthCalledWith(2, "agent.sessions.list", { cursor: "older" });
    expect(second.sessions.map((session) => session.id)).toEqual(["old"]);
  });

  it("reassembles a transcript fragment across a UTF-8 character boundary", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const message = { id: "large", role: "assistant", text: "🦉" };
    const bytes = new TextEncoder().encode(JSON.stringify(message));
    const cut = bytes.indexOf(0xf0) + 1;
    const encode = (part: Uint8Array) => btoa(String.fromCharCode(...part));
    const call = vi.spyOn(cli, "call")
      .mockResolvedValueOnce({ messages: [{ id: "first", role: "user", text: "hello" }], nextIndex: 1, more: true })
      .mockResolvedValueOnce({ fragment: encode(bytes.subarray(0, cut)), nextIndex: 1, nextOffset: cut, more: true })
      .mockResolvedValueOnce({ fragment: encode(bytes.subarray(cut)) });
    expect(await cli.getMessages("chat")).toEqual([{ id: "first", role: "user", text: "hello" }, message]);
    expect(call).toHaveBeenNthCalledWith(3, "agent.session.messages.page", { session: "chat", index: 1, offset: cut });
  });

  beforeEach(() => {
    vi.stubGlobal("window", globalThis);
    vi.stubGlobal("WebSocket", FakeSocket);
    FakeSocket.reply = subscribeOK;
    FakeSocket.answerPings = true;
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function connectWithFakeTimers(): Promise<{ cli: WadaClient; statuses: string[] }> {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const statuses: string[] = [];
    cli.onStatus((st) => statuses.push(st));
    const connected = cli.connect();
    await vi.advanceTimersByTimeAsync(10);
    await connected;
    return { cli, statuses };
  }

  it("reports a connection that stops answering pings as disconnected", async () => {
    const { statuses } = await connectWithFakeTimers();
    FakeSocket.answerPings = false;
    await vi.advanceTimersByTimeAsync(25_000);
    expect(statuses).toEqual(["connected", "disconnected"]);
  });

  it("keeps a connection that answers its pings", async () => {
    const { cli, statuses } = await connectWithFakeTimers();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(statuses).toEqual(["connected"]);
    cli.close();
  });

  it("speaks rpc.request and subscribes during connect", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const info = await cli.connect();
    expect(info.serverId).toBe("srv");
    expect(cli.subID).toBe("sub_1");
    expect(FakeSocket.last.requests.map((r) => r.method)).toEqual(["events.subscribe"]);
    cli.close();
  });

  it("closes the socket when connect fails after the handshake", async () => {
    FakeSocket.reply = () => ({ type: ENV_RPC_RESPONSE, error: { code: "internal", message: "boom" } });
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const statuses: string[] = [];
    cli.onStatus((st) => statuses.push(st));
    await expect(cli.connect()).rejects.toThrow("internal: boom");
    expect(FakeSocket.last.closeCalls).toBeGreaterThan(0);
    expect(statuses).toEqual([]);
  });

  it("closes a socket it gives up on and ignores what it delivers later", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    await cli.connect();
    const ws = FakeSocket.last;
    const statuses: string[] = [];
    const events: unknown[] = [];
    cli.onStatus((st) => statuses.push(st));
    cli.onEvent((ev) => events.push(ev));

    ws.dispatchEvent(new Event("error"));
    expect(ws.closeCalls).toBeGreaterThan(0);
    // The close that follows the error must not report a second disconnect.
    expect(statuses).toEqual(["disconnected"]);

    ws.deliver({ type: ENV_EVENT, payload: { kind: "turn_started", session: "s" } });
    expect(events).toEqual([]);
  });

  it("sends the workspace lifecycle RPCs with the daemon's IDs and paths", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    await cli.connect();
    await cli.projectFolders("C:\\Repos\\w");
    await cli.addProject("C:\\Repos\\wada");
    await cli.workspaceRefs("p1");
    await cli.listWorkspaces(true);
    await cli.restoreWorkspace("w1");
    const requests = FakeSocket.last.requests.slice(1).map(({ method, payload }) => ({ method, payload }));
    expect(requests).toEqual([
      { method: "workspace.project.folders", payload: { prefix: "C:\\Repos\\w" } },
      { method: "workspace.project.add", payload: { root: "C:\\Repos\\wada" } },
      { method: "workspace.refs", payload: { project: "p1" } },
      { method: "workspace.list", payload: { archived: true } },
      { method: "workspace.restore", payload: { workspace: "w1" } },
    ]);
    cli.close();
  });

  it("delivers a terminal's snapshot before its live output", async () => {
    FakeSocket.reply = (req) =>
      req.method === "terminal.attach"
        ? { type: ENV_RPC_RESPONSE, payload: { channel: 3, info: { id: "t1" }, snapshot: btoa("snap") } }
        : subscribeOK(req);
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    await cli.connect();
    const chunks: string[] = [];
    await cli.attachTerminal("t1", (c) => chunks.push(new TextDecoder().decode(c)));
    FakeSocket.last.deliverBinary([0x01, 3, ..."live".split("").map((ch) => ch.charCodeAt(0))]);
    expect(chunks).toEqual(["snap", "live"]);
    cli.close();
  });
});
