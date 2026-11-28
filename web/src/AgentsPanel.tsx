import { useEffect, useState } from "react";
import type { AgentProfile, HarnessInfo } from "./client/protocol";
import type { WadaClient } from "./client/wadaClient";

interface AgentsPanelProps {
  cli: WadaClient;
  directory: string;
  profiles: AgentProfile[];
  onReloadProfiles: () => void;
  onError: (msg: string) => void;
}

export function AgentsPanel({ cli, directory, profiles, onReloadProfiles, onError }: AgentsPanelProps) {
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [provider, setProvider] = useState("pig");
  const [model, setModel] = useState("");
  const [effort, setEffort] = useState("");
  const [mode, setMode] = useState("ask");
  const [instructions, setInstructions] = useState("");
  const [saving, setSaving] = useState(false);

  const [harnesses, setHarnesses] = useState<HarnessInfo[]>([]);
  const [addingHarness, setAddingHarness] = useState(false);
  const [hId, setHId] = useState("");
  const [hName, setHName] = useState("");
  const [hBin, setHBin] = useState("");
  const [hArgs, setHArgs] = useState("");
  const [hDesc, setHDesc] = useState("");

  const reloadHarnesses = () => {
    cli.listHarnesses().then(setHarnesses).catch((e) => onError(String(e)));
  };

  useEffect(() => {
    reloadHarnesses();
  }, [cli]);

  const startNew = () => {
    setName("");
    setDescription("");
    setProvider("pig");
    setModel("");
    setEffort("");
    setMode("ask");
    setInstructions("");
    setEditing(true);
  };

  const startEdit = (p: AgentProfile) => {
    setName(p.name);
    setDescription(p.description || "");
    setProvider(p.provider || "pig");
    setModel(p.model?.provider && p.model?.id ? `${p.model.provider}/${p.model.id}` : "");
    setEffort(p.effort || "");
    setMode(p.mode || "ask");
    setInstructions(p.instructions || "");
    setEditing(true);
  };

  const handleSaveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setSaving(true);
    try {
      const [mProv, mId] = model.trim().includes("/") ? model.trim().split("/", 2) : ["", ""];
      await cli.saveProfile({
        name: name.trim(),
        description: description.trim() || undefined,
        provider: provider.trim() || undefined,
        model: mProv && mId ? { provider: mProv, id: mId, variant: effort.trim() || undefined } : undefined,
        effort: effort.trim() || undefined,
        mode: mode.trim() || undefined,
        instructions: instructions.trim() || undefined,
      });
      setEditing(false);
      onReloadProfiles();
    } catch (err) {
      onError(String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteProfile = async (profileName: string) => {
    try {
      await cli.deleteProfile(profileName);
      onReloadProfiles();
    } catch (err) {
      onError(String(err));
    }
  };

  const handleSaveHarness = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!hId.trim() || !hBin.trim()) return;
    try {
      await cli.saveHarness({
        id: hId.trim(),
        name: hName.trim() || undefined,
        binary: hBin.trim(),
        args: hArgs.trim() ? hArgs.trim().split(/\s+/) : undefined,
        description: hDesc.trim() || undefined,
      });
      setAddingHarness(false);
      setHId("");
      setHName("");
      setHBin("");
      setHArgs("");
      setHDesc("");
      reloadHarnesses();
    } catch (err) {
      onError(String(err));
    }
  };

  const handleDeleteHarness = async (id: string) => {
    try {
      await cli.deleteHarness(id);
      reloadHarnesses();
    } catch (err) {
      onError(String(err));
    }
  };

  const builtinHarnessIds = new Set(["pig", "claude", "codex", "opencode", "gemini"]);

  return (
    <div className="panel" style={{ display: "flex", flexDirection: "column", gap: 20 }}>
      <section>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 10 }}>
          <div>
            <strong>Agent Profiles</strong>
            {directory && <span style={{ opacity: 0.65, marginLeft: 8, fontSize: 12 }}>{directory}</span>}
          </div>
          {!editing && (
            <button className="btn" onClick={startNew}>
              New Profile
            </button>
          )}
        </div>

        {editing && (
          <form onSubmit={handleSaveProfile} style={{ display: "flex", flexDirection: "column", gap: 8, marginBottom: 14 }}>
            <input placeholder="Name (e.g. reviewer)" value={name} onChange={(e) => setName(e.target.value)} required />
            <input placeholder="Description" value={description} onChange={(e) => setDescription(e.target.value)} />
            <div style={{ display: "flex", gap: 8 }}>
              <input placeholder="Harness (pig, claude, codex...)" value={provider} onChange={(e) => setProvider(e.target.value)} style={{ flex: 1 }} />
              <select value={mode} onChange={(e) => setMode(e.target.value)}>
                <option value="ask">ask</option>
                <option value="full">full</option>
              </select>
            </div>
            <div style={{ display: "flex", gap: 8 }}>
              <input placeholder="Model (provider/id, optional)" value={model} onChange={(e) => setModel(e.target.value)} style={{ flex: 1 }} />
              <input placeholder="Effort (low, medium, high)" value={effort} onChange={(e) => setEffort(e.target.value)} style={{ flex: 1 }} />
            </div>
            <textarea rows={3} placeholder="Opening instructions" value={instructions} onChange={(e) => setInstructions(e.target.value)} />
            <div style={{ display: "flex", gap: 8 }}>
              <button type="submit" className="btn primary" disabled={saving}>
                {saving ? "Saving..." : "Save Profile"}
              </button>
              <button type="button" className="btn" onClick={() => setEditing(false)}>
                Cancel
              </button>
            </div>
          </form>
        )}

        {profiles.length === 0 ? (
          <p style={{ opacity: 0.7 }}>No agent profiles configured yet.</p>
        ) : (
          <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
            {profiles.map((p) => (
              <div key={p.name} style={{ display: "flex", justifyContent: "space-between", alignItems: "center", padding: 10, borderRadius: 8, border: "1px solid var(--border, #333)" }}>
                <div>
                  <div>
                    <strong>{p.name}</strong>{" "}
                    <span style={{ opacity: 0.7, fontSize: 12 }}>
                      {p.provider || "pig"}
                      {p.model?.provider && p.model?.id ? ` · ${p.model.provider}/${p.model.id}` : ""}
                      {p.effort ? ` (${p.effort})` : ""}
                      {p.mode ? ` · ${p.mode}` : ""}
                      {p.source === "project" ? " · wada.json" : ""}
                    </span>
                  </div>
                  {p.description && <div style={{ opacity: 0.75, fontSize: 12 }}>{p.description}</div>}
                </div>
                {p.source === "user" && (
                  <div style={{ display: "flex", gap: 6 }}>
                    <button className="btn" onClick={() => startEdit(p)}>Edit</button>
                    <button className="btn" onClick={() => handleDeleteProfile(p.name)}>Delete</button>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      <section>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 10 }}>
          <strong>Harnesses (Built-in & Custom ACP)</strong>
          {!addingHarness && (
            <button className="btn" onClick={() => setAddingHarness(true)}>
              Add ACP Harness
            </button>
          )}
        </div>

        {addingHarness && (
          <form onSubmit={handleSaveHarness} style={{ display: "flex", flexDirection: "column", gap: 8, marginBottom: 14 }}>
            <div style={{ display: "flex", gap: 8 }}>
              <input placeholder="ID (e.g. my-acp)" value={hId} onChange={(e) => setHId(e.target.value)} required style={{ flex: 1 }} />
              <input placeholder="Display name" value={hName} onChange={(e) => setHName(e.target.value)} style={{ flex: 1 }} />
            </div>
            <div style={{ display: "flex", gap: 8 }}>
              <input placeholder="Binary (e.g. my-agent)" value={hBin} onChange={(e) => setHBin(e.target.value)} required style={{ flex: 1 }} />
              <input placeholder="Args (space-separated)" value={hArgs} onChange={(e) => setHArgs(e.target.value)} style={{ flex: 1 }} />
            </div>
            <input placeholder="Description" value={hDesc} onChange={(e) => setHDesc(e.target.value)} />
            <div style={{ display: "flex", gap: 8 }}>
              <button type="submit" className="btn primary">Save Harness</button>
              <button type="button" className="btn" onClick={() => setAddingHarness(false)}>Cancel</button>
            </div>
          </form>
        )}

        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          {harnesses.map((h) => (
            <div key={h.id} style={{ display: "flex", justifyContent: "space-between", alignItems: "center", padding: 8, borderRadius: 8, border: "1px solid var(--border, #333)" }}>
              <div>
                <strong>{h.name || h.id}</strong>{" "}
                <span style={{ opacity: 0.7, fontSize: 12 }}>
                  ({h.id} · {h.kind} · {h.available ? "available" : "unavailable"})
                </span>
              </div>
              {!builtinHarnessIds.has(h.id) && (
                <button className="btn" onClick={() => handleDeleteHarness(h.id)}>Remove</button>
              )}
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
