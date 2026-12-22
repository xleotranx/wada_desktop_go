package worktrees

import (
	"context"
	"testing"

	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/browser"
	"wada-desktop-go/internal/contract/ports"
	"wada-desktop-go/internal/plugintest"
)

type fakePorts struct {
	calls []string
	url   string
}

func (f *fakePorts) New() kernel.Plugin { return f }
func (*fakePorts) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "fake-ports", Provides: []kernel.Named{ports.ServiceKey}}
}
func (f *fakePorts) Setup(c *kernel.Context) error {
	return kernel.Provide[ports.Service](c, ports.ServiceKey, f)
}
func (f *fakePorts) ListForwards(context.Context) ([]ports.Forward, error) { return nil, nil }
func (f *fakePorts) ForwardService(_ context.Context, ws, svc string, _ int) (string, error) {
	f.calls = append(f.calls, ws+":"+svc)
	return f.url, nil
}

func TestOpenServiceForwardsWhenRemote(t *testing.T) {
	host := &kittest.Host{Data: t.TempDir()}
	ag := plugintest.NewAgent()
	ag.State = agent.Status{State: agent.Ready, RemoteHost: "devbox"}
	ch := &plugintest.Chat{}
	ws := &plugintest.Workspace{Dirs: []string{"/repo"}}
	tb := &plugintest.Tabs{}
	pf := &fakePorts{url: "http://127.0.0.1:49123"}

	var p *Plugin
	h := kerneltest.New(t, host.New, ag.New, ch.New, ws.New, tb.New, pf.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	w := agent.Workspace{ID: "w1", Directory: "/repo"}
	p.openService(w, "web", 5173, "http://localhost:5173")
	h.WaitPosts(1)
	h.Flush()

	if len(pf.calls) != 1 || pf.calls[0] != "w1:web" {
		t.Fatalf("ForwardService calls = %v, want [w1:web]", pf.calls)
	}
	if len(host.Opened) != 1 || host.Opened[0] != "http://127.0.0.1:49123" {
		t.Fatalf("opened URLs = %v, want [http://127.0.0.1:49123] (fallback when %s absent)", host.Opened, browser.PaneKind)
	}
}
