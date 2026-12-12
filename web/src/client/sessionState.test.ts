import { expect, it, vi } from "vitest";
import { connectionOptions, forgetHost, forgetRefusedPassword, loadHostState, reconnectDelay, sessionState, showApproval } from "./sessionState";

it("isolates every session's busy state, requests and workers", () => {
  const ids = ["a", "b", "c"];
  const workers = ids.map((parentSession) => ({
    id: "worker-" + parentSession, parentSession, provider: "test", name: "worker", directory: "", status: "running",
  }));
  for (let mask = 0; mask < 8; mask++) {
    const busy = new Set(ids.filter((_, i) => mask & (1 << i)));
    const approvals = ids.flatMap((session, i) => [
      showApproval({ id: "a", session, kind: "edit", action: "edit" }),
      showApproval({ id: "a", session: workers[i]!.id, kind: "edit", action: "edit" }, session),
    ]);
    const questions = ids.map((session) => ({ id: "q", session, kind: "input" as const }));
    for (const [i, id] of ids.entries()) {
      const view = sessionState(id, busy, approvals, questions, workers);
      expect(view.busyTurn).toBe(Boolean(mask & (1 << i)));
      expect(view.sessionApprovals.map((a) => a.session)).toEqual([id, "worker-" + id]);
      expect(view.sessionInteractions).toEqual([questions[i]]);
      expect(view.sessionWorkers).toEqual([workers[i]]);
    }
  }
});

it("selects credentials only from the requested host", () => {
  const passwords = new Map([["a", "first"], ["b", "second"]]);
  for (const id of ["a", "b", "unknown"]) {
    for (const offer of [undefined, "offer"]) {
      const opts = connectionOptions({ id, name: "shared", addedAt: 0, mode: offer ? "relay" : "direct",
        offer, directUrl: "ws://host", relayToken: id }, passwords);
      expect(opts.password).toBe(passwords.get(id) ?? "");
      expect(opts.relayAuthToken).toBe(id);
      expect(opts.endpoint).toBe(offer ? undefined : "ws://host");
    }
  }
});

it("doubles reconnect delays until the cap", () => {
  let expected = 1000;
  for (let attempt = 0; attempt < 1100; attempt++) {
    expect(reconnectDelay(attempt)).toBe(expected);
    expected = Math.min(30_000, expected * 2);
  }
});

it("disconnects on removal only for active or connecting hosts", () => {
  for (const active of ["", "a", "b"]) {
    for (const connecting of [undefined, "a", "b"]) {
      for (const removed of ["a", "b", "c"]) {
        const passwords = new Map([["a", "1"], ["b", "2"], ["c", "3"]]);
        const disconnect = vi.fn();
        forgetHost(removed, connecting, active, passwords, disconnect);
        expect(disconnect).toHaveBeenCalledTimes(Number(removed === connecting || removed === active));
        expect(passwords.has(removed)).toBe(false);
        expect(passwords.size).toBe(2);
      }
    }
  }
});

it("clears only a refused password before asking again", () => {
  for (const id of ["a", "b"]) {
    for (const message of ["unauthorized", "unauthorized: denied", "timeout", "disconnected"]) {
      const passwords = new Map([["a", "first"], ["b", "second"]]);
      const refused = message.startsWith("unauthorized");
      expect(forgetRefusedPassword(message, id, passwords)).toBe(refused);
      expect(passwords.has(id)).toBe(!refused);
      expect(passwords.has(id === "a" ? "b" : "a")).toBe(true);
    }
  }
});

it("restores approvals on each reconnect and drops superseded loads", async () => {
  for (const stale of [false, true]) {
    for (const unavailable of [false, true]) {
      const pendingApprovals = vi.fn(async () => [{
        approval: { id: "id", session: "worker", kind: "edit", action: "write" }, shownIn: "parent",
      }]);
      const list = async () => {
        if (unavailable) throw new Error("unsupported");
        return [];
      };
      const cli = {
        listSessions: async () => ({ sessions: [] }), listProjects: list, listWorkspaces: list,
        listHarnesses: list, listTerminals: list, pendingApprovals,
      };
      for (let attempt = 1; attempt <= 3; attempt++) {
        let current = true;
        const load = loadHostState(cli, () => current);
        current = !stale;
        const result = await load;
        expect(pendingApprovals).toHaveBeenCalledTimes(attempt);
        if (stale) expect(result).toBeNull();
        else expect(result?.approvals).toEqual([expect.objectContaining({ session: "worker", shownIn: "parent" })]);
      }
    }
  }
});
