package workers

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/contract/agent"
	chatcontract "wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/plugintest"
)

type fakeOrchService struct {
	*plugintest.Agent
	workers       []agent.Worker
	profiles      map[string][]agent.Profile // by directory
	savedProfiles []agent.Profile
	deletedNames  []string
}

func (f *fakeOrchService) NewPlugin() kernel.Plugin { return &fakeOrchPlugin{f: f} }

type fakeOrchPlugin struct {
	f *fakeOrchService
}

func (p *fakeOrchPlugin) Manifest() kernel.Manifest {
	base := p.f.Manifest()
	base.Provides = append(base.Provides, agent.WorkersKey, agent.ProfilesKey)
	return base
}

func (p *fakeOrchPlugin) Setup(c *kernel.Context) error {
	if err := p.f.Setup(c); err != nil {
		return err
	}
	if err := kernel.Provide[agent.Profiles](c, agent.ProfilesKey, p.f); err != nil {
		return err
	}
	return kernel.Provide[agent.Workers](c, agent.WorkersKey, p.f)
}

func (f *fakeOrchService) Profiles(_ context.Context, dir string) ([]agent.Profile, error) {
	return f.profiles[dir], nil
}

func (f *fakeOrchService) SaveProfile(_ context.Context, pr agent.Profile) error {
	f.savedProfiles = append(f.savedProfiles, pr)
	pr.Source = agent.ProfileUser
	if f.profiles == nil {
		f.profiles = map[string][]agent.Profile{}
	}
	f.profiles[""] = append(f.profiles[""], pr)
	return nil
}

func (f *fakeOrchService) DeleteProfile(_ context.Context, name string) error {
	f.deletedNames = append(f.deletedNames, name)
	return nil
}

func (f *fakeOrchService) Workers(_ context.Context, parent agent.SessionID) ([]agent.Worker, error) {
	var out []agent.Worker
	for _, w := range f.workers {
		if parent == "" || w.ParentSession == parent {
			out = append(out, w)
		}
	}
	return out, nil
}

func waitCond(t *testing.T, h *kerneltest.Harness, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		h.Flush()
		time.Sleep(time.Millisecond)
	}
}

func startTestPlugin(t *testing.T) (*kerneltest.Harness, *Plugin, *fakeOrchService, *plugintest.Chat) {
	t.Helper()
	fa := &fakeOrchService{Agent: plugintest.NewAgent()}
	fa.State = agent.Status{State: agent.Ready, Attempt: 1}
	chatFake := &plugintest.Chat{}
	host := &kittest.Host{Data: t.TempDir()}
	var p *Plugin
	h := kerneltest.New(t, host.New, fa.NewPlugin, chatFake.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()
	return h, p, fa, chatFake
}

func TestWorkPanelDisplaysLiveWorkers(t *testing.T) {
	h, p, _, _ := startTestPlugin(t)

	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})
	kernel.Emit(h, agent.WorkerUpdated, agent.Worker{
		ID:            "wrk_1",
		ParentSession: "chief1",
		Name:          "Auth worker",
		Directory:     "/tmp/wt/auth",
		Branch:        "wada/auth-1234",
		WorktreePath:  "/tmp/wt/auth",
		Status:        agent.WorkerRunning,
	})
	waitCond(t, h, "the worker is listed", func() bool { return len(p.workers) == 1 })

	if !p.workShown() {
		t.Fatal("expected work panel to be shown")
	}

	tt := ui.NewTester(p.workPanelView, 320, 480)
	tt.Frame()
	for _, want := range []string{"Auth worker", "Running", "wada/auth-1234"} {
		if !tt.HasText(want) {
			t.Fatalf("work panel missing %q in %q", want, tt.Texts())
		}
	}
}

func TestWorkerDrawerInspectsTranscriptAndDiffAndStops(t *testing.T) {
	h, p, fa, _ := startTestPlugin(t)
	fa.Stored["wrk_1"] = []agent.Message{
		{ID: "m1", Role: agent.RoleUser, Text: "Implement auth"},
		{ID: "m2", Role: agent.RoleAssistant, Parts: []agent.Part{
			{Kind: agent.PartTool, Tool: &agent.Tool{Name: "Edit", Command: "auth.go", Status: "completed"}},
			{Kind: agent.PartText, Text: "Added auth handler."},
		}},
	}
	fa.Changed["wrk_1"] = []agent.FileChange{
		{Path: "auth.go", Status: agent.FileAdded, Added: 2, Patch: "@@ -0,0 +1,2 @@\n+package auth\n+func Auth() {}"},
	}

	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})
	kernel.Emit(h, agent.WorkerUpdated, agent.Worker{
		ID:            "wrk_1",
		ParentSession: "chief1",
		Name:          "Auth worker",
		Branch:        "wada/auth",
		Status:        agent.WorkerRunning,
	})

	p.openDrawer("wrk_1")
	waitCond(t, h, "drawer loaded", func() bool { return !p.drawerLoading && len(p.drawerMessages) == 2 })

	tt := ui.NewTester(p.drawerView, 400, 600)
	tt.Frame()
	for _, want := range []string{"Auth worker", "Implement auth", "auth.go", "Added auth handler."} {
		if !tt.HasText(want) {
			t.Fatalf("drawer transcript missing %q in %q", want, tt.Texts())
		}
	}

	p.drawerTab = tabDiff
	p.drawerOpenDiff["auth.go"] = true
	tt.Frame()
	if !tt.HasText("func Auth() {}") {
		t.Fatalf("drawer diff missing added line: %q", tt.Texts())
	}

	tt.Click("Stop")
	waitCond(t, h, "abort sent", func() bool { return fa.Called("abort wrk_1") == 1 })
}

func TestStoppingWorkersIsIndependentAndReported(t *testing.T) {
	h, p, fa, _ := startTestPlugin(t)
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})

	for _, count := range []int{1, 2, 8} {
		ids := make([]string, count)
		for i := range ids {
			ids[i] = fmt.Sprintf("worker-%d-%d", count, i)
			p.stopWorker(agent.SessionID(ids[i]))
		}
		waitCond(t, h, "all aborts sent", func() bool {
			for _, id := range ids {
				if fa.Called("abort "+id) != 1 {
					return false
				}
			}
			return true
		})
	}
	fa.Fail["Abort"] = errors.New("worker is not responding")
	p.stopWorker("wrk_3")
	host := p.host.(*kittest.Host)
	waitCond(t, h, "stop failure reported", func() bool {
		return len(host.Toasts) > 0 && host.Toasts[len(host.Toasts)-1] == "Could not stop the agent"
	})
}

func TestProfilesStartNewChats(t *testing.T) {
	for _, effort := range []string{"high", "low", "medium"} {
		t.Run(fmt.Sprint(effort), func(t *testing.T) { checkProfilesStartNewChats(t, effort) })
	}
}

func checkProfilesStartNewChats(t *testing.T, effort string) {
	h, p, fa, _ := startTestPlugin(t)
	fa.profiles = map[string][]agent.Profile{"/repo": {
		{Name: "reviewer", Description: "Reviews the diff", Source: agent.ProfileProject},
		{Name: "planner", Instructions: "Plan first.", Source: agent.ProfileUser,
			Model: agent.ModelRef{Provider: "acme", ID: "fast"}, Effort: effort, Mode: "full"},
	}}
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Directory: "/repo"})
	waitCond(t, h, "the folder's profiles load", func() bool { return len(p.profiles) == 2 })

	tt := ui.NewTester(p.profilePickerView, 400, 80)
	tt.Frame()
	if !tt.HasText("PiG") {
		t.Fatalf("expected profile picker label, got %q", tt.Texts())
	}
	p.choose(profilePrefix + "reviewer")
	if p.selectedProfile != "reviewer" {
		t.Fatalf("chose the reviewer: profile %q", p.selectedProfile)
	}
	if got := p.activeProfileLabel(); got != "reviewer" {
		t.Fatalf("active profile = %q, want reviewer", got)
	}
	out, _, err := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"})
	if err != nil || out.Profile != "reviewer" {
		t.Fatalf("outgoing = %+v, err=%v", out, err)
	}
	p.choose(profilePrefix + "planner")
	fast := agent.ModelRef{Provider: "acme", ID: "fast", Variant: effort}
	if st := p.Starting(); st != (chatcontract.Start{Profile: "planner", Model: fast, Mode: "full"}) {
		t.Fatalf("starting %+v", st)
	}
	// The profile's model and mode come before the composer's.
	out, _, err = p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi", Mode: "ask"})
	if err != nil || out.Profile != "planner" || out.Model != fast || out.Mode != "full" {
		t.Fatalf("outgoing with the profile = %+v, err=%v", out, err)
	}
	p.choose(defaultAgentID)
	if out, _, _ := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"}); out.Profile != "" {
		t.Fatalf("choosing the default agent kept the profile: %+v", out)
	}

	// A folder without the profile drops the choice.
	p.choose(profilePrefix + "reviewer")
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Directory: "/elsewhere"})
	waitCond(t, h, "the other folder's profiles load", func() bool { return p.profilesDir == "/elsewhere" && p.selectedProfile == "" })
}

func TestStripShowsTheConversationsAgents(t *testing.T) {
	h, p, _, _ := startTestPlugin(t)
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})
	for i, name := range []string{"Auth", "Docs"} {
		kernel.Emit(h, agent.WorkerUpdated, agent.Worker{ID: agent.SessionID("wrk_" + name), ParentSession: "chief1",
			Name: name, Status: agent.WorkerStatus(i)})
	}
	waitCond(t, h, "both workers are listed", func() bool { return len(p.workers) == 2 })
	tt := ui.NewTester(p.stripView, 600, 40)
	tt.Frame()
	for _, want := range []string{"Auth", "Docs"} {
		if !tt.HasText(want) {
			t.Fatalf("strip missing %q in %q", want, tt.Texts())
		}
	}
	p.openDrawer("wrk_Docs")
	if p.inspected != "wrk_Docs" {
		t.Fatal("the chip didn't open the inspector")
	}
}

func TestProfileSettingsSectionSaveAndDelete(t *testing.T) {
	h, p, svc, _ := startTestPlugin(t)
	svc.profiles = map[string][]agent.Profile{
		"": {{Name: "reviewer", Mode: "ask", Description: "Reviews diffs", Source: agent.ProfileUser}},
	}
	p.reloadProfiles()
	waitCond(t, h, "profiles loaded", func() bool { return len(p.profiles) == 1 })

	tt := ui.NewTester(p.profilesSection, 640, 480)
	tt.Frame()
	if !tt.HasText("reviewer") {
		t.Fatalf("settings missing reviewer: %q", tt.Texts())
	}

	tt.Click("New Profile")
	tt.Frame()
	p.profEdit.name = "architect"
	p.profEdit.model = "anthropic/claude-opus-4"
	p.profEdit.effort = "high"
	p.profEdit.mode = "ask"
	p.profEdit.instructions = "Design first."
	tt.Frame()

	tt.Click("Save Profile")
	waitCond(t, h, "profile saved", func() bool { return len(svc.savedProfiles) == 1 })
	saved := svc.savedProfiles[0]
	if saved.Name != "architect" || saved.Model.Provider != "anthropic" || saved.Model.ID != "claude-opus-4" || saved.Effort != "high" {
		t.Fatalf("saved profile = %+v", saved)
	}

	tt.Frame()
	tt.Click("Delete")
	waitCond(t, h, "profile deleted", func() bool { return len(svc.deletedNames) == 1 })
	if svc.deletedNames[0] != "reviewer" {
		t.Fatalf("deleted = %v, want [reviewer]", svc.deletedNames)
	}
}
