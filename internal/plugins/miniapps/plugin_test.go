package miniapps

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/hako/miniapp"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"wada-desktop-go/internal/contract/chat"
	contract "wada-desktop-go/internal/contract/miniapps"
	"wada-desktop-go/internal/plugintest"
)

type fakeMiniApps struct {
	mu       sync.Mutex
	apps     map[string]contract.App
	stateErr error
	saved    []json.RawMessage
}

func (f *fakeMiniApps) New() kernel.Plugin { return f }
func (*fakeMiniApps) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "fake-miniapps", Provides: []kernel.Named{contract.ServiceKey}}
}
func (f *fakeMiniApps) Setup(c *kernel.Context) error {
	return kernel.Provide[contract.Service](c, contract.ServiceKey, f)
}
func (f *fakeMiniApps) ListMiniApps(_ context.Context, ws string) ([]contract.App, error) {
	var out []contract.App
	for _, a := range f.apps {
		if a.Workspace == ws && !a.Archived {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeMiniApps) GetMiniApp(_ context.Context, id string) (contract.App, error) {
	return f.apps[id], nil
}
func (f *fakeMiniApps) UpsertMiniApp(_ context.Context, id, ws, sess, title, src, _ string, _ bool) (contract.UpsertResult, error) {
	a := contract.App{ID: id, Workspace: ws, Session: sess, Title: title, Source: src, Revision: 1}
	f.apps[id] = a
	return contract.UpsertResult{App: &a}, nil
}
func (f *fakeMiniApps) SetMiniAppState(_ context.Context, id string, state json.RawMessage) (contract.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateErr != nil {
		return contract.App{}, f.stateErr
	}
	f.saved = append(f.saved, append(json.RawMessage(nil), state...))
	a := f.apps[id]
	a.State = state
	a.Revision++
	f.apps[id] = a
	return a, nil
}

func (f *fakeMiniApps) saves() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]json.RawMessage(nil), f.saved...)
}
func (f *fakeMiniApps) DeleteMiniApp(_ context.Context, id string) error {
	delete(f.apps, id)
	return nil
}
func (f *fakeMiniApps) QueryMiniApp(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"rows":[]}`), nil
}

func TestMiniAppsOpenAndRenderNativeUI(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{}
	svc := &fakeMiniApps{
		apps: map[string]contract.App{
			"a1": {
				ID:        "a1",
				Workspace: "w1",
				Session:   "s1",
				Title:     "Counter",
				Source:    "root = App(\"Counter\", [Text(\"Hello native Hako!\")])\n",
				State:     json.RawMessage(`{}`),
				Revision:  1,
			},
		},
	}

	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	p.onOpen(svc.apps["a1"])
	h.Flush()

	if len(fakeTabs.Opened) != 1 || fakeTabs.Opened[0] != contract.PaneKind+" a1 /repo" {
		t.Fatalf("Opened = %v, want [%s a1 /repo]", fakeTabs.Opened, contract.PaneKind)
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, fakeTabs.Current)
	}, 640, 480)
	tester.Frame()
	if !tester.HasText("Hello native Hako!") {
		t.Fatal("expected rendered Hako OpenUI text 'Hello native Hako!'")
	}
}

func waitFor(t *testing.T, h *kerneltest.Harness, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		h.Flush()
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStateSavesAreDebouncedAndRetriedAfterFailure(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{}
	svc := &fakeMiniApps{apps: map[string]contract.App{
		"a1": {ID: "a1", Workspace: "w1", Session: "s1", Title: "Counter", Source: "root = App(\"Counter\", [Text(\"Hello\")])\n", State: json.RawMessage(`{}`), Revision: 1},
	}}
	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()

	entry := &appEntry{
		meta:      contract.App{ID: "a1"},
		app:       miniapp.New(entryHost{p: p, id: "a1"}, map[string]any{"x": float64(2)}),
		lastState: json.RawMessage(`{"x":1}`),
	}
	p.apps["a1"] = entry
	entryHost{p: p, id: "a1"}.Changed()
	h.Flush()
	if !entry.dirty || string(entry.lastState) != `{"x":1}` || len(svc.saves()) != 0 {
		t.Fatalf("Changed snapshotted or saved early: dirty=%v last=%s saves=%q", entry.dirty, entry.lastState, svc.saves())
	}
	waitFor(t, h, "the debounced save", func() bool { return len(svc.saves()) == 1 })
	if got := string(svc.saves()[0]); got != `{"x":2}` {
		t.Fatalf("saved %s, want {\"x\":2}", got)
	}

	// A failed save keeps the state dirty and restores the last saved copy so a retry sends it.
	svc.mu.Lock()
	svc.stateErr = errors.New("disk full")
	svc.mu.Unlock()
	entry.app = miniapp.New(entryHost{p: p, id: "a1"}, map[string]any{"x": float64(3)})
	entry.dirty = true
	p.flushSave("a1", -1)
	waitFor(t, h, "the failed save", func() bool { return entry.saveErr != "" })
	if !entry.dirty || string(entry.lastState) != `{"x":2}` {
		t.Fatalf("after failure: dirty=%v last=%s", entry.dirty, entry.lastState)
	}
	svc.mu.Lock()
	svc.stateErr = nil
	svc.mu.Unlock()
	p.flushSave("a1", -1)
	waitFor(t, h, "the retried save", func() bool { return len(svc.saves()) == 2 })
	if got := string(svc.saves()[1]); got != `{"x":3}` {
		t.Fatalf("retried save %s, want {\"x\":3}", got)
	}
}
