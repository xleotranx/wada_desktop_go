package sessiondebug

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/contract/chat"
	contract "wada-desktop-go/internal/contract/sessiondebug"
	"wada-desktop-go/internal/plugintest"
)

type fakeDebug struct {
	insp contract.Inspection
}

func (f *fakeDebug) New() kernel.Plugin { return f }
func (*fakeDebug) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "fake-debug", Provides: []kernel.Named{contract.ServiceKey}}
}
func (f *fakeDebug) Setup(c *kernel.Context) error {
	return kernel.Provide[contract.Service](c, contract.ServiceKey, f)
}
func (f *fakeDebug) SearchMessages(context.Context, string, string, string, int) ([]contract.SearchHit, error) {
	return nil, nil
}
func (f *fakeDebug) InspectSession(context.Context, string) (contract.Inspection, error) {
	return f.insp, nil
}

func TestSessionDebugRendersSnapshot(t *testing.T) {
	host := &kittest.Host{Data: t.TempDir()}
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeTabs := &plugintest.Tabs{}
	svc := &fakeDebug{insp: contract.Inspection{
		Session:      "s1",
		Model:        "anthropic/claude",
		Mode:         "ask",
		SystemPrompt: "Be concise.",
		DirectTools:  []string{"read", "codemode"},
		Tasks:        []contract.InspectedTask{{ID: "1", Kind: "turn", Status: "running"}},
	}}
	var p *Plugin
	h := kerneltest.New(t, host.New, fakeChat.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	p.openCurrent()
	h.WaitPosts(1)
	h.Flush()

	if len(fakeTabs.Opened) != 1 || fakeTabs.Opened[0] != contract.PaneKind+" s1 /repo" {
		t.Fatalf("Opened = %v", fakeTabs.Opened)
	}
	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, fakeTabs.Current)
	}, 640, 600)
	tester.Frame()
	if !tester.HasText("Be concise.") || !tester.HasText("anthropic/claude") {
		t.Fatal("expected prompt and model in rendered Session Info pane")
	}
}
