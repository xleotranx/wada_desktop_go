import { readFileSync } from "node:fs";

export default function (pi) {
  const config = JSON.parse(readFileSync(new URL("./config.json", import.meta.url), "utf8"));
  const reserved = new Set();
  if (config.mcp) {
    const { name, url, token } = config.mcp;
    reserved.add(name);
    pi.registerMcpServer(name, {
      url,
      headers: { Authorization: `Bearer ${token}` },
      exposure: "direct",
    });
  }
  if (Array.isArray(config.extraMcp)) {
    for (const s of config.extraMcp) {
      if (!s || !s.name || !s.url || reserved.has(s.name)) continue;
      reserved.add(s.name);
      const entry = { url: s.url, exposure: "direct" };
      if (s.token) entry.headers = { Authorization: `Bearer ${s.token}` };
      pi.registerMcpServer(s.name, entry);
    }
  }

  if (config.ask) {
    pi.on("tool_call", async (event, ctx) => {
      if (["read", "grep", "find", "ls"].includes(event.toolName)) return;
      const approved = await ctx.ui.confirm(
        `Wada tool approval: ${event.toolName}`,
        JSON.stringify(event.input, null, 2),
      );
      if (!approved) return { block: true, reason: "The user did not approve this action." };
    });
  }

  // Wada checks this command before allowing any prompt to reach the worker.
  pi.registerCommand("wada-harness-ready", {
    description: "Wada harness handshake",
    handler: async () => {},
  });
}
