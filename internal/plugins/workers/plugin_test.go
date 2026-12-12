package workers

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	harnesses     []agent.Harness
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
	base.Provides = append(base.Provides, agent.HarnessesKey, agent.WorkersKey, agent.ProfilesKey)
	return base
}

func (p *fakeOrchPlugin) Setup(c *kernel.Context) error {
	if err := p.f.Setup(c); err != nil {
		return err
	}
	if err := kernel.Provide[agent.Harnesses](c, agent.HarnessesKey, p.f); err != nil {
		return err
	}
	if err := kernel.Provide[agent.Profiles](c, agent.ProfilesKey, p.f); err != nil {
		return err
	}
	return kernel.Provide[agent.Workers](c, agent.WorkersKey, p.f)
}

func (f *fakeOrchService) Harnesses(context.Context) ([]agent.Harness, error) {
	return f.harnesses, nil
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
	fa := &fakeOrchService{
		Agent: plugintest.NewAgent(),
		harnesses: []agent.Harness{
			{ID: "pig", Name: "PiG (Chief Agent)", Kind: agent.HarnessEmbedded, Available: true},
			{ID: "claude", Name: "Claude Code", Kind: agent.HarnessClaude, Binary: "claude", Available: true},
			{ID: "codex", Name: "Codex", Kind: agent.HarnessCodex, Binary: "codex", Available: false},
		},
	}
	fa.State = agent.Status{State: agent.Ready, Attempt: 1}
	chatFake := &plugintest.Chat{}
	host := &kittest.Host{Data: t.TempDir()}
	var p *Plugin
	h := kerneltest.New(t, host.New, fa.NewPlugin, chatFake.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	waitCond(t, h, "harnesses loaded", func() bool { return len(p.harnesses) == 3 })
	return h, p, fa, chatFake
}

func TestHarnessPickerStampsNewChatProvider(t *testing.T) {
	h, p, _, _ := startTestPlugin(t)

	tt := ui.NewTester(p.harnessPickerView, 400, 120)
	tt.Frame()
	if !tt.HasText("PiG") {
		t.Fatalf("expected harness picker label, got %q", tt.Texts())
	}
	if got := p.activeAgentLabel(); got != "" {
		t.Fatalf("default embedded harness should not badge options, got %q", got)
	}

	// Unavailable harness rejects on outgoing transform.
	p.selectedProvider = "codex"
	if _, _, err := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("expected unavailable error, got %v", err)
	}

	// Available harness stamps Provider on new drafts, leaves stored sessions untouched.
	p.selectedProvider = "claude"
	if got := p.activeAgentLabel(); got != "Claude Code" {
		t.Fatalf("external harness active label = %q, want Claude Code", got)
	}
	out, _, err := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"})
	if err != nil || out.Provider != "claude" {
		t.Fatalf("outgoing new = %+v, err=%v", out, err)
	}
	stored, _, err := p.outgoing(chatcontract.Draft{Session: "s1", Directory: "/repo", Text: "hi"})
	if err != nil || stored.Provider != "" {
		t.Fatalf("outgoing stored = %+v, err=%v", stored, err)
	}

	// Picker hides once a stored conversation is active.
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "s1", Directory: "/repo"})
	tt.Frame()
	if tt.HasText("PiG") || tt.HasText("Claude Code") {
		t.Fatalf("picker stayed visible on stored session: %q", tt.Texts())
	}
}

func TestWorkPanelDisplaysLiveWorkers(t *testing.T) {
	h, p, _, _ := startTestPlugin(t)

	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})
	kernel.Emit(h, agent.WorkerUpdated, agent.Worker{
		ID:            "wrk_1",
		ParentSession: "chief1",
		Provider:      "claude",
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
		Provider:      "claude",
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

func TestHarnessChatsTakeTextOnly(t *testing.T) {
	for _, filename := range []string{"a.png", "a b.jpg", "doc.txt"} {
		t.Run(fmt.Sprint(filename), func(t *testing.T) { checkHarnessChatsTakeTextOnly(t, filename) })
	}
}

func checkHarnessChatsTakeTextOnly(t *testing.T, filename string) {
	h, p, _, _ := startTestPlugin(t)

	// A new chat on Claude Code refuses files and skills.
	if _, _, err := p.textOnly(chatcontract.Draft{Provider: "claude", Text: "hi", Files: []agent.File{{Name: filename}}}); err == nil || !strings.Contains(err.Error(), "Claude Code takes text only") {
		t.Fatalf("new harness chat with a file = %v", err)
	}
	if _, _, err := p.textOnly(chatcontract.Draft{Provider: "claude", Text: "hi"}); err != nil {
		t.Fatalf("plain text refused: %v", err)
	}

	// A stored one refuses files but allows skills (expanded to text by the orchestrator).
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "w1", Directory: "/repo", Provider: "claude"})
	if _, _, err := p.textOnly(chatcontract.Draft{Session: "w1", Text: "hi", Files: []agent.File{{Name: filename}}}); err == nil {
		t.Fatal("stored harness chat with a file was accepted")
	}
	if _, _, err := p.textOnly(chatcontract.Draft{Session: "w1", Text: "hi", Skills: []agent.SkillRef{{ID: "wada-builtin:advisor"}}}); err != nil {
		t.Fatalf("stored harness chat with a skill was refused: %v", err)
	}

	// PiG conversations take everything.
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "s1", Directory: "/repo", Provider: "pig"})
	if _, _, err := p.textOnly(chatcontract.Draft{Session: "s1", Text: "hi", Files: []agent.File{{Name: filename}}}); err != nil {
		t.Fatalf("PiG draft refused: %v", err)
	}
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
		{Name: "reviewer", Provider: "claude", Description: "Reviews the diff", Source: agent.ProfileProject},
		{Name: "planner", Instructions: "Plan first.", Source: agent.ProfileUser,
			Model: agent.ModelRef{Provider: "acme", ID: "fast"}, Effort: effort, Mode: "full"},
	}}
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Directory: "/repo"})
	waitCond(t, h, "the folder's profiles load", func() bool { return len(p.profiles) == 2 })

	tt := ui.NewTester(p.harnessPickerView, 400, 80)
	tt.Frame()
	p.choose(profilePrefix + "reviewer")
	if p.selectedProvider != "claude" || p.selectedProfile != "reviewer" {
		t.Fatalf("chose the reviewer: provider %q profile %q", p.selectedProvider, p.selectedProfile)
	}
	out, _, err := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"})
	if err != nil || out.Profile != "reviewer" || out.Provider != "claude" {
		t.Fatalf("outgoing = %+v, err=%v", out, err)
	}
	p.choose(profilePrefix + "planner")
	fast := agent.ModelRef{Provider: "acme", ID: "fast", Variant: effort}
	if st := p.Starting(); st != (chatcontract.Start{Profile: "planner", Model: fast, Mode: "full"}) {
		t.Fatalf("starting %+v", st)
	}
	// The profile's model and mode come before the composer's.
	out, _, err = p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi", Mode: "ask"})
	if err != nil || out.Profile != "planner" || out.Provider != "" || out.Model != fast || out.Mode != "full" {
		t.Fatalf("outgoing with the embedded profile = %+v, err=%v", out, err)
	}
	p.choose("pig")
	if out, _, _ := p.outgoing(chatcontract.Draft{Directory: "/repo", Text: "hi"}); out.Profile != "" {
		t.Fatalf("choosing a harness kept the profile: %+v", out)
	}

	// A folder without the profile drops the choice.
	p.choose(profilePrefix + "reviewer")
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Directory: "/elsewhere"})
	waitCond(t, h, "the other folder's profiles load", func() bool { return p.profilesDir == "/elsewhere" && p.selectedProfile == "" })
	if p.selectedProvider != agent.EmbeddedHarness {
		t.Fatalf("provider after the profile went = %q", p.selectedProvider)
	}
}

func TestStripShowsTheConversationsAgents(t *testing.T) {
	h, p, _, _ := startTestPlugin(t)
	kernel.Emit(h, chatcontract.Changed, chatcontract.Conversation{Session: "chief1", Directory: "/repo"})
	for i, name := range []string{"Auth", "Docs"} {
		kernel.Emit(h, agent.WorkerUpdated, agent.Worker{ID: agent.SessionID("wrk_" + name), ParentSession: "chief1",
			Provider: "claude", Name: name, Status: agent.WorkerStatus(i)})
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
		"": {{Name: "reviewer", Provider: "claude", Mode: "ask", Description: "Reviews diffs", Source: agent.ProfileUser}},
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
	p.profEdit.provider = "pig"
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
