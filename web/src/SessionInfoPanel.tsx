import { useEffect, useRef, useState } from "react";
import type { SessionInspection } from "./client/protocol";
import type { WadaClient } from "./client/wadaClient";

function errorText(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

/**
 * SessionInfoPanel renders a read-only inspection of the active session:
 * prompt, context breakdown, direct vs callable tools, config provenance,
 * and live durable tasks.
 */
export function SessionInfoPanel({
  cli,
  sessionId,
  onError,
}: {
  cli: WadaClient;
  sessionId: string;
  onError: (msg: string) => void;
}) {
  const [info, setInfo] = useState<SessionInspection | null>(null);
  const [loading, setLoading] = useState(false);
  const [copied, setCopied] = useState(false);
  const reqGenRef = useRef(0);

  async function load(): Promise<void> {
    const gen = ++reqGenRef.current;
    if (!sessionId) {
      setInfo(null);
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const res = await cli.inspectSession(sessionId);
      if (gen === reqGenRef.current) setInfo(res);
    } catch (err) {
      if (gen === reqGenRef.current) {
        setInfo(null);
        onError(`Session info: ${errorText(err, "failed to load")}`);
      }
    } finally {
      if (gen === reqGenRef.current) setLoading(false);
    }
  }

  useEffect(() => {
    setCopied(false);
    setInfo(null);
    void load();
    return () => {
      reqGenRef.current++;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cli, sessionId]);

  async function copyPrompt(): Promise<void> {
    if (!info?.systemPrompt) return;
    try {
      await navigator.clipboard.writeText(info.systemPrompt);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      onError("Could not copy system prompt to clipboard.");
    }
  }

  if (!sessionId) {
    return (
      <div className="panel">
        <p className="muted pad">Select a session to inspect its prompt, tools, and config.</p>
      </div>
    );
  }

  const modelLabel = [info?.model?.provider, info?.model?.id, info?.model?.variant]
    .filter(Boolean)
    .join(" / ");

  return (
    <div className="panel inspector-panel">
      <div className="inspector-head">
        <div>
          <h3>Session Info</h3>
          <div className="muted">{info?.title || sessionId}</div>
        </div>
        <button className="btn btn-small" disabled={loading} onClick={() => void load()}>
          {loading ? "Refreshing…" : "Refresh"}
        </button>
      </div>

      {!info ? (
        <p className="muted pad">{loading ? "Loading session info…" : "No inspection data available."}</p>
      ) : (
        <div className="inspector-stack">
          <details open className="diff-card">
            <summary>
              <span>Overview</span>
              <span className="muted">{info.mode || "default"}</span>
            </summary>
            <div className="kv-grid">
              <div className="kv-label">Session</div>
              <div className="kv-val mono">{info.session}</div>
              <div className="kv-label">Directory</div>
              <div className="kv-val mono">{info.directory || "—"}</div>
              <div className="kv-label">Model</div>
              <div className="kv-val">{modelLabel || "—"}</div>
              <div className="kv-label">Mode</div>
              <div className="kv-val">{info.mode || "—"}</div>
              <div className="kv-label">Cost</div>
              <div className="kv-val">{info.cost !== undefined ? `$${info.cost.toFixed(4)}` : "—"}</div>
              <div className="kv-label">Tokens</div>
              <div className="kv-val">
                ~{info.estimatedTokens ?? 0} total (prompt ~{info.systemPromptTokens ?? 0})
              </div>
              <div className="kv-label">Entries / Messages</div>
              <div className="kv-val">
                {info.entryCount ?? 0} / {info.messageCount ?? 0}
              </div>
              {info.scheduling && (
                <>
                  <div className="kv-label">Scheduling</div>
                  <div className="kv-val">{info.scheduling}</div>
                </>
              )}
            </div>
          </details>

          <details className="diff-card">
            <summary>
              <span>System Prompt</span>
              <span className="muted">~{info.systemPromptTokens ?? 0} tokens</span>
            </summary>
            <div className="row card-actions">
              <button
                className="btn btn-small"
                disabled={!info.systemPrompt}
                onClick={() => void copyPrompt()}
              >
                {copied ? "Copied" : "Copy System Prompt"}
              </button>
            </div>
            <pre className="diff-patch">{info.systemPrompt || "(empty)"}</pre>
          </details>

          <details open className="diff-card">
            <summary>
              <span>Tools</span>
              <span className="muted">
                {info.directTools?.length ?? 0} direct · {info.callableTools?.length ?? 0} Code Mode
              </span>
            </summary>
            <div className="tool-groups">
              <div>
                <div className="kv-label">Direct tools</div>
                <div className="row wrap">
                  {info.directTools?.length ? (
                    info.directTools.map((t) => (
                      <span key={t} className="pill">
                        {t}
                      </span>
                    ))
                  ) : (
                    <span className="muted">None</span>
                  )}
                </div>
              </div>
              <div>
                <div className="kv-label">Callable inside Code Mode</div>
                <div className="row wrap">
                  {info.callableTools?.length ? (
                    info.callableTools.map((t) => (
                      <span key={t} className="pill">
                        {t}
                      </span>
                    ))
                  ) : (
                    <span className="muted">None</span>
                  )}
                </div>
              </div>
            </div>
          </details>

          <details open className="diff-card">
            <summary>
              <span>Config Provenance</span>
              <span className="muted">{info.config?.length ?? 0} entries</span>
            </summary>
            {info.config?.length ? (
              <div className="inspector-rows">
                {info.config.map((p, idx) => (
                  <div key={`${p.key}-${p.scopeKind}-${idx}`} className="inspector-row">
                    <div>
                      <strong>{p.key}</strong>{" "}
                      <span className="pill">{p.scopeKind}</span>{" "}
                      <span className="pill">{p.mode}</span>
                      {p.scopeId && <span className="muted"> {p.scopeId}</span>}
                    </div>
                    {p.summary && <div className="muted">{p.summary}</div>}
                  </div>
                ))}
              </div>
            ) : (
              <div className="muted pad-sm">No scoped config overrides applied.</div>
            )}
          </details>

          <details open className="diff-card">
            <summary>
              <span>Durable Tasks</span>
              <span className="muted">{info.tasks?.length ?? 0} tasks</span>
            </summary>
            {info.tasks?.length ? (
              <div className="inspector-rows">
                {info.tasks.map((t) => (
                  <div key={t.id} className="inspector-row">
                    <span className="mono">{t.id}</span>{" "}
                    <span className="pill">{t.kind}</span>{" "}
                    <span className="pill">{t.status}</span>
                  </div>
                ))}
              </div>
            ) : (
              <div className="muted pad-sm">No durable tasks recorded.</div>
            )}
          </details>

          <details className="diff-card">
            <summary>
              <span>Context Breakdown</span>
              <span className="muted">{info.messages?.length ?? 0} messages</span>
            </summary>
            {info.messages?.length ? (
              <div className="inspector-rows">
                {info.messages.map((m) => (
                  <div key={m.index} className="inspector-row">
                    <div>
                      <span className="pill">#{m.index}</span>{" "}
                      <strong>{m.role}</strong>{" "}
                      <span className="muted">
                        ~{m.estimatedTokens} tok · {m.chars} chars
                      </span>
                    </div>
                    {m.preview && <div className="muted msg-preview">{m.preview}</div>}
                  </div>
                ))}
              </div>
            ) : (
              <div className="muted pad-sm">No messages in transcript.</div>
            )}
          </details>
        </div>
      )}
    </div>
  );
}
