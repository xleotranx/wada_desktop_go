import { decodeBase64Url, decodeOffer, encodeBase64Url, normalizeDirectWSURL, relayClientWSURL } from "../crypto/offer";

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

function hostConnection(host: SavedHost): { relay: string; direct: string; key: string } {
  const offer = host.offer ? decodeOffer(host.offer) : undefined;
  const publicKey = offer ? decodeBase64Url(offer.serverPubKey) : undefined;
  const endpoint = offer ? offer.directUrl : host.directUrl;
  return {
    relay: offer?.relayUrl && publicKey ? relayClientWSURL(offer.relayUrl, publicKey) : "",
    direct: endpoint ? normalizeDirectWSURL(endpoint) : "",
    key: publicKey ? encodeBase64Url(publicKey) : "",
  };
}

export function sameHostConnection(previous: SavedHost, next: SavedHost): boolean {
  try {
    const a = hostConnection(previous);
    const b = hostConnection(next);
    return a.relay === b.relay && a.direct === b.direct && a.key === b.key;
  } catch {
    return false;
  }
}

export function describeHostConnection(host: SavedHost): string {
  try {
    const { relay, direct, key } = hostConnection(host);
    const addresses = [relay, direct].filter(Boolean).map((endpoint) => {
      const u = new URL(endpoint);
      return `${u.origin}${u.pathname}`;
    });
    if (key) addresses.push(`Public key ${key}`);
    return addresses.join(" · ") || "Unavailable";
  } catch {
    return "Unavailable";
  }
}

export function upsertHost(
  host: SavedHost,
  confirmReplacement?: (previous: SavedHost) => boolean,
): SavedHost[] | null {
  const hosts = loadSavedHosts();
  const previous = hosts.find((h) => h.id === host.id);
  if (previous && !sameHostConnection(previous, host) && !confirmReplacement?.(previous)) {
    return null;
  }
  const next = [host, ...hosts.filter((h) => h.id !== host.id)];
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
