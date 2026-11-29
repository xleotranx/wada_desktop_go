package main

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wada-desktop-go/internal/contract/agent"
	chatcontract "wada-desktop-go/internal/contract/chat"
	tabcontract "wada-desktop-go/internal/contract/tabs"
	wscontract "wada-desktop-go/internal/contract/workspace"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/shell"
)

// App tests exercise cross-plugin workflows in the desktop shell with fake backend services.

type app struct {
	t     *testing.T
	shell *shell.Shell
	tt    *ui.Tester
	agent *plugintest.Agent
	run   func()
}

func startApp(t *testing.T) *app {
	t.Helper()
	a := plugintest.NewAgent()
	a.ModeList = []agent.Mode{{ID: "build", Name: "Build"}, {ID: "plan", Name: "Plan"}}
	a.Pages["|"] = agent.SessionPage{Sessions: []agent.Session{
		{ID: "s1", Title: "Fix the parser", Directory: "/work/app", Updated: 30},
		{ID: "s2", Title: "Write the docs", Directory: "/work/docs", Updated: 20},
		{ID: "cli", Title: "Started in a terminal", Directory: "/work/app", Updated: 10}}}
	s, run := startDesktop(t, a, "/work/app", "/work/docs")
	tt := ui.NewTester(s.View, 1200, 800)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	ap := &app{t: t, shell: s, tt: tt, agent: a, run: run}
	ap.settle()
	// As if the app had started these two once the record was read: they open
	// in background tabs.
	for _, c := range []chatcontract.Conversation{
		{Session: "s2", Title: "Write the docs", Directory: "/work/docs"},
		{Session: "s1", Title: "Fix the parser", Directory: "/work/app"},
	} {
		kernel.Emit(s.Kernel, chatcontract.Started, c)
	}
	ap.settle()
	return ap
}

// startDesktop installs the shipped UI plugins with in-memory backends.
func startDesktop(t testing.TB, a *plugintest.Agent, dirs ...string) (*shell.Shell, func()) {
	t.Helper()
	// Workers post from their own goroutines; the test goroutine is the UI thread.
	var mu sync.Mutex
	var queue []func()
	post := func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		queue = append(queue, fn)
	}
	run := func() {
		for {
			mu.Lock()
			if len(queue) == 0 {
				mu.Unlock()
				return
			}
			fn := queue[0]
			queue = queue[1:]
			mu.Unlock()
			fn()
		}
	}
	projects := &plugintest.Projects{Dirs: dirs, RefList: agent.Refs{Default: "origin/main"}}
	fixtures := []kernel.Factory{projects.New, plugintest.NewFiles(nil).New, plugintest.NewSkills().New, newTestEditor}
	s, err := shell.New(shell.Options{Name: wada.Name, Menus: wada.Menus, DataDir: t.TempDir(),
		Post: post, Strict: true, Store: kerneltest.NewStore()}, append(fixtures, desktopPlugins(a.New)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := s.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	return s, run
}

// The editor capability is available for composition checks. App fixtures
// have no workspace files to open or save through it.
type testEditor struct{}

func newTestEditor() kernel.Plugin { return testEditor{} }
func (testEditor) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "fake-editor", Provides: []kernel.Named{agent.EditorKey}}
}
func (e testEditor) Setup(c *kernel.Context) error {
	return kernel.Provide[agent.WorkspaceEditor](c, agent.EditorKey, e)
}
func (testEditor) FindWorkspaceFiles(context.Context, agent.WorkspaceID, string) ([]string, error) {
	return nil, nil
}
func (testEditor) OpenWorkspaceFile(context.Context, agent.WorkspaceID, string) (agent.WorkspaceFile, error) {
	return agent.WorkspaceFile{}, fs.ErrNotExist
}
func (testEditor) SaveWorkspaceFile(context.Context, agent.WorkspaceID, string, string, string) (agent.WorkspaceFile, error) {
	return agent.WorkspaceFile{}, fs.ErrNotExist
}

// requireFeatures applies only to scenarios that exercise optional integrations.
func (a *app) requireFeatures(ids ...string) {
	a.t.Helper()
	plugins := a.shell.Kernel.Plugins()
	for _, id := range ids {
		i := slices.IndexFunc(plugins, func(p kernel.Status) bool { return p.Manifest.ID == id })
		if i < 0 {
			a.t.Skipf("%s is omitted from this build", id)
		}
		if p := plugins[i]; p.State != kernel.Active {
			a.t.Fatalf("%s is %s: %v (missing %v)", id, p.State, p.Err, p.Missing)
		}
	}
}

func TestOptionalPluginsCanBeDisabledAndReenabled(t *testing.T) {
	a := startApp(t)
	a.openConversation(agent.Session{ID: "s1", Directory: "/work/app"})
	k := a.shell.Kernel
	checkDesktop := func(t *testing.T) {
		t.Helper()
		a.run()
		a.tt.Frame()
		if _, ok := a.tt.Find("Compose"); !ok {
			t.Fatalf("the chat composer disappeared: %q", a.tt.Texts())
		}
		for _, p := range k.Plugins() {
			if p.State == kernel.Failed || (p.Manifest.Locked && p.State != kernel.Active) {
				t.Fatalf("%s is %s: %v (missing %v)", p.Manifest.ID, p.State, p.Err, p.Missing)
			}
		}
	}
	checkDesktop(t)
	// Exercise installed opt-in plugins too, even if they start disabled.
	for _, p := range k.Plugins() {
		if p.Manifest.DefaultOff && p.State == kernel.Disabled {
			if err := k.Enable(p.Manifest.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkDesktop(t)
	baseline := k.Inspect()
	for i, before := range baseline {
		id := before.Status.Manifest.ID
		if before.Status.Manifest.Locked || strings.HasPrefix(id, "fake-") {
			continue
		}
		if !t.Run(id, func(t *testing.T) {
			if err := k.Disable(id); err != nil {
				t.Fatal(err)
			}
			checkDesktop(t)
			for j, off := range k.Inspect() {
				want := baseline[j].Status.State
				switch {
				case j == i:
					want = kernel.Disabled
				case want == kernel.Active && slices.ContainsFunc(off.Requires, func(dep kernel.Dependency) bool { return dep.Provider == "" }):
					want = kernel.Blocked
				}
				if off.Status.State != want {
					t.Errorf("%s while %s is disabled: got %s, want %s", off.Status.Manifest.ID, id, off.Status.State, want)
				}
				if want != kernel.Active && (off.Scopes != 0 || len(off.Registrations) != 0) {
					t.Errorf("%s is %s but still has %d scopes and registrations %v", off.Status.Manifest.ID, off.Status.State, off.Scopes, off.Registrations)
				}
			}
			if err := k.Enable(id); err != nil {
				t.Fatal(err)
			}
			checkDesktop(t)
			for j, after := range k.Inspect() {
				got, want := after.Status, baseline[j].Status
				if got.State != want.State || !slices.Equal(got.Missing, want.Missing) {
					t.Errorf("%s after re-enable is %s (missing %v), want %s (missing %v)", got.Manifest.ID, got.State, got.Missing, want.State, want.Missing)
				}
				if !slices.Equal(after.Registrations, baseline[j].Registrations) {
					t.Errorf("%s registrations after re-enable: %v, want %v", got.Manifest.ID, after.Registrations, baseline[j].Registrations)
				}
			}
		}) {
			return // A failed cycle may have left the shared shell in a different state.
		}
	}
}

// settle lets background work finish and lands what it posted, then draws.
func (a *app) settle() {
	a.t.Helper()
	for range 40 {
		a.run()
		time.Sleep(time.Millisecond)
	}
	a.tt.Frame()
}

// until draws frames, landing what workers post, until ok holds. Lookups wait
// a moment before they go out, so the tests wait for what they expect.
func (a *app) until(what string, ok func() bool) {
	a.t.Helper()
	for range 400 {
		a.run()
		a.tt.Frame()
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.t.Fatalf("%s never happened: %q", what, a.tt.Texts())
}

// command runs a registered command the way the menu bar would.
func (a *app) command(id string) {
	a.t.Helper()
	for _, e := range kernel.Items(a.shell.Kernel, kernel.Commands) {
		if e.ID == id {
			kernel.Invoke(a.shell.Kernel, e, func(c kernel.Command) { c.Run() })
			a.settle()
			return
		}
	}
	a.t.Fatalf("no command %q", id)
}

// newChatIn switches to a workspace with the space switcher, then opens a chat.
func (a *app) newChatIn(folder string) {
	a.t.Helper()
	open, _ := kernel.Use[tabcontract.Service](a.shell.Kernel, tabcontract.ServiceKey)
	current := "Inbox"
	if space := open.Space(); space != "" {
		current = path.Base(space)
	}
	for _, step := range []string{"Space " + current, "Switch to " + folder, "New chat"} {
		if err := a.tt.Click(step); err != nil {
			a.t.Fatalf("%s: %v", step, err)
		}
		a.settle()
	}
}

func (a *app) openConversation(s agent.Session) {
	a.t.Helper()
	ctl, _ := kernel.Use[chatcontract.Controller](a.shell.Kernel, chatcontract.ControllerKey)
	ctl.Open(s)
	a.settle()
}

func TestPaletteFindsTheWorkspacePickersCommand(t *testing.T) {
	a := startApp(t)
	a.requireFeatures("palette", "folderpicker")
	a.command("palette.open")
	a.tt.Type("add project")
	a.settle()
	if !a.tt.HasText("Add Project…") || !a.tt.HasText("⌘O") {
		t.Fatalf("Add Project… is not found: %q", a.tt.Texts())
	}
}

func TestPaletteRunsCommandsOtherPluginsContributed(t *testing.T) {
	a := startApp(t)
	a.requireFeatures("palette")
	a.command("palette.open")
	for _, want := range []string{"Open in tabs", "Fix the parser", "Write the docs", "Projects"} {
		if !a.tt.HasText(want) {
			t.Fatalf("%q is missing from the palette: %q", want, a.tt.Texts())
		}
	}
	if a.tt.HasText("All Chats…") {
		t.Fatal("the palette lists itself")
	}
	a.tt.Type("settings")
	a.settle()
	if !a.tt.HasText("Settings…") || !a.tt.HasText("⌘,") {
		t.Fatalf("the Settings command is not found: %q", a.tt.Texts())
	}
	a.tt.Key(0, ui.KeyEnter)
	a.settle()
	if !a.tt.HasText("Color theme") {
		t.Fatalf("the Settings command did not run: %q", a.tt.Texts())
	}
	if _, ok := a.tt.Find("Close Settings"); !ok {
		t.Fatalf("Settings has no tab: %q", a.tt.Texts())
	}
}

func TestAllChatsOpensAConversationInATab(t *testing.T) {
	a := startApp(t)
	a.requireFeatures("palette")
	a.agent.Stored["s2"] = []agent.Message{{ID: "m1", Role: agent.RoleUser, Text: "document the kernel"}}
	a.command("palette.open")
	a.tt.Type("write")
	a.settle()
	if a.tt.HasText("/work/app") { // the folder shows only in the palette
		t.Fatalf("the filter kept an unrelated conversation: %q", a.tt.Texts())
	}
	a.tt.Key(0, ui.KeyEnter)
	a.settle()
	if !a.tt.HasText("document the kernel") {
		t.Fatalf("the conversation did not open: %q", a.tt.Texts())
	}
	if !slices.Contains(a.agent.Calls(), "messages s2") {
		t.Fatalf("calls %q", a.agent.Calls())
	}
	if _, ok := a.tt.Find("Close Write the docs"); !ok {
		t.Fatalf("the conversation has no tab: %q", a.tt.Texts())
	}
}

func TestEachWorkspaceIsASpaceOfItsOwn(t *testing.T) {
	a := startApp(t)
	a.openConversation(agent.Session{ID: "s1", Title: "Fix the parser", Directory: "/work/app"})
	a.openConversation(agent.Session{ID: "s2", Title: "Write the docs", Directory: "/work/docs"})
	if !a.tt.HasText("docs") || !a.tt.HasText("Write the docs") || a.tt.HasText("Fix the parser") {
		t.Fatalf("the docs space: %q", a.tt.Texts())
	}
	a.newChatIn("docs")
	if err := a.tt.Click("Compose"); err != nil {
		t.Fatal(err)
	}
	a.tt.Type("outline the guide")
	a.tt.Key(0, ui.KeyEnter)
	a.settle()
	if a.agent.Called("create /work/docs") != 1 {
		t.Fatalf("calls %q", a.agent.Calls())
	}
	ws, _ := kernel.Use[wscontract.Service](a.shell.Kernel, wscontract.ServiceKey)
	if conv, ok := ws.Lookup("new"); !ok || conv.Directory != "/work/docs" || conv.Workspace != "wks:/work/docs" {
		t.Fatalf("the new conversation was recorded as %+v, %v", conv, ok)
	}
}

// TestWadaKeepsItsDataAndMenus pins where Wada's data lives, which a new
// folder name would quietly leave behind, and verifies the core command menus.
func TestWadaKeepsItsDataAndMenus(t *testing.T) {
	if wada.Name != "Wada" || wada.Folder != "wada-desktop-go" || wada.Env != "WADA" {
		t.Fatalf("app %+v", wada)
	}
	ap := startApp(t)
	required := map[string]bool{}
	for _, p := range ap.shell.Kernel.Plugins() {
		required[p.Manifest.ID] = p.Manifest.Locked
	}
	for _, e := range kernel.Items(ap.shell.Kernel, kernel.Commands) {
		if m := e.Value.Menu; required[e.Plugin] && m != "" && !slices.Contains(wada.Menus, m) {
			t.Errorf("command %s names menu %q, which the menu bar lacks", e.ID, m)
		}
	}
}

func TestWorkPanelPlacesFileChangesBelowContext(t *testing.T) {
	a := startApp(t)
	a.requireFeatures("filechanges", "usage", "worktrees")
	a.command("chat.work")
	a.agent.Stored["s1"] = []agent.Message{{ID: "a1", Role: agent.RoleAssistant,
		Tokens: agent.Tokens{Input: 1000, Output: 200},
		Parts: []agent.Part{{Kind: agent.PartTool, Tool: &agent.Tool{
			ID: "t1", Kind: agent.ToolShell, Command: "go test ./...",
		}}}}}
	a.agent.Changed["s1"] = []agent.FileChange{{Path: "src/main.go", Added: 3, Removed: 1,
		Patch: "@@ -1 +1 @@\n-old\n+new\n"}}
	a.openConversation(agent.Session{ID: "s1", Title: "Fix the parser", Directory: "/work/app"})
	var titles []string
	for _, e := range kernel.Items(a.shell.Kernel, chatcontract.Work) {
		switch e.ID {
		case "worktrees.workspace", "usage.context", "filechanges.files", "usage.cost":
			titles = append(titles, e.Value.Title)
		}
	}
	if !slices.Equal(titles, []string{"Workspace", "Context", "File changes", "Cost"}) {
		t.Fatalf("work panel order: %q", titles)
	}
	for _, want := range []string{"Context", "File changes", "Cost", "1 file", "+3", "−1"} {
		if !a.tt.HasText(want) {
			t.Fatalf("%q missing: %q", want, a.tt.Texts())
		}
	}
	if a.tt.HasText("Last command") {
		t.Fatal("the work panel still shows the last command")
	}
	if a.tt.HasText("main.go") {
		t.Fatal("the file list should start collapsed")
	}
	if err := a.tt.Click("Expand file list"); err != nil {
		t.Fatal(err)
	}
	a.settle()
	if err := a.tt.Click("src/main.go"); err != nil {
		t.Fatal(err)
	}
	a.settle()
	if !a.tt.HasText("+new") {
		t.Fatalf("file diff did not open: %q", a.tt.Texts())
	}
}
