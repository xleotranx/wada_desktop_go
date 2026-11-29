export interface SavedHost {
  id: string;
  name: string;
  mode: "relay" | "direct";
  offer?: string;
  relayUrl?: string;
  directUrl?: string;
  serverId?: string;
  token?: string;
  // relayToken is wada-relay's own access token, when the relay requires one.
  relayToken?: string;
  requiresPassword?: boolean;
  addedAt: number;
}

const HOSTS_KEY = "wada.hosts.v1";
const ACTIVE_KEY = "wada.activeHost.v1";

export function loadSavedHosts(): SavedHost[] {
  try {
    const raw = localStorage.getItem(HOSTS_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

function saveHosts(list: SavedHost[]): void {
  localStorage.setItem(HOSTS_KEY, JSON.stringify(list));
}

export function upsertHost(host: SavedHost): SavedHost[] {
  // Hosts are identified by id alone: two daemons may share a display name.
  const list = loadSavedHosts().filter((h) => h.id !== host.id);
  const next = [host, ...list];
  saveHosts(next);
  return next;
}

export function deleteHost(id: string): SavedHost[] {
  const next = loadSavedHosts().filter((h) => h.id !== id);
  saveHosts(next);
  return next;
}

export function loadActiveHostId(): string {
  return localStorage.getItem(ACTIVE_KEY) || "";
}

export function saveActiveHostId(id: string): void {
  if (!id) localStorage.removeItem(ACTIVE_KEY);
  else localStorage.setItem(ACTIVE_KEY, id);
}

// openSavedHost checks for a missing password before touching the connection.
export async function openSavedHost(
  host: SavedHost,
  password: string | undefined,
  requestPassword: (host: SavedHost) => void,
  connect: (host: SavedHost) => Promise<void>,
): Promise<void> {
  if (host.requiresPassword && !password) {
    requestPassword(host);
    return;
  }
  await connect(host);
}
