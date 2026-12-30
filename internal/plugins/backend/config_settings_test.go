package backend

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/agent"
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
		effective: dto.EffectiveConfig{
			Instructions: "Use concise Go.",
			ModeDefault:  "ask",
			Codemode:     &cm,
			Provenance:   []dto.ConfigProvenance{{Key: "instructions", ScopeKind: "global", Mode: "override", Summary: "overridden"}},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p.defaultsSection(c)
	}, 720, 720)
	tester.Frame()
	for _, want := range []string{"Instructions", "Behavior", "Effective Provenance"} {
		if !tester.HasText(want) {
			t.Fatalf("defaultsSection missing text %q", want)
		}
	}
	p.resetDefaults()
	if p.defaults.loaded || p.defaults.instructions != "" || p.defaults.scopeKind != "global" {
		t.Fatalf("resetDefaults did not clear state: %+v", p.defaults)
	}
}
