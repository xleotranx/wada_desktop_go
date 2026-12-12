import type { WadaClient } from "./wadaClient";
import type { ApprovalItem, InteractionItem, WorkerInfo } from "./protocol";
import type { SavedHost } from "./storage";

// Worker approvals are shown in the parent conversation. The worker remains
// the owner for replies and settlement.
export type ShownApproval = ApprovalItem & { shownIn: string };

export function showApproval(approval: ApprovalItem, parent?: string): ShownApproval {
  return { ...approval, shownIn: parent || approval.session };
}

export function sessionState(
  id: string,
  busy: ReadonlySet<string>,
  approvals: ShownApproval[],
  interactions: InteractionItem[],
  workers: WorkerInfo[],
) {
  return {
    busyTurn: id !== "" && busy.has(id),
    sessionApprovals: approvals.filter((a) => a.shownIn === id),
    sessionInteractions: interactions.filter((x) => x.session === id),
    sessionWorkers: workers.filter((w) => w.parentSession === id),
  };
}

export function reconnectDelay(attempt: number): number {
  return Math.min(30_000, 1000 * 2 ** attempt);
}

export function connectionOptions(host: SavedHost, passwords: ReadonlyMap<string, string>) {
  return {
    offer: host.offer,
    endpoint: host.offer ? undefined : host.directUrl,
    credential: host.token,
    password: passwords.get(host.id) || "",
    relayAuthToken: host.relayToken,
  };
}

export function forgetRefusedPassword(message: string, id: string, passwords: Map<string, string>): boolean {
  if (!message.startsWith("unauthorized")) return false;
  passwords.delete(id);
  return true;
}

export function forgetHost(
  id: string,
  connecting: string | undefined,
  active: string,
  passwords: Map<string, string>,
  disconnect: () => void,
) {
  passwords.delete(id);
  if (connecting === id || active === id) disconnect();
}

// Older daemons can lack optional lists. Only the active connection can
// publish the result, including approvals requested while it was offline.
export async function loadHostState(
  cli: Pick<WadaClient, "listSessions" | "listProjects" | "listWorkspaces" | "listHarnesses" | "listTerminals" | "pendingApprovals">,
  current: () => boolean,
) {
  const [sessions, projects, spaces, harnesses, terminals, pending] = await Promise.all([
    cli.listSessions(),
    cli.listProjects().catch(() => []),
    cli.listWorkspaces(true).catch(() => []),
    cli.listHarnesses().catch(() => []),
    cli.listTerminals().catch(() => []),
    cli.pendingApprovals().catch(() => null),
  ]);
  if (!current()) return null;
  return {
    sessions, projects, spaces, harnesses, terminals,
    approvals: pending?.map((p) => showApproval(p.approval, p.shownIn)),
  };
}
