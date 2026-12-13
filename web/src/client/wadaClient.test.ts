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
  it.each(["older", "a/b+=", "cursor-2"])("uses the session continuation cursor [%s]", async (cursor) => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const call = vi.spyOn(cli, "call").mockResolvedValueOnce({ sessions: [{ id: "recent" }], next: cursor })
      .mockResolvedValueOnce({ sessions: [{ id: "old" }] });
    const first = await cli.listSessions();
    const second = await cli.listSessions(first.next);
    expect(call).toHaveBeenNthCalledWith(2, "agent.sessions.list", { cursor: cursor });
    expect(second.sessions.map((session) => session.id)).toEqual(["old"]);
  });

  it("appends only confirmed prefixes, replaces stale epochs and forgets closed hosts", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const call = vi.spyOn(cli, "call")
      .mockResolvedValueOnce({ epoch: "a", messages: [{ id: "first" }] })
      .mockResolvedValueOnce({ epoch: "a" })
      .mockResolvedValueOnce({ epoch: "a", messages: [{ id: "next" }] })
      .mockResolvedValueOnce({ epoch: "b", messages: [{ id: "replaced" }] });
    const first = await cli.getMessages("chat");
    expect(await cli.getMessages("chat")).toBe(first);
    expect(call).toHaveBeenLastCalledWith("agent.session.messages.page", { session: "chat", index: 0, offset: 0, epoch: "a", prefix: 1 });
    expect(await cli.getMessages("chat")).toEqual([{ id: "first" }, { id: "next" }]);
    expect(first).toHaveLength(1);
    expect(await cli.getMessages("chat")).toEqual([{ id: "replaced" }]);
    expect(cli.cachedMessages("chat")).toEqual([{ id: "replaced" }]);
    cli.close();
    expect(cli.cachedMessages("chat")).toBeUndefined();
  });

  it("keeps the newest refresh when an older one finishes later", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    let finish!: (value: unknown) => void;
    vi.spyOn(cli, "call")
      .mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }))
      .mockResolvedValueOnce({ epoch: "new", messages: [{ id: "current" }] });
    const older = cli.getMessages("chat");
    await cli.getMessages("chat");
    finish({ epoch: "old", messages: [{ id: "prior" }] });
    await older;
    expect(cli.cachedMessages("chat")).toEqual([{ id: "current" }]);
    cli.close();
  });

  it("reassembles a transcript fragment across every byte boundary", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const message = { id: "large", role: "assistant", text: "é漢🦉" };
    const bytes = new TextEncoder().encode(JSON.stringify(message));
    const encode = (part: Uint8Array) => btoa(String.fromCharCode(...part));
    for (let cut = 1; cut < bytes.length; cut++) {
      const call = vi.spyOn(cli, "call")
        .mockResolvedValueOnce({ messages: [{ id: "first", role: "user", text: "hello" }], nextIndex: 1, more: true })
        .mockResolvedValueOnce({ fragment: encode(bytes.subarray(0, cut)), nextIndex: 1, nextOffset: cut, more: true })
        .mockResolvedValueOnce({ fragment: encode(bytes.subarray(cut)) });
      expect(await cli.getMessages("chat")).toEqual([{ id: "first", role: "user", text: "hello" }, message]);
      expect(call).toHaveBeenNthCalledWith(3, "agent.session.messages.page", { session: "chat", index: 1, offset: cut });
      call.mockRestore();
    }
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

  it("does not replay unconfirmed mutations after a connection loss", async () => {
    for (const mutate of [
      (c: WadaClient) => c.sendMessage("s", "text"),
      (c: WadaClient) => c.abortSession("s"),
      (c: WadaClient) => c.answerInteraction({ session: "s", id: "i", value: "yes" }),
      (c: WadaClient) => c.replyApproval("s", "a", "once"),
    ]) {
      FakeSocket.reply = subscribeOK;
      const { cli } = await connectWithFakeTimers();
      const socket = FakeSocket.last;
      socket.requests.length = 0;
      FakeSocket.reply = () => undefined;
      const rejected = expect(mutate(cli)).rejects.toThrow();
      await vi.advanceTimersByTimeAsync(1);
      socket.close();
      await rejected;
      await vi.advanceTimersByTimeAsync(60_000);
      expect(socket.requests).toHaveLength(1);
      expect(FakeSocket.last).toBe(socket);
      cli.close();
      vi.useRealTimers();
    }
  });

  it("leaves the inbox directory empty and gives explicit workspaces precedence", async () => {
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const call = vi.spyOn(cli, "call").mockResolvedValue({});
    for (const directory of ["", "../project", "/a b"]) {
      for (const workspace of ["", "w"]) {
        await cli.createSession(directory, undefined, "ask", { workspace });
        expect(call).toHaveBeenLastCalledWith("agent.session.create", expect.objectContaining({
          directory: workspace ? undefined : directory, workspace: workspace || undefined,
        }));
      }
    }
  });

  it.each([0, 1, 3])("reports a connection that stops answering pings as disconnected [%s]", async (healthy) => {
    const { statuses } = await connectWithFakeTimers();
    await vi.advanceTimersByTimeAsync(healthy * 20_000);
    FakeSocket.answerPings = false;
    await vi.advanceTimersByTimeAsync(25_000);
    expect(statuses).toEqual(["connected", "disconnected"]);
  });

  it.each([20_000, 60_000, 180_000])("keeps a connection that answers its pings [%s]", async (elapsed) => {
    const { cli, statuses } = await connectWithFakeTimers();
    await vi.advanceTimersByTimeAsync(elapsed);
    expect(statuses).toEqual(["connected"]);
    cli.close();
  });

  it.each(["ws://host:6767", "ws://host:6767/ws", "wss://example.test"])("speaks rpc.request and subscribes during connect [%s]", async (endpoint) => {
    const cli = new WadaClient({ endpoint });
    const info = await cli.connect();
    expect(info.serverId).toBe("srv");
    expect(cli.subID).toBe("sub_1");
    expect(FakeSocket.last.requests.map((r) => r.method)).toEqual(["events.subscribe"]);
    cli.close();
  });

  it.each(["internal", "unauthorized", "not_found"])("closes the socket when connect fails after the handshake [%s]", async (code) => {
    FakeSocket.reply = () => ({ type: ENV_RPC_RESPONSE, error: { code, message: "boom" } });
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    const statuses: string[] = [];
    cli.onStatus((st) => statuses.push(st));
    await expect(cli.connect()).rejects.toThrow(`${code}: boom`);
    expect(FakeSocket.last.closeCalls).toBeGreaterThan(0);
    expect(statuses).toEqual([]);
  });

  it.each(["turn_started", "turn_succeeded", "approval_requested"])("closes a socket it gives up on and ignores what it delivers later [%s]", async (kind) => {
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

    ws.deliver({ type: ENV_EVENT, payload: { kind, session: "s" } });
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

  it.each([1, 3, 127, 255])("delivers a terminal's snapshot before its live output [%s]", async (channel) => {
    FakeSocket.reply = (req) =>
      req.method === "terminal.attach"
        ? { type: ENV_RPC_RESPONSE, payload: { channel, info: { id: "t1" }, snapshot: btoa("snap") } }
        : subscribeOK(req);
    const cli = new WadaClient({ endpoint: "ws://host:6767" });
    await cli.connect();
    const chunks: string[] = [];
    await cli.attachTerminal("t1", (c) => chunks.push(new TextDecoder().decode(c)));
    FakeSocket.last.deliverBinary([0x01, channel, ..."live".split("").map((ch) => ch.charCodeAt(0))]);
    expect(chunks).toEqual(["snap", "live"]);
    cli.close();
  });
});
