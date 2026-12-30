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
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	contract "wada-desktop-go/internal/contract/miniapps"
	"wada-desktop-go/internal/contract/tabs"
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
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contract.App
	for _, a := range f.apps {
		if a.Workspace == ws && !a.Archived {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeMiniApps) GetMiniApp(_ context.Context, id string) (contract.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apps[id], nil
}
func (f *fakeMiniApps) UpsertMiniApp(_ context.Context, id, ws, sess, title, src, _ string, _ bool) (contract.UpsertResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	f.mu.Lock()
	defer f.mu.Unlock()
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

func TestMiniAppsCommandEndActionAndListPane(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{Current: tabs.Tab{ID: "c1", Kind: tabs.Conversation, Session: "s1", Folder: "/repo"}}
	svc := &fakeMiniApps{
		apps: map[string]contract.App{
			"a1": {
				ID:        "a1",
				Workspace: "wks:/repo",
				Session:   "s1",
				Title:     "Counter",
				Source:    "root = App(\"Counter\", [Text(\"Hello\")])\n",
				Revision:  2,
				UpdatedAt: time.Now().UnixMilli(),
			},
		},
	}

	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	if got := p.tabTitle(""); got != "Mini-Apps" {
		t.Fatalf("tabTitle(\"\") = %q, want Mini-Apps", got)
	}

	var cmdFound, endFound bool
	for _, e := range kernel.Items(h, kernel.Commands) {
		if e.ID == "miniapps.show" {
			cmdFound = true
			if e.Value.Enabled != nil && !e.Value.Enabled() {
				t.Fatal("miniapps.show command disabled unexpectedly")
			}
			e.Value.Run()
		}
	}
	if !cmdFound {
		t.Fatal("missing miniapps.show command")
	}
	for _, e := range kernel.Items(h, tabs.EndActions) {
		if e.ID == "miniapps.show" {
			endFound = true
			e.Value.Run()
		}
	}
	if !endFound {
		t.Fatal("missing miniapps.show tab end action")
	}
	if len(fakeTabs.Opened) != 2 || fakeTabs.Opened[0] != contract.PaneKind+"  /repo" || fakeTabs.Opened[1] != contract.PaneKind+"  /repo" {
		t.Fatalf("Opened = %v, want two list opens for /repo", fakeTabs.Opened)
	}

	listTab := tabs.Tab{ID: "list", Kind: tabs.Pane, Pane: contract.PaneKind, Ref: "", Folder: "/repo"}
	p.showTab(listTab)
	waitFor(t, h, "mini-apps list loaded", func() bool {
		st := p.lists["wks:/repo"]
		return st != nil && st.loaded && len(st.apps) == 1
	})

	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, listTab)
	}, 640, 480)
	tester.Frame()
	if !tester.HasText("Counter") {
		t.Fatalf("list pane missing Counter: %q", tester.Texts())
	}

	if err := tester.Click("Open"); err != nil {
		t.Fatalf("Open click failed: %v (texts: %q)", err, tester.Texts())
	}
	h.Flush()
	if got := fakeTabs.Opened[len(fakeTabs.Opened)-1]; got != contract.PaneKind+" a1 /repo" {
		t.Fatalf("last Opened = %q, want %q", got, contract.PaneKind+" a1 /repo")
	}

	if err := tester.Click("Delete"); err != nil {
		t.Fatalf("Delete click failed: %v (texts: %q)", err, tester.Texts())
	}
	waitFor(t, h, "mini-app deleted and list refreshed", func() bool {
		st := p.lists["wks:/repo"]
		return st != nil && st.loaded && len(st.apps) == 0
	})
	tester.Frame()
	if !tester.HasText("No mini-apps in this workspace yet. Ask the agent to create one, or use /miniapp in chat.") {
		t.Fatalf("empty state text missing: %q", tester.Texts())
	}
}

func TestMiniAppsEmptyState(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{Current: tabs.Tab{ID: "c1", Kind: tabs.Conversation, Session: "s1", Folder: "/repo"}}
	svc := &fakeMiniApps{apps: map[string]contract.App{}}

	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	listTab := tabs.Tab{ID: "list", Kind: tabs.Pane, Pane: contract.PaneKind, Ref: "", Folder: "/repo"}
	p.showTab(listTab)
	waitFor(t, h, "empty mini-apps list loaded", func() bool {
		st := p.lists["wks:/repo"]
		return st != nil && st.loaded
	})

	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, listTab)
	}, 640, 480)
	tester.Frame()
	if !tester.HasText("No mini-apps in this workspace yet. Ask the agent to create one, or use /miniapp in chat.") {
		t.Fatalf("empty state text missing: %q", tester.Texts())
	}
}

func TestMiniAppsReloadsWhenBackendBecomesReady(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeAgent.State = agent.Status{State: agent.Down}
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{Current: tabs.Tab{ID: "c1", Kind: tabs.Conversation, Session: "s1", Folder: "/repo"}}
	svc := &fakeMiniApps{apps: map[string]contract.App{}}

	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()

	// Backend transitions to Ready after workspace/chat were already known.
	svc.mu.Lock()
	svc.apps["a1"] = contract.App{
		ID:        "a1",
		Workspace: "wks:/repo",
		Session:   "s1",
		Title:     "Late App",
		Source:    "root = App(\"Late App\", [Text(\"Hi\")])\n",
		Revision:  1,
	}
	svc.mu.Unlock()
	fakeAgent.State = agent.Status{State: agent.Ready, Attempt: 1}
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 1})

	waitFor(t, h, "mini-apps reloaded on Ready", func() bool {
		apps := p.workApps()
		return len(apps) == 1 && apps[0].Title == "Late App"
	})

	listTab := tabs.Tab{ID: "list", Kind: tabs.Pane, Pane: contract.PaneKind, Ref: "", Folder: "/repo"}
	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, listTab)
	}, 640, 480)
	tester.Frame()
	if !tester.HasText("Late App") {
		t.Fatalf("list pane missing Late App: %q", tester.Texts())
	}

	// Subsequent Ready with a new attempt forces another reload.
	svc.mu.Lock()
	svc.apps["a2"] = contract.App{
		ID:        "a2",
		Workspace: "wks:/repo",
		Session:   "s1",
		Title:     "Second App",
		Source:    "root = App(\"Second App\", [Text(\"Hi\")])\n",
		Revision:  1,
	}
	svc.mu.Unlock()
	fakeAgent.State = agent.Status{State: agent.Ready, Attempt: 2}
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 2})

	waitFor(t, h, "mini-apps reloaded on second Ready", func() bool {
		return len(p.workApps()) == 2
	})
}

func TestMiniAppsArchivedOpenPaneShowsDeletedMessage(t *testing.T) {
	fakeAgent := plugintest.NewAgent()
	fakeChat := &plugintest.Chat{Conv: chat.Conversation{Session: "s1", Directory: "/repo"}}
	fakeWS := &plugintest.Workspace{Dirs: []string{"/repo"}}
	fakeTabs := &plugintest.Tabs{}
	app := contract.App{
		ID:        "a1",
		Workspace: "wks:/repo",
		Session:   "s1",
		Title:     "Counter",
		Source:    "root = App(\"Counter\", [Text(\"Hello\")])\n",
		State:     json.RawMessage(`{}`),
		Revision:  1,
	}
	svc := &fakeMiniApps{apps: map[string]contract.App{"a1": app}}

	var p *Plugin
	h := kerneltest.New(t, fakeAgent.New, fakeChat.New, fakeWS.New, fakeTabs.New, svc.New,
		kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))

	p.onOpen(app)
	h.Flush()

	archived := app
	archived.Archived = true
	p.onUpdated(archived)
	h.Flush()

	tester := ui.NewTester(func(c *ui.Context) {
		p.renderPane(c, fakeTabs.Current)
	}, 640, 480)
	tester.Frame()
	if !tester.HasText("Mini-app was deleted.") {
		t.Fatalf("expected deleted message, got: %q", tester.Texts())
	}
	if tester.HasText("Loading mini-app…") {
		t.Fatalf("archived pane should not show loading: %q", tester.Texts())
	}
}
