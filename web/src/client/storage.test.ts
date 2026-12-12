import { beforeEach, describe, expect, it, vi } from "vitest";
import { encodeBase64Url, encodeOffer } from "../crypto/offer";
import { type SavedHost, deleteHost, loadSavedHosts, openSavedHost, upsertHost } from "./storage";

function host(id: string, name: string): SavedHost {
  return { id, name, mode: "relay", addedAt: 0 };
}

describe("saved hosts", () => {
  beforeEach(() => {
    const data = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => data.get(k) ?? null,
      setItem: (k: string, v: string) => void data.set(k, v),
      removeItem: (k: string) => void data.delete(k),
    });
  });

  it("preserves host identity and recency through every four-operation trace", () => {
    const ids = ["a", "b"];
    for (let trace = 0; trace < 4 ** 4; trace++) {
      ids.forEach((id) => deleteHost(id));
      const model = new Map<string, SavedHost>();
      for (let step = 0; step < 4; step++) {
        const op = (trace >> (step * 2)) & 3;
        const id = ids[op % 2]!;
        model.delete(id);
        if (op < 2) {
          const entry = { ...host(id, "Workstation"), addedAt: step };
          model.set(id, entry);
          upsertHost(entry);
        } else {
          deleteHost(id);
        }
        expect(loadSavedHosts()).toEqual([...model.values()].reverse());
      }
    }
  });

  it("keeps two daemons that share a display name", () => {
    upsertHost(host("a", "My Workstation"));
    upsertHost(host("b", "My Workstation"));
    expect(loadSavedHosts().map((h) => h.id)).toEqual(["b", "a"]);
  });

  it("replaces a host re-paired under the same id", () => {
    upsertHost(host("a", "Old"));
    upsertHost(host("a", "New"));
    expect(loadSavedHosts()).toEqual([host("a", "New")]);
    expect(deleteHost("a")).toEqual([]);
  });

  it("keeps a saved host until an address or key replacement is confirmed", () => {
    const paired = (relayUrl: string, key: number): SavedHost => ({
      ...host("daemon", "Workstation"),
      offer: encodeOffer({
        v: 1, serverId: "daemon", relayUrl,
        serverPubKey: encodeBase64Url(new Uint8Array(32).fill(key)),
      }),
    });
    const saved = paired("https://relay.example", 1);
    upsertHost(saved);
    for (const replacement of [paired("https://other.example", 1), paired("https://relay.example", 2)]) {
      expect(upsertHost(replacement)).toBeNull();
      expect(upsertHost(replacement, () => false)).toBeNull();
      expect(loadSavedHosts()).toEqual([saved]);
    }
    const replacement = paired("https://relay.example", 2);
    const confirmReplacement = vi.fn(() => true);
    expect(upsertHost(replacement, confirmReplacement)).toEqual([replacement]);
    expect(confirmReplacement).toHaveBeenCalledWith(saved);
  });

});

it.each(["second", "third", "remote-2"])("leaves the current connection alone while another host needs a password [%s]", async (id) => {
  const target: SavedHost = { id, name: "Second", mode: "direct", requiresPassword: true, addedAt: 0 };
  let active = "first";
  const ask = vi.fn();
  const connect = vi.fn(async (host: SavedHost) => { active = host.id; });
  await openSavedHost(target, undefined, ask, connect);
  expect(ask).toHaveBeenCalledWith(target);
  expect(connect).not.toHaveBeenCalled();
  expect(active).toBe("first");
  await openSavedHost(target, "test-password", ask, connect);
  expect(active).toBe(id);
});
