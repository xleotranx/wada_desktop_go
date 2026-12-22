import { useEffect, useState } from "react";
import type { PortForward, WorkspaceConfig, WorkspaceInfo } from "./client/protocol";
import type { WadaClient } from "./client/wadaClient";

function errorText(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

/**
 * PreviewsPanel manages authorized localhost port forwards over the E2EE
 * tunnel and renders them through the service worker /_preview/<id>/ proxy.
 */
export function PreviewsPanel({
  cli,
  workspace,
  ports,
  onPortsChanged,
  onError,
}: {
  cli: WadaClient;
  workspace?: WorkspaceInfo;
  ports: PortForward[];
  onPortsChanged: (next: PortForward[]) => void;
  onError: (msg: string) => void;
}) {
  const [config, setConfig] = useState<WorkspaceConfig | null>(null);
  const [portInput, setPortInput] = useState("");
  const [nameInput, setNameInput] = useState("");
  const [busy, setBusy] = useState("");
  const [previewId, setPreviewId] = useState("");
  const swActive =
    typeof navigator !== "undefined" &&
    "serviceWorker" in navigator &&
    !!navigator.serviceWorker.controller;

  useEffect(() => {
    let stale = false;
    setConfig(null);
    if (!workspace) {
      return;
    }
    cli
      .workspaceConfig(workspace.id)
      .then((c) => {
        if (!stale) setConfig(c);
      })
      .catch(() => {
        if (!stale) setConfig(null);
      });
    return () => {
      stale = true;
    };
  }, [cli, workspace]);

  async function refreshPorts(): Promise<void> {
    try {
      const list = await cli.listPorts();
      onPortsChanged(list || []);
    } catch {
      // Ignore refresh failures; user still sees current list.
    }
  }

  async function handleOpen(req: {
    port: number;
    name?: string;
    workspace?: string;
    service?: string;
    trustedService?: boolean;
  }): Promise<void> {
    if (!Number.isInteger(req.port) || req.port < 1 || req.port > 65535) {
      onError("Enter a valid port number (1–65535).");
      return;
    }
    setBusy(`open:${req.port}`);
    try {
      const fwd = await cli.openPort(req);
      onPortsChanged([...ports.filter((p) => p.id !== fwd.id), fwd]);
      setPortInput("");
      setNameInput("");
      setPreviewId(fwd.id);
    } catch (err) {
      onError(
        `Opening port ${req.port} was not confirmed (${errorText(err, "unknown error")}). Check active forwards before retrying.`
      );
      await refreshPorts();
    } finally {
      setBusy("");
    }
  }

  async function handleClose(fwd: PortForward): Promise<void> {
    setBusy(`close:${fwd.id}`);
    try {
      await cli.closePort({ id: fwd.id });
      onPortsChanged(ports.filter((p) => p.id !== fwd.id));
      if (previewId === fwd.id) setPreviewId("");
    } catch (err) {
      onError(
        `Closing port ${fwd.port} was not confirmed (${errorText(err, "unknown error")}). Check active forwards before retrying.`
      );
      await refreshPorts();
    } finally {
      setBusy("");
    }
  }

  const activePreview = ports.find((p) => p.id === previewId) || null;
  const previewURL = activePreview
    ? `/_preview/${encodeURIComponent(activePreview.id)}/`
    : "";
  const services = (config?.services || []).filter((s) => s.port > 0);

  return (
    <div className="panel inspector-panel">
      <div className="inspector-head">
        <div>
          <h3>Previews</h3>
          <div className="muted">
            Authorized localhost ports tunneled inside the E2EE connection via{" "}
            <span className="mono">/_preview/&lt;id&gt;/</span>.
          </div>
        </div>
        <button className="btn btn-small" onClick={() => void refreshPorts()}>
          Refresh
        </button>
      </div>

      {!swActive && (
        <div className="banner-info">
          Service worker proxy is not active in this tab. Built PWA builds served over HTTPS or
          localhost enable in-browser <span className="mono">/_preview/</span> requests.
        </div>
      )}

      <form
        className="row preview-form"
        onSubmit={(e) => {
          e.preventDefault();
          void handleOpen({
            port: Number(portInput.trim()),
            name: nameInput.trim() || undefined,
            workspace: workspace?.id,
          });
        }}
      >
        <input
          type="number"
          min={1}
          max={65535}
          value={portInput}
          onChange={(e) => setPortInput(e.target.value)}
          placeholder="Port (e.g. 3000)"
        />
        <input
          value={nameInput}
          onChange={(e) => setNameInput(e.target.value)}
          placeholder="Label (optional)"
        />
        <button className="btn btn-primary btn-small" type="submit" disabled={busy !== ""}>
          Open forward
        </button>
      </form>

      {services.length > 0 && (
        <details open className="diff-card">
          <summary>
            <span>Workspace services (wada.json)</span>
            <span className="muted">{services.length}</span>
          </summary>
          <div className="inspector-rows">
            {services.map((s) => {
              const existing = ports.find(
                (p) => p.port === s.port && (!workspace || p.workspace === workspace.id)
              );
              return (
                <div key={`${s.name}-${s.port}`} className="inspector-row row spread">
                  <div>
                    <strong>{s.name}</strong> <span className="pill">:{s.port}</span>{" "}
                    {config?.trusted && <span className="pill pill-green">trusted</span>}
                  </div>
                  {existing ? (
                    <button
                      className="btn btn-small btn-primary"
                      onClick={() => setPreviewId(existing.id)}
                    >
                      Preview
                    </button>
                  ) : (
                    <button
                      className="btn btn-small"
                      disabled={busy !== ""}
                      onClick={() =>
                        void handleOpen({
                          port: s.port,
                          name: s.name,
                          workspace: workspace?.id,
                          service: s.name,
                          trustedService: !!config?.trusted,
                        })
                      }
                    >
                      Forward
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        </details>
      )}

      <details open className="diff-card">
        <summary>
          <span>Active forwards</span>
          <span className="muted">{ports.length}</span>
        </summary>
        {ports.length === 0 ? (
          <div className="muted pad-sm">No active port forwards.</div>
        ) : (
          <div className="inspector-rows">
            {ports.map((fwd) => (
              <div key={fwd.id} className="inspector-row row spread">
                <div>
                  <strong>{fwd.name || `Port ${fwd.port}`}</strong>{" "}
                  <span className="pill">:{fwd.port}</span>{" "}
                  <span className="pill mono">{fwd.id}</span>
                </div>
                <div className="row">
                  <button
                    className={`btn btn-small ${previewId === fwd.id ? "btn-primary" : ""}`}
                    onClick={() => setPreviewId(fwd.id)}
                  >
                    Preview
                  </button>
                  <button
                    className="btn btn-small btn-danger"
                    disabled={busy === `close:${fwd.id}`}
                    onClick={() => void handleClose(fwd)}
                  >
                    Close
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </details>

      {activePreview && (
        <div className="preview-frame-wrap">
          <div className="row spread preview-frame-bar">
            <span className="mono muted">{previewURL}</span>
            <button className="btn btn-small" onClick={() => setPreviewId("")}>
              Hide preview
            </button>
          </div>
          <iframe
            className="preview-frame"
            title={`Preview ${activePreview.name || activePreview.port}`}
            src={previewURL}
            sandbox="allow-scripts allow-forms allow-modals allow-popups"
          />
        </div>
      )}
    </div>
  );
}
