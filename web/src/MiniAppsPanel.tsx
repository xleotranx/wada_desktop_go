import { useEffect, useState } from "react";
import type { MiniApp } from "./client/protocol";
import type { WadaClient } from "./client/wadaClient";

function errorText(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

/**
 * MiniAppsPanel lists the workspace's persisted Hako OpenUI Lang mini-apps
 * with a read-only source and $state JSON view and delete action.
 */
export function MiniAppsPanel({
  cli,
  workspaceId,
  apps,
  selectedId,
  onSelect,
  onDeleted,
  onError,
}: {
  cli: WadaClient;
  workspaceId: string;
  apps: MiniApp[];
  selectedId: string;
  onSelect: (id: string) => void;
  onDeleted: (id: string) => void;
  onError: (msg: string) => void;
}) {
  const [busyId, setBusyId] = useState("");
  const visible = apps.filter((a) => !a.archived && (!workspaceId || a.workspace === workspaceId));
  const active = visible.find((a) => a.id === selectedId) || visible[0] || null;

  useEffect(() => {
    if (active && active.id !== selectedId) onSelect(active.id);
  }, [active, selectedId, onSelect]);

  async function handleDelete(app: MiniApp): Promise<void> {
    if (!window.confirm(`Delete mini-app "${app.title || app.id}"?`)) return;
    setBusyId(app.id);
    try {
      await cli.deleteMiniApp(app.id);
      onDeleted(app.id);
    } catch (err) {
      // Never retry mutations automatically: the outcome may be unknown.
      onError(
        `Deleting mini-app was not confirmed (${errorText(err, "unknown error")}). It may still have taken effect; check before trying again.`
      );
    } finally {
      setBusyId("");
    }
  }

  return (
    <div className="panel inspector-panel">
      <div className="inspector-head">
        <div>
          <h3>Mini-Apps</h3>
          <div className="muted">
            {workspaceId
              ? "Persisted Hako OpenUI Lang specs in this workspace. Native rendering runs in the desktop app."
              : "Pick a workspace in the sidebar to see its mini-apps."}
          </div>
        </div>
      </div>

      {!workspaceId ? (
        <p className="muted pad">Pick a workspace to view its mini-apps.</p>
      ) : visible.length === 0 ? (
        <p className="muted pad">No mini-apps in this workspace yet.</p>
      ) : (
        <div className="inspector-split">
          <div className="inspector-list">
            {visible.map((app) => (
              <button
                key={app.id}
                className={`session-item ${active?.id === app.id ? "active" : ""}`}
                onClick={() => onSelect(app.id)}
              >
                <div className="session-title">{app.title || app.id}</div>
                <div className="session-dir">
                  rev {app.revision}
                  {app.updatedAt ? ` · ${new Date(app.updatedAt).toLocaleString()}` : ""}
                </div>
              </button>
            ))}
          </div>

          {active && (
            <div className="inspector-detail">
              <div className="ws-head">
                <div>
                  <h4>{active.title || active.id}</h4>
                  <div className="row">
                    <span className="pill">{active.id}</span>
                    <span className="pill">rev {active.revision}</span>
                  </div>
                </div>
                <button
                  className="btn btn-danger btn-small"
                  disabled={busyId === active.id}
                  onClick={() => void handleDelete(active)}
                >
                  {busyId === active.id ? "Deleting…" : "Delete"}
                </button>
              </div>

              <details open className="diff-card">
                <summary>
                  <span>OpenUI Lang source</span>
                  <span className="muted">{active.source.length} chars</span>
                </summary>
                <pre className="diff-patch">{active.source || "(empty)"}</pre>
              </details>

              <details open className="diff-card">
                <summary>
                  <span>$state JSON</span>
                  <span className="muted">persisted state</span>
                </summary>
                <pre className="diff-patch">
                  {active.state !== undefined ? JSON.stringify(active.state, null, 2) : "{}"}
                </pre>
              </details>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
