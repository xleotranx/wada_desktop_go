// Package modes is the composer's mode picker. A new chat starts in the
// chosen mode, which is remembered across launches; a stored conversation
// keeps its own, which the picker shows and changes for it alone. A backend
// without modes keeps its own behavior.
package modes

import (
	"cmp"
	"context"
	"slices"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"

	"github.com/egoist/mygo/ui"
	onechat "github.com/oneo-me/onevra/source/components/chat"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
)

// Plugin is the mode picker.
type Plugin struct {
	ctx   *kernel.Context
	agent agent.Service
	chat  chat.Controller

	modes   []agent.Mode
	sourced bool   // a provider of agent.ModesKey was there at the last load
	attempt uint64 // the connection attempt the modes were loaded for
	load    kernel.Task
	mode    *kernel.Setting[string]
	picker  onechat.PickerState

	// The open stored conversation's mode as the backend last reported it,
	// "" until it has, and the modes chosen for stored conversations.
	session     agent.SessionID
	sessionMode string
	reading     kernel.Task
	chosen      map[agent.SessionID]string
}

// New makes the plugin; the kernel makes one for each activation.
func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID: "modes", Title: "Mode picker",
		Description: "Choose the mode in the composer.",
		Requires:    []kernel.Named{agent.ServiceKey, chat.ControllerKey},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.agent = kernel.Require(c, agent.ServiceKey)
	p.chat = kernel.Require(c, chat.ControllerKey)
	p.mode = kernel.NewSetting(c, "mode", "")
	p.chosen = map[agent.SessionID]string{}
	kernel.On(c, agent.StatusChanged, func(st agent.Status) {
		if st.State == agent.Ready && st.Attempt != p.attempt {
			p.reload()
		}
	})
	kernel.On(c, chat.Changed, p.follow)
	// The modes come from an optional provider; load again when one comes or goes.
	kernel.On(c, kernel.PluginsChanged, func([]kernel.Status) {
		if _, ok := kernel.Use(c, agent.ModesKey); ok != p.sourced && p.agent.Status().State == agent.Ready {
			p.reload()
		}
	})
	if p.agent.Status().State == agent.Ready {
		p.reload()
	}
	// Stamp selection early; attachments, mentions and skills still run afterward.
	kernel.Transform(c, chat.Outgoing, -10, p.outgoing)
	return kernel.Contribute(c, chat.ComposerAccessory, "modes.mode", 0, shell.View{Render: p.view})
}

// reload reads the backend's modes from the current connection; they are best
// effort, and a backend without them has none.
func (p *Plugin) reload() {
	p.attempt = p.agent.Status().Attempt
	modes, ok := kernel.Use(p.ctx, agent.ModesKey)
	p.sourced = ok
	if !ok {
		p.load.Cancel()
		p.modes = nil
		return
	}
	kernel.Go(p.ctx, &p.load, func(ctx context.Context) ([]agent.Mode, error) {
		list, _ := modes.Modes(ctx)
		return list, nil
	}, func(list []agent.Mode, _ error) { p.modes = list })
	p.session = ""
	p.follow(p.chat.Current())
}

// follow reads the mode of the stored conversation that opens. A new chat
// has none yet: its first message gives it one.
func (p *Plugin) follow(conv chat.Conversation) {
	if conv.Session == p.session {
		return
	}
	p.session, p.sessionMode = conv.Session, ""
	p.reading.Cancel()
	modes, ok := kernel.Use(p.ctx, agent.ModesKey)
	if conv.Session == "" || !ok {
		return
	}
	id := conv.Session
	kernel.Go(p.ctx, &p.reading, func(ctx context.Context) (string, error) {
		return modes.SessionMode(ctx, id)
	}, func(mode string, err error) {
		if err == nil && id == p.session {
			p.sessionMode = mode
			p.ctx.Invalidate()
		}
	})
}

// outgoing gives a new chat's first message the chosen mode, and a stored
// conversation's message the mode chosen for it, if any; otherwise the
// conversation keeps its own.
func (p *Plugin) outgoing(d chat.Draft) (chat.Draft, func(), error) {
	switch {
	case d.Mode != "":
	case d.Session == "":
		d.Mode = p.selectedMode()
	default:
		d.Mode = p.chosen[d.Session]
	}
	return d, nil, nil
}

// conversationMode is the mode a stored conversation runs in: the one chosen
// for it, else the backend's, else "" while that is unknown.
func (p *Plugin) conversationMode(id agent.SessionID) string {
	if m, ok := p.chosen[id]; ok {
		return m
	}
	if id == p.session && slices.ContainsFunc(p.modes, func(m agent.Mode) bool { return m.ID == p.sessionMode }) {
		return p.sessionMode
	}
	return ""
}

// selectedMode keeps the label and outgoing mode in step when the backend's
// choices change. A backend without modes keeps its own behavior.
func (p *Plugin) selectedMode() string {
	if len(p.modes) == 0 {
		return ""
	}
	if selected := p.mode.Get(); slices.ContainsFunc(p.modes, func(m agent.Mode) bool { return m.ID == selected }) {
		return selected
	}
	return p.modes[0].ID
}

// view picks the mode for outgoing messages; with fewer than two modes it shows nothing.
//
// A new chat's chosen agent may fix the mode: an external harness keeps its
// own, and a profile's mode shows instead of the choice, which it overrides.
func (p *Plugin) view(c *ui.Context) {
	conv := p.chat.Current()
	start := p.starting(conv)
	if agent.ExternalHarness(cmp.Or(conv.Provider, start.Provider)) || len(p.modes) <= 1 {
		return
	}
	c.Key("mode")
	var options []onechat.Option
	for _, m := range p.modes {
		options = append(options, onechat.Option{ID: m.ID, Label: cmp.Or(m.Name, m.ID), Description: m.Description})
	}
	selected := p.selectedMode()
	if conv.Session != "" {
		if selected = p.conversationMode(conv.Session); selected == "" {
			return // its mode is not known yet
		}
	}
	fullLabel := selected
	for _, o := range options {
		if o.ID == selected {
			fullLabel = o.Label
		}
	}
	if start.Mode != "" {
		fullLabel = start.Mode
		for _, o := range options {
			if o.ID == start.Mode {
				fullLabel = o.Label
			}
		}
		onechat.Chip(c, shortModeLabel(start.Mode, fullLabel), onechat.ChipOptions{ReadOnly: true}).
			Tooltip("Mode: " + fullLabel + ", set by " + start.Profile)
		return
	}
	label := shortModeLabel(selected, fullLabel)
	picked := onechat.Picker(c, &p.picker, onechat.PickerOptions{
		Label: label, Options: options, Selected: selected, Width: 280,
	})
	picked.Trigger.Tooltip("Mode: " + fullLabel)
	if chosen := picked.Chosen; chosen != "" {
		// Choosing is not rendering's job: act once the frame is done.
		p.ctx.Post(func() { p.pick(chosen) })
	}
}

// starting is what the chosen agent fixes for a new chat; a stored
// conversation already has its mode.
func (p *Plugin) starting(conv chat.Conversation) chat.Start {
	if conv.Session != "" {
		return chat.Start{}
	}
	if s, ok := kernel.Use(p.ctx, chat.StarterKey); ok {
		return s.Starting()
	}
	return chat.Start{}
}

func shortModeLabel(id, name string) string {
	switch id {
	case "ask":
		return "Ask"
	case "full":
		return "Auto"
	}
	return name
}

// pick chooses the mode of the open stored conversation, or else new chats'.
func (p *Plugin) pick(chosen string) {
	if id := p.chat.Current().Session; id != "" {
		p.chosen[id] = chosen
		p.ctx.Invalidate()
		return
	}
	p.mode.Set(chosen)
}
