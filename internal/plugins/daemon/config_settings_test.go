package daemon

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/protocol"
)

func TestDefaultsSectionRendersWithProvenance(t *testing.T) {
	host := &kittest.Host{Data: t.TempDir()}
	var p *Plugin
	_ = kerneltest.New(t, host.New, kerneltest.Keep(&p, func() *Plugin { return New().(*Plugin) }))
	p.status = agent.Status{State: agent.Ready}
	cm := true
	p.defaults = defaultsForm{
		loaded:        true,
		scopeKind:     "global",
		instructions:  "Use concise Go.",
		mode:          "ask",
		codemode:      "on",
		disabledTools: "fetch",
		effective: protocol.EffectiveConfig{
			Instructions: "Use concise Go.",
			ModeDefault:  "ask",
			Codemode:     &cm,
			MCPServers:   []protocol.MCPServerConfig{{Name: "docs", URL: "https://docs.example/mcp"}},
			Provenance:   []protocol.ConfigProvenance{{Key: "instructions", ScopeKind: "global", Mode: "override", Summary: "overridden"}},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p.defaultsSection(c)
	}, 720, 720)
	tester.Frame()
	for _, want := range []string{"Instructions", "Behavior", "External MCP Servers", "docs · https://docs.example/mcp", "Effective Provenance"} {
		if !tester.HasText(want) {
			t.Fatalf("defaultsSection missing text %q", want)
		}
	}
	p.resetDefaults()
	if p.defaults.loaded || p.defaults.instructions != "" || p.defaults.scopeKind != "global" {
		t.Fatalf("resetDefaults did not clear state: %+v", p.defaults)
	}
}
