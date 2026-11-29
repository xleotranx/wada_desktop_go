import { readFileSync } from "node:fs";

export default function (pi) {
  const config = JSON.parse(readFileSync(new URL("./config.json", import.meta.url), "utf8"));
  if (config.mcp) {
    const { name, url, token } = config.mcp;
    pi.registerMcpServer(name, {
      url,
      headers: { Authorization: `Bearer ${token}` },
      exposure: "direct",
    });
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
