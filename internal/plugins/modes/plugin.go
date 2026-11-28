// Package modes is the composer's mode picker. The chosen mode applies to
// every outgoing message and is remembered across launches; a backend without
// modes keeps its own behavior.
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
	kernel.On(c, agent.StatusChanged, func(st agent.Status) {
		if st.State == agent.Ready && st.Attempt != p.attempt {
			p.reload()
		}
	})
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
}

func (p *Plugin) outgoing(d chat.Draft) (chat.Draft, func(), error) {
	if d.Mode == "" {
		d.Mode = p.selectedMode()
	}
	return d, nil, nil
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
func (p *Plugin) view(c *ui.Context) {
	if agent.ExternalHarness(p.chat.Current().Provider) || len(p.modes) <= 1 {
		return
	}
	c.Key("mode")
	var options []onechat.Option
	for _, m := range p.modes {
		options = append(options, onechat.Option{ID: m.ID, Label: cmp.Or(m.Name, m.ID), Description: m.Description})
	}
	selected := p.selectedMode()
	fullLabel := selected
	for _, o := range options {
		if o.ID == selected {
			fullLabel = o.Label
		}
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

func shortModeLabel(id, name string) string {
	switch id {
	case "ask":
		return "Ask"
	case "full":
		return "Auto"
	}
	return name
}

func (p *Plugin) pick(chosen string) {
	p.mode.Set(chosen)
}
