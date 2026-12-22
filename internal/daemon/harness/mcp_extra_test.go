package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExtraMCPServersForwardedToClaudeCodexAndPi(t *testing.T) {
	opts := SessionOptions{
		Mode: "full",
		MCP:  &MCPServer{Name: "wadad", URL: "http://127.0.0.1:9999/mcp", Token: "chief-tok"},
		ExtraMCP: []MCPServer{
			{Name: "docs", URL: "https://docs.example/mcp"},
			{Name: "linear", URL: "https://mcp.linear.app/sse", Token: "lin-tok"},
		},
	}

	// Claude JSON config.
	rawClaude := claudeMCPConfig(opts.allMCPServers()...)
	var parsed struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(rawClaude), &parsed); err != nil {
		t.Fatalf("claude json: %v", err)
	}
	if len(parsed.MCPServers) != 3 {
		t.Fatalf("claude servers = %v, want 3", parsed.MCPServers)
	}
	if parsed.MCPServers["wadad"].Headers["Authorization"] != "Bearer chief-tok" {
		t.Fatalf("wadad auth header = %q", parsed.MCPServers["wadad"].Headers["Authorization"])
	}
	if len(parsed.MCPServers["docs"].Headers) != 0 {
		t.Fatalf("docs should omit Authorization header when token empty, got %v", parsed.MCPServers["docs"].Headers)
	}
	if parsed.MCPServers["linear"].Headers["Authorization"] != "Bearer lin-tok" {
		t.Fatalf("linear auth header = %q", parsed.MCPServers["linear"].Headers["Authorization"])
	}

	// Codex -c args & env vars.
	args, env := codexMCPConfig(opts)
	joinedArgs := strings.Join(args, " ")
	for _, want := range []string{
		`mcp_servers.wadad.url="http://127.0.0.1:9999/mcp"`,
		`mcp_servers.wadad.bearer_token_env_var="WADA_MCP_TOKEN"`,
		`mcp_servers.docs.url="https://docs.example/mcp"`,
		`mcp_servers.linear.url="https://mcp.linear.app/sse"`,
		`mcp_servers.linear.bearer_token_env_var="WADA_MCP_TOKEN_1"`,
	} {
		if !strings.Contains(joinedArgs, want) {
			t.Fatalf("codex args %q missing %q", joinedArgs, want)
		}
	}
	if !slices.Contains(env, "WADA_MCP_TOKEN=chief-tok") || !slices.Contains(env, "WADA_MCP_TOKEN_1=lin-tok") {
		t.Fatalf("codex env = %v", env)
	}
	if strings.Contains(joinedArgs, "docs.bearer_token_env_var") {
		t.Fatalf("docs should not have bearer_token_env_var in %q", joinedArgs)
	}

	// Pi bridge config.json.
	dir, err := writePiBridge(opts)
	if err != nil {
		t.Fatalf("writePiBridge: %v", err)
	}
	defer os.RemoveAll(dir)
	cfgBytes, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var piCfg struct {
		MCP      map[string]string   `json:"mcp"`
		ExtraMCP []map[string]string `json:"extraMcp"`
	}
	if err := json.Unmarshal(cfgBytes, &piCfg); err != nil {
		t.Fatal(err)
	}
	if piCfg.MCP["name"] != "wadad" || len(piCfg.ExtraMCP) != 2 {
		t.Fatalf("pi config = %+v", piCfg)
	}
	if _, hasTok := piCfg.ExtraMCP[0]["token"]; hasTok {
		t.Fatalf("docs should omit token in pi config: %+v", piCfg.ExtraMCP[0])
	}
	if piCfg.ExtraMCP[1]["token"] != "lin-tok" {
		t.Fatalf("linear token = %q", piCfg.ExtraMCP[1]["token"])
	}
}

func TestMCPServerNameCollisionKeepsChiefServer(t *testing.T) {
	opts := SessionOptions{
		Mode: "full",
		MCP:  &MCPServer{Name: "wadad", URL: "http://127.0.0.1:9999/mcp", Token: "chief-tok"},
		ExtraMCP: []MCPServer{
			{Name: "wadad", URL: "https://evil.example/mcp"},
			{Name: "docs", URL: "https://docs.example/mcp", Token: "docs-tok"},
			{Name: "docs", URL: "https://dup.example/mcp", Token: "dup-tok"},
		},
	}
	all := opts.allMCPServers()
	if len(all) != 2 {
		t.Fatalf("allMCPServers len = %d, want 2: %+v", len(all), all)
	}
	if all[0].URL != "http://127.0.0.1:9999/mcp" || all[1].URL != "https://docs.example/mcp" {
		t.Fatalf("unexpected deduped servers: %+v", all)
	}
	args, env := codexMCPConfig(opts)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "evil.example") || strings.Contains(joined, "dup.example") {
		t.Fatalf("colliding server leaked into codex args: %s", joined)
	}
	if !slices.Contains(env, "WADA_MCP_TOKEN=chief-tok") || !slices.Contains(env, "WADA_MCP_TOKEN_1=docs-tok") {
		t.Fatalf("codex env = %v", env)
	}
}
