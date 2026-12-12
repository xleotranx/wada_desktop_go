package filechanges

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/tabs"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
)

func start(t *testing.T) (*kerneltest.Harness, *Plugin, *plugintest.Agent, *plugintest.Chat) {
	t.Helper()
	a := plugintest.NewAgent()
	a.Changed["s1"] = []agent.FileChange{
		{Path: "cmd/main.go", Added: 3, Removed: 1, Patch: "--- a/cmd/main.go\n+++ b/cmd/main.go\n@@ -1,2 +1,4 @@\n package main\n-var x = 1\n+var x = 2\n"},
		{Path: "README.md", Status: agent.FileAdded, Added: 12},
		{Path: "old.go", Status: agent.FileDeleted, Removed: 2},
	}
	chat := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t, a.New, chat.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()
	return h, p, a, chat
}

func panel(p *Plugin) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(268).Children(func() { p.panelView(c) })
	}, 268, 900)
}

func TestOpeningAConversationShowsItsFilesAndDiffs(t *testing.T) {
	h, p, a, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	if a.Called("messages ") != 0 {
		t.Fatal("file changes fetched command history")
	}
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3 files", "+15", "−3", "main.go", "cmd", "README.md", "A", "D"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is missing: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("cmd/main.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+var x = 2") || !tt.HasText("@@ -1,2 +1,4 @@") || tt.HasText("+++ b/cmd/main.go") {
		t.Fatalf("diff %q", tt.Texts())
	}
	// Another frame keeps identity and expansion stable.
	tt.Frame()
	if err := tt.Click("cmd/main.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("+var x = 2") {
		t.Fatal("diff did not collapse")
	}
	// Expansion belongs to this conversation, even if another has the same path.
	if err := tt.Click("cmd/main.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.Changed["s2"] = a.Changed["s1"]
	ctl.Open(agent.Session{ID: "s2"})
	h.Flush()
	tt.Frame()
	if tt.HasText("+var x = 2") {
		t.Fatal("a diff stayed expanded across navigation")
	}
	ctl.NewChat("")
	h.Flush()
	if p.changes != nil || len(p.open) != 0 {
		t.Fatal("file changes outlived their conversation")
	}
	for _, e := range kernel.Items(h, chat.Work) {
		if e.Value.Shown() {
			t.Fatal("new chat shows a file changes section")
		}
	}
}

func TestCollapsingTheFileListKeepsSummaryAndRestoresOpenDiffs(t *testing.T) {
	h, p, _, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if tt.HasText("main.go") || !tt.HasText("3 files") || !tt.HasText("+15") || !tt.HasText("−3") {
		t.Fatalf("list should start collapsed with its summary visible: %q", tt.Texts())
	}
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("cmd/main.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Collapse file list"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("main.go") || tt.HasText("+var x = 2") || !tt.HasText("3 files") || !tt.HasText("+15") || !tt.HasText("−3") {
		t.Fatalf("collapsed list: %q", tt.Texts())
	}
	// The summary remains focused; Space reopens it without losing a file's state.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !tt.HasText("main.go") || !tt.HasText("+var x = 2") {
		t.Fatalf("reopened list: %q", tt.Texts())
	}
}

func TestExpandAndCollapseAllDiffsSurviveRefresh(t *testing.T) {
	h, p, a, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Expand all diffs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+var x = 2") || !tt.HasText("No diff to show") {
		t.Fatalf("expanded diffs: %q", tt.Texts())
	}
	// A refreshed result can reorder files and add a file with the same name.
	a.Changed["s1"] = append([]agent.FileChange{{Path: "other/main.go", Patch: "+new file"}}, a.Changed["s1"]...)
	if err := tt.Click("Refresh file changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if !tt.HasText("+var x = 2") || tt.HasText("+new file") || !tt.HasText("4 files") {
		t.Fatalf("refreshed diffs: %q", tt.Texts())
	}
	if err := tt.Click("Expand all diffs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+new file") {
		t.Fatalf("new diff: %q", tt.Texts())
	}
	if err := tt.Click("Collapse all diffs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("+var x = 2") || tt.HasText("+new file") || tt.HasText("No diff to show") || !tt.HasText("main.go") {
		t.Fatalf("collapsed diffs: %q", tt.Texts())
	}
}

func TestTurnsRefreshOnlyTheOpenConversationsChanges(t *testing.T) {
	h, p, a, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	reads := a.Called("changes s1")
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnSucceeded, Session: "other"}})
	h.Flush()
	if a.Called("changes s1") != reads {
		t.Fatal("an unrelated turn refreshed the changes")
	}
	a.Changed["s1"] = a.Changed["s1"][:1]
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnSucceeded, Session: "s1"}})
	h.Flush()
	if len(p.changes) != 1 {
		t.Fatalf("changes %+v", p.changes)
	}
}

func TestFailedRefreshKeepsFilesUntilASuccessfulEmptyResult(t *testing.T) {
	h, p, a, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	a.Fail["Changes"] = errors.New("offline")
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnFailed, Session: "s1"}})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Couldn’t load file changes") || !tt.HasText("main.go") || tt.HasText("No file changes") {
		t.Fatalf("failed refresh: %q", tt.Texts())
	}
	delete(a.Fail, "Changes")
	a.Changed["s1"] = nil
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnInterrupted, Session: "s1"}})
	h.Flush()
	tt.Frame()
	if !tt.HasText("No file changes") || tt.HasText("main.go") || tt.HasText("Couldn’t load file changes") {
		t.Fatalf("empty refresh: %q", tt.Texts())
	}
}

func TestChangesAreReadAgainOnceTheBackendConnects(t *testing.T) {
	h, p, a, ctl := start(t)
	a.Fail["Changes"] = errors.New("the agent is not connected")
	ctl.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if !tt.HasText("Couldn’t load file changes") || tt.HasText("No file changes") {
		t.Fatalf("failed initial read: %q", tt.Texts())
	}
	delete(a.Fail, "Changes")
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 2})
	h.Flush()
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("main.go") || tt.HasText("Couldn’t load file changes") {
		t.Fatalf("reconnected: %q", tt.Texts())
	}
}

func TestAFailedGitRefreshKeepsTheLastKnownFiles(t *testing.T) {
	dir := repository(t)
	writeFile(t, dir, "tracked.txt", "before\n")
	testGit(t, dir, "add", ".")
	testGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--quiet", "-m", "initial")
	writeFile(t, dir, "tracked.txt", "after\n")
	h, p, _, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1", Directory: dir})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Change source"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Uncommitted Git changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The repository goes away under the app; the last known files stay.
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Refresh file changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if !tt.HasText("tracked.txt") {
		t.Fatalf("failed refresh: %q", tt.Texts())
	}
}

func TestSourceDropdownSwitchesToGitAndRefreshesExternalEdits(t *testing.T) {
	dir := repository(t)
	writeFile(t, dir, "local.txt", "local change\n")
	h, p, _, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1", Directory: dir})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Change source"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Uncommitted Git changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("local.txt") || tt.HasText("main.go") {
		t.Fatalf("Git view: %q", tt.Texts())
	}
	writeFile(t, dir, "external.txt", "external change\n")
	if err := tt.Click("Refresh file changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if !tt.HasText("external.txt") {
		t.Fatalf("refresh: %q", tt.Texts())
	}
	if err := tt.Click("local.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+local change") {
		t.Fatalf("Git diff: %q", tt.Texts())
	}
	for _, name := range []string{"local.txt", "external.txt"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("Refresh file changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if !tt.HasText("No uncommitted changes") || tt.HasText("local.txt") {
		t.Fatalf("clean repository: %q", tt.Texts())
	}
	if err := tt.Click("Change source"); err != nil {
		t.Fatal(err)
	}
	// The source selector also supports native keyboard navigation.
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEnter)
	h.Flush()
	tt.Frame()
	if !tt.HasText("main.go") || tt.HasText("local.txt") || tt.HasText("+local change") {
		t.Fatalf("session view: %q", tt.Texts())
	}
}

func TestSourceAndFolderChangesDropPendingResults(t *testing.T) {
	dir := repository(t)
	writeFile(t, dir, "first.txt", "first\n")
	h, p, _, ctl := start(t)
	ctl.Open(agent.Session{ID: "s1", Directory: dir})
	h.RunWork(0) // Session result is posted but has not reached the UI yet.
	tt := panel(p)
	tt.Frame()
	if err := tt.Click("Change source"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Uncommitted Git changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("main.go") || !tt.HasText("first.txt") {
		t.Fatalf("stale session result: %q", tt.Texts())
	}
	second := repository(t)
	writeFile(t, second, "second.txt", "second\n")
	// Even the same session can receive a corrected folder later.
	conv := ctl.Current()
	conv.Directory = second
	kernel.Emit(h, chat.Changed, conv)
	h.Flush()
	tt.Frame()
	if tt.HasText("first.txt") || !tt.HasText("second.txt") {
		t.Fatalf("stale folder result: %q", tt.Texts())
	}
}

type serviceOnly struct{ backend *plugintest.Agent }

func (*serviceOnly) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "service-only", Provides: []kernel.Named{agent.ServiceKey}}
}
func (s *serviceOnly) Setup(c *kernel.Context) error {
	return kernel.Provide[agent.Service](c, agent.ServiceKey, s.backend)
}

func TestGitIsAvailableWithoutBackendSessionDiffs(t *testing.T) {
	dir := repository(t)
	writeFile(t, dir, "local.txt", "local\n")
	ctl := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t,
		func() kernel.Plugin { return &serviceOnly{backend: plugintest.NewAgent()} },
		ctl.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	ctl.Open(agent.Session{ID: "s1", Directory: dir})
	h.Flush()
	tt := panel(p)
	tt.Frame()
	if !tt.HasText("Session changes aren’t available with this backend") {
		t.Fatalf("unavailable: %q", tt.Texts())
	}
	if err := tt.Click("Change source"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Uncommitted Git changes"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	tt.Frame()
	if err := tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("local.txt") || tt.HasText("Session changes aren’t available with this backend") {
		t.Fatalf("Git unavailable: %q", tt.Texts())
	}
}

type changesOnly struct{ backend *plugintest.Agent }

func (*changesOnly) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "changes-only", Provides: []kernel.Named{agent.ChangesKey}}
}
func (s *changesOnly) Setup(c *kernel.Context) error {
	return kernel.Provide[agent.Changes](c, agent.ChangesKey, s.backend)
}

func TestSessionChangesFollowAProviderThatComesAndGoes(t *testing.T) {
	a := plugintest.NewAgent()
	a.Changed["s1"] = []agent.FileChange{{Path: "README.md", Status: agent.FileAdded, Added: 1}}
	ctl := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t,
		func() kernel.Plugin { return &serviceOnly{backend: a} },
		func() kernel.Plugin { return &changesOnly{backend: a} },
		ctl.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	ctl.Open(agent.Session{ID: "s1", Directory: "/w"})
	h.Flush()
	shows := func(text string) bool {
		tt := panel(p)
		tt.Frame()
		if tt.Click("Expand file list") == nil {
			tt.Frame()
		}
		return tt.HasText(text)
	}
	if !shows("README.md") {
		t.Fatal("no session changes with a provider")
	}
	h.Disable("changes-only")
	h.Flush()
	if !shows("Session changes aren’t available with this backend") {
		t.Fatal("changes outlived their provider")
	}
	h.Enable("changes-only")
	h.Flush()
	if !shows("README.md") {
		t.Fatal("a provider enabled later was not noticed")
	}
}

func TestAWorktreeWorkspaceComparesWithItsBase(t *testing.T) {
	a := plugintest.NewAgent()
	ws := &plugintest.Workspace{Dirs: []string{"/w/app"}, Extra: []agent.Workspace{{ID: "wks:/w/app-x", Project: "prj:/w/app",
		Isolation: agent.IsolateWorktree, Directory: "/w/app-x", Branch: "wada/x", BaseRef: "origin/main"}}}
	record := &plugintest.Projects{Base: []agent.FileChange{{Path: "parser.go", Added: 4}}}
	ctl := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t, a.New, ws.New, record.New, ctl.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	ctl.Open(agent.Session{ID: "s1", Directory: "/w/app-x"})
	h.Flush()
	if got := p.sources(); len(got) != 3 || got[2] != baseChanges {
		t.Fatalf("sources %v", got)
	}
	p.mode = baseChanges
	p.chooseSource()
	for !p.known && p.problem == "" {
		h.Flush()
	}
	if len(p.changes) != 1 || p.changes[0].Path != "parser.go" {
		t.Fatalf("changes %+v problem %q", p.changes, p.problem)
	}
	tt := panel(p)
	tt.Frame()
	if !tt.HasText("Commits and uncommitted work since origin/main") {
		t.Fatalf("texts %q", tt.Texts())
	}
	// A project's own directory has no base; its choice falls back.
	ctl.Open(agent.Session{ID: "s2", Directory: "/w/app"})
	h.Flush()
	if p.mode != sessionChanges || len(p.sources()) != 2 {
		t.Fatalf("mode %v sources %v", p.mode, p.sources())
	}
}

func TestTheChangesTabShowsAWorkspacesChanges(t *testing.T) {
	a := plugintest.NewAgent()
	ws := &plugintest.Workspace{Dirs: []string{"/w/app"}, Extra: []agent.Workspace{{ID: "wks:/w/app-x", Project: "prj:/w/app",
		Isolation: agent.IsolateWorktree, Directory: "/w/app-x", Branch: "wada/x", BaseRef: "origin/main"}}}
	record := &plugintest.Projects{Base: []agent.FileChange{{Path: "parser.go", Added: 4, Patch: "@@ -1 +1 @@\n+new\n"}}}
	ctl := &plugintest.Chat{}
	strip := &plugintest.Tabs{Current: tabs.Tab{ID: "chat:s1", Kind: tabs.Conversation, Folder: "/w/app-x"}}
	var p *Plugin
	h := kerneltest.New(t, a.New, ws.New, record.New, ctl.New, strip.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()

	p.openTab()
	h.Flush()
	if !slices.Equal(strip.Opened, []string{PaneKind + "  /w/app-x"}) || !p.paneOn {
		t.Fatalf("opened %q, pane on %v", strip.Opened, p.paneOn)
	}
	for !p.pane.known && p.pane.problem == "" {
		h.Flush()
	}
	// A worktree's tab starts on its changes since the base, offers no
	// session changes, and lists its files open.
	if p.pane.mode != baseChanges || slices.Contains(p.pane.sources(), sessionChanges) {
		t.Fatalf("mode %v sources %v", p.pane.mode, p.pane.sources())
	}
	tt := ui.NewTester(p.paneView, 800, 600)
	tt.Frame()
	for _, want := range []string{"Changes", "/w/app-x", "Changes since the base", "parser.go", "+4"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is missing from the tab: %q", want, tt.Texts())
		}
	}

	// A finished turn anywhere reads the tab's changes again.
	record.Base = append(record.Base, agent.FileChange{Path: "lexer.go", Added: 1})
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnSucceeded, Session: "other"}})
	for len(p.pane.changes) != 2 {
		h.Flush()
	}
}

func TestUncommittedChangesOfARemoteHostAreNotReadHere(t *testing.T) {
	for _, file := range []string{"local.txt", "go.mod", "file with spaces"} {
		t.Run(fmt.Sprint(file), func(t *testing.T) {
			dir := repository(t) // the same path can exist on both machines
			writeFile(t, dir, file, "local change\n")
			h, p, a, ctl := start(t)
			a.State.RemoteHost = "devbox"
			ctl.Open(agent.Session{ID: "s1", Directory: dir})
			h.Flush()
			tt := panel(p)
			tt.Frame()
			if err := tt.Click("Change source"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click("Uncommitted Git changes"); err != nil {
				t.Fatal(err)
			}
			h.Flush()
			tt.Frame()
			if tt.HasText(file) || !tt.HasText("Uncommitted changes can only be read for a folder on this computer") {
				t.Fatalf("remote Git view: %q", tt.Texts())
			}
		})
	}
}
