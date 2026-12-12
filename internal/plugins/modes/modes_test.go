package modes

import (
	"errors"
	"fmt"
	"testing"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
)

func start(t *testing.T, store *kerneltest.Store, extra ...kernel.Factory) (*kerneltest.Harness, *Plugin, *plugintest.Agent, *plugintest.Chat) {
	t.Helper()
	return startWith(t, kerneltest.Config{Store: store}, extra...)
}

func startWith(t *testing.T, cfg kerneltest.Config, extra ...kernel.Factory) (*kerneltest.Harness, *Plugin, *plugintest.Agent, *plugintest.Chat) {
	t.Helper()
	a := plugintest.NewAgent()
	a.ModeList = []agent.Mode{{ID: "build", Name: "Build"}, {ID: "plan", Name: "Plan"}}
	c := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.Start(t, cfg, append([]kernel.Factory{a.New, c.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} })}, extra...)...)
	h.Flush()
	return h, p, a, c
}

// picker draws the mode picker; click chooses in it, which applies once the
// frame is done.
func picker(p *Plugin) *ui.Tester {
	tt := ui.NewTester(p.view, 900, 600)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	return tt
}

func click(t *testing.T, h *kerneltest.Harness, tt *ui.Tester, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v in %q", label, err, tt.Texts())
		}
		tt.Frame()
		h.Flush()
		tt.Frame()
	}
}

func TestTheChosenModeGoesWithEveryMessage(t *testing.T) {
	store := kerneltest.NewStore()
	h, p, _, _ := start(t, store)
	tt := picker(p)
	if !tt.HasText("Build") {
		t.Fatalf("picker %q", tt.Texts())
	}
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "build" {
		t.Fatalf("nothing chosen yet, draft %+v", d)
	}
	click(t, h, tt, "Build", "Plan")
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "plan" {
		t.Fatalf("draft %+v", d)
	}
	if d := plugintest.Outgoing(t, h, chat.Draft{Session: "s1", Text: "hi"}); d.Mode != "" {
		t.Fatalf("a stored conversation was given new chats' mode: %+v", d)
	}
	h.Close()

	// Remembered across launches.
	h, _, _, _ = start(t, store)
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "plan" {
		t.Fatalf("after restart: %+v", d)
	}
}

func TestAProfilesModeStandsInForTheChoice(t *testing.T) {
	for _, provider := range []string{"claude", "codex", "acp"} {
		t.Run(fmt.Sprint(provider), func(t *testing.T) {
			st := &plugintest.Starter{Start: chat.Start{Profile: "chief", Mode: "plan"}}
			h, p, a, c := start(t, kerneltest.NewStore(), st.New)
			tt := picker(p)
			if !tt.HasText("Plan") || tt.HasText("Build") {
				t.Fatalf("a profile's mode %q", tt.Texts())
			}
			if tt.Click("Plan") == nil {
				tt.Frame()
				h.Flush()
				if tt.HasText("Build") {
					t.Fatal("a profile's mode opened the picker")
				}
			}

			st.Start = chat.Start{Provider: provider}
			if tt = picker(p); len(tt.Texts()) != 0 {
				t.Fatalf("an external harness shows a mode: %q", tt.Texts())
			}

			// A stored conversation has its own mode.
			a.SessionModes = map[agent.SessionID]string{"s1": "build"}
			c.Conv = chat.Conversation{Session: "s1"}
			kernel.Emit(h, chat.Changed, c.Conv)
			h.Flush()
			st.Start = chat.Start{Profile: "chief", Mode: "plan"}
			if tt = picker(p); !tt.HasText("Build") {
				t.Fatalf("a stored conversation %q", tt.Texts())
			}
		})
	}
}

func TestEachConversationKeepsItsMode(t *testing.T) {
	for _, visits := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(visits), func(t *testing.T) { checkEachConversationKeepsItsMode(t, visits) })
	}
}

func checkEachConversationKeepsItsMode(t *testing.T, visits int) {
	h, p, a, c := start(t, kerneltest.NewStore())
	a.SessionModes = map[agent.SessionID]string{"s1": "plan", "s2": "build"}
	open := func(id agent.SessionID) *ui.Tester {
		t.Helper()
		c.Conv = chat.Conversation{Session: id}
		kernel.Emit(h, chat.Changed, c.Conv)
		h.Flush()
		return picker(p)
	}

	// The picker shows the conversation's own mode, and a message keeps it.
	tt := open("s1")
	if !tt.HasText("Plan") || tt.HasText("Build") {
		t.Fatalf("s1 %q", tt.Texts())
	}
	if d := plugintest.Outgoing(t, h, chat.Draft{Session: "s1", Text: "hi"}); d.Mode != "" {
		t.Fatalf("a message changed s1's mode: %+v", d)
	}

	// Choosing in a conversation changes it alone.
	click(t, h, tt, "Plan", "Build")
	if d := plugintest.Outgoing(t, h, chat.Draft{Session: "s1", Text: "hi"}); d.Mode != "build" {
		t.Fatalf("s1's choice did not go: %+v", d)
	}
	for visit := range visits {
		tt = open("s2")
		if visit == 0 {
			if !tt.HasText("Build") {
				t.Fatalf("s2 %q", tt.Texts())
			}
			click(t, h, tt, "Build", "Plan")
		} else if !tt.HasText("Plan") {
			t.Fatalf("s2 lost its choice on visit %d: %q", visit, tt.Texts())
		}
		if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "build" {
			t.Fatalf("a conversation's choice became new chats': %+v", d)
		}
		if tt = open("s1"); !tt.HasText("Build") {
			t.Fatalf("s1 lost its choice: %q", tt.Texts())
		}
	}

	// A new chat shows and starts in new chats' mode.
	if tt = open(""); !tt.HasText("Build") {
		t.Fatalf("new chat %q", tt.Texts())
	}

	// Until the backend says, a stored conversation shows no mode.
	a.Fail["SessionMode"] = errors.New("offline")
	if tt = open("s3"); len(tt.Texts()) != 0 {
		t.Fatalf("an unknown mode shows %q", tt.Texts())
	}
}

func TestThePickerSitsWithTheSecondaryControls(t *testing.T) {
	h, _, _, _ := start(t, kerneltest.NewStore())
	if len(kernel.Items(h, chat.ComposerPrimary)) != 0 || len(kernel.Items(h, chat.ComposerAccessory)) != 1 {
		t.Fatal("the mode picker is not with the composer's secondary controls")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		for _, e := range kernel.Items(h, chat.ComposerAccessory) {
			kernel.Invoke(h, e, func(v shell.View) { v.Render(c) })
		}
	}, 900, 600)
	tt.Frame()
	if !tt.HasText("Build") {
		t.Fatalf("accessory %q", tt.Texts())
	}
}

func TestOneModeShowsNoPicker(t *testing.T) {
	h, p, a, _ := start(t, kerneltest.NewStore())
	a.ModeList = a.ModeList[:1]
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 2})
	h.Flush()
	if tt := picker(p); tt.HasText("Build") {
		t.Fatalf("a picker for one mode: %q", tt.Texts())
	}
}

// modesOnly provides the backend's modes apart from the rest of it.
type modesOnly struct{ backend *plugintest.Agent }

func (*modesOnly) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "modes-only", Provides: []kernel.Named{agent.ModesKey}}
}
func (m *modesOnly) Setup(c *kernel.Context) error {
	return kernel.Provide[agent.Modes](c, agent.ModesKey, m.backend)
}

// serviceOnly provides the agent service without modes.
type serviceOnly struct{ backend *plugintest.Agent }

func (*serviceOnly) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "service-only", Provides: []kernel.Named{agent.ServiceKey}}
}
func (s *serviceOnly) Setup(c *kernel.Context) error {
	return kernel.Provide[agent.Service](c, agent.ServiceKey, s.backend)
}

func TestModesFollowAProviderThatComesAndGoes(t *testing.T) {
	a := plugintest.NewAgent()
	a.ModeList = []agent.Mode{{ID: "build", Name: "Build"}, {ID: "plan", Name: "Plan"}}
	c := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t,
		func() kernel.Plugin { return &serviceOnly{backend: a} },
		func() kernel.Plugin { return &modesOnly{backend: a} },
		c.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	h.Flush()
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "build" {
		t.Fatalf("with modes: %+v", d)
	}
	h.Disable("modes-only")
	h.Flush()
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "" {
		t.Fatalf("modes outlived their provider: %+v", d)
	}
	h.Enable("modes-only")
	h.Flush()
	if d := plugintest.Outgoing(t, h, chat.Draft{Text: "hi"}); d.Mode != "build" {
		t.Fatalf("a provider enabled later was not noticed: %+v", d)
	}
}
