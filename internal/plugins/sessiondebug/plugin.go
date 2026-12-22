// Package sessiondebug shows a read-only Session Info pane beside the chat:
// assembled system prompt (with Copy), context token breakdown, direct vs
// Code Mode tools, resolved config provenance, and live durable tasks.
package sessiondebug

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/chat"
	contract "wada-desktop-go/internal/contract/sessiondebug"
	"wada-desktop-go/internal/contract/tabs"
	lucide "wada-desktop-go/internal/icons"
)

// CommandID opens Session Info beside the active chat.
const CommandID = "sessiondebug.open"

// Plugin hosts the read-only Session Info companion pane.
type Plugin struct {
	ctx   *kernel.Context
	svc   contract.Service
	chat  chat.Controller
	host  shell.Host
	scope *kernel.Scope

	session string
	info    *contract.Inspection
	loading bool
	problem string
	job     kernel.Task
}

// New makes the plugin; the kernel makes one for each activation.
func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID: "sessiondebug", Title: "Session Info",
		Description: "Read-only prompt, context breakdown, tools, config provenance, and live tasks.",
		Requires:    []kernel.Named{contract.ServiceKey, chat.ControllerKey, shell.HostKey},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.svc = kernel.Require(c, contract.ServiceKey)
	p.chat = kernel.Require(c, chat.ControllerKey)
	p.host = kernel.Require(c, shell.HostKey)
	p.scope = c.NewScope()

	kernel.Contribute(c, tabs.Panes, contract.PaneKind, 45, tabs.PaneKind{
		Title:  func(string) string { return "Session Info" },
		Icon:   lucide.Bug,
		Render: p.renderPane,
		Show:   func(t tabs.Tab) { p.load(t.Ref) },
	})
	kernel.Contribute(c, kernel.Commands, CommandID, 0, kernel.Command{
		Title:   "Session Info",
		Menu:    "View",
		Keys:    []string{"shift+cmd+i"},
		Run:     p.openCurrent,
		Enabled: func() bool { return p.chat.Current().Session != "" },
	})
	kernel.Contribute(c, chat.Work, "sessiondebug.link", 90, chat.WorkSection{
		Title:  "Diagnostics",
		Shown:  func() bool { return p.chat.Current().Session != "" },
		Render: p.renderWorkLink,
	})
	return nil
}

func (p *Plugin) openCurrent() {
	conv := p.chat.Current()
	if conv.Session == "" {
		return
	}
	sid := string(conv.Session)
	p.load(sid)
	if t, ok := kernel.Use(p.ctx, tabs.ServiceKey); ok {
		t.OpenBeside(contract.PaneKind, sid, conv.Directory)
	}
}

func (p *Plugin) load(sessionID string) {
	if sessionID == "" {
		return
	}
	p.session = sessionID
	p.loading = true
	p.problem = ""
	kernel.Go(p.scope, &p.job, func(ctx context.Context) (contract.Inspection, error) {
		return p.svc.InspectSession(ctx, sessionID)
	}, func(insp contract.Inspection, err error) {
		if p.session != sessionID {
			return
		}
		p.loading = false
		if err != nil {
			p.problem = err.Error()
			p.info = nil
		} else {
			p.problem = ""
			p.info = &insp
		}
		p.ctx.Invalidate()
	})
}

func (p *Plugin) renderWorkLink(c *ui.Context) {
	native.Button(c, "Session Info", native.ButtonGhost).OnClick(p.openCurrent)
}

func (p *Plugin) renderPane(c *ui.Context, t tabs.Tab) {
	pal := native.PaletteFor(c)
	c.Key("sessiondebug-" + t.Ref)
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(16).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Text(c, "Session Info").FontSize(15).FontWeight(600).TextColor(pal.Text)
				native.Button(c, "Refresh", native.ButtonGhost).OnClick(func() {
					p.load(t.Ref)
				})
			})
			if p.loading {
				ui.Text(c, "Loading session snapshot…").TextColor(pal.Muted)
				return
			}
			if p.problem != "" {
				ui.Text(c, p.problem).TextColor(pal.Danger)
				return
			}
			if p.info == nil {
				ui.Text(c, "Open a conversation to inspect it.").TextColor(pal.Muted)
				return
			}
			info := p.info

			section(c, pal, "Overview", func() {
				kv(c, pal, "Session", info.Session)
				kv(c, pal, "Model", info.Model)
				kv(c, pal, "Mode", info.Mode)
				kv(c, pal, "Entries", fmt.Sprintf("%d (%d messages)", info.EntryCount, info.MessageCount))
				kv(c, pal, "Est. tokens", fmt.Sprintf("~%d (prompt ~%d)", info.EstimatedTokens, info.SystemPromptTokens))
				kv(c, pal, "Scheduling", info.Scheduling)
				kv(c, pal, "Cost", fmt.Sprintf("$%.4f", info.Cost))
			})

			section(c, pal, "System Prompt", func() {
				native.Button(c, "Copy Prompt", native.ButtonGhost).OnClick(func() {
					_ = p.host.Copy(info.SystemPrompt)
				})
				ui.Text(c, info.SystemPrompt).FontSize(12).TextColor(pal.Text)
			})

			section(c, pal, "Tools", func() {
				kv(c, pal, "Direct", strings.Join(info.DirectTools, ", "))
				kv(c, pal, "Callable (Code Mode)", strings.Join(info.CallableTools, ", "))
			})

			if len(info.Config) > 0 {
				section(c, pal, "Config Provenance", func() {
					for _, cfg := range info.Config {
						label := cfg.ScopeKind
						if cfg.ScopeID != "" {
							label += ":" + cfg.ScopeID
						}
						kv(c, pal, cfg.Key, fmt.Sprintf("%s (%s) %s", label, cfg.Mode, cfg.Summary))
					}
				})
			}

			if len(info.Tasks) > 0 {
				section(c, pal, "Live Durable Tasks", func() {
					for _, task := range info.Tasks {
						kv(c, pal, task.ID, task.Kind+" · "+task.Status)
					}
				})
			}

			if len(info.Messages) > 0 {
				section(c, pal, "Context Breakdown", func() {
					for _, m := range info.Messages {
						kv(c, pal, fmt.Sprintf("#%d %s (~%dt)", m.Index, m.Role, m.EstimatedTokens), m.Preview)
					}
				})
			}
		})
	})
}

func section(c *ui.Context, pal native.Palette, title string, body func()) {
	ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(8).BorderWidth(1).BorderColor(pal.Hairline).Children(func() {
		ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(pal.Muted)
		body()
	})
}

func kv(c *ui.Context, pal native.Palette, k, v string) {
	if v == "" {
		v = "—"
	}
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, k).FontSize(12).TextColor(pal.Muted).Width(140).Shrink(0)
		ui.Text(c, v).FontSize(12).TextColor(pal.Text).Grow(1).MinWidth(0)
	})
}
