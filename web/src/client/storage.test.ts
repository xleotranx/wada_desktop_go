import { beforeEach, describe, expect, it, vi } from "vitest";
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
});

it("leaves the current connection alone while another host needs a password", async () => {
  const target: SavedHost = { id: "second", name: "Second", mode: "direct", requiresPassword: true, addedAt: 0 };
  let active = "first";
  const ask = vi.fn();
  const connect = vi.fn(async (host: SavedHost) => { active = host.id; });
  await openSavedHost(target, undefined, ask, connect);
  expect(ask).toHaveBeenCalledWith(target);
  expect(connect).not.toHaveBeenCalled();
  expect(active).toBe("first");
  await openSavedHost(target, "test-password", ask, connect);
  expect(active).toBe("second");
});
