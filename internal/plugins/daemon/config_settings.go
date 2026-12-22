package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/workspace"
	"wada-desktop-go/internal/protocol"
)

type defaultsForm struct {
	loaded        bool
	scopeKind     string // "global", "project", or "workspace"
	scopeID       string
	effective     protocol.EffectiveConfig
	instructions  string
	mode          string
	codemode      string // "inherit", "on", "off"
	disabledTools string
	mcpName       string
	mcpURL        string
	mcpToken      string
	message       string
	err           string

	loadTask kernel.Task
	saveTask kernel.Task
}

func (d *defaultsForm) cancel() {
	d.loadTask.Cancel()
	d.saveTask.Cancel()
}

func (p *Plugin) resetDefaults() {
	p.defaults.cancel()
	p.defaults = defaultsForm{
		scopeKind: "global",
		codemode:  "inherit",
	}
}

func (d *defaultsForm) ensureScope() {
	if d.scopeKind == "" {
		d.scopeKind = "global"
	}
	if d.codemode == "" {
		d.codemode = "inherit"
	}
}

func (p *Plugin) loadDefaults(keepMessage bool) {
	d := &p.defaults
	d.ensureScope()
	cli, err := p.current()
	if err != nil {
		d.err = err.Error()
		return
	}
	req := protocol.ConfigScopeRequest{}
	switch d.scopeKind {
	case "project":
		req.Project = d.scopeID
	case "workspace":
		req.Workspace = d.scopeID
	}
	d.err = ""
	if !keepMessage {
		d.message = ""
	}
	d.loaded = true
	kernel.Go(p.ctx, &d.loadTask, func(ctx context.Context) (protocol.EffectiveConfig, error) {
		return cli.EffectiveConfig(ctx, req)
	}, func(eff protocol.EffectiveConfig, err error) {
		if err != nil {
			d.err = err.Error()
			return
		}
		d.effective = eff
		d.instructions = eff.Instructions
		d.mode = eff.ModeDefault
		d.disabledTools = strings.Join(eff.DisabledTools, ", ")
		switch {
		case eff.Codemode == nil:
			d.codemode = "inherit"
		case *eff.Codemode:
			d.codemode = "on"
		default:
			d.codemode = "off"
		}
		p.ctx.Invalidate()
	})
}

func (p *Plugin) setDefault(key, mode string, value any, msg string) {
	d := &p.defaults
	d.ensureScope()
	cli, err := p.current()
	if err != nil {
		d.err = err.Error()
		return
	}
	raw, err := json.Marshal(value)
	if err != nil {
		d.err = err.Error()
		return
	}
	req := protocol.ConfigSetRequest{
		ScopeKind: d.scopeKind,
		ScopeID:   d.scopeID,
		Key:       key,
		Mode:      mode,
		Value:     raw,
	}
	d.err, d.message = "", ""
	kernel.Go(p.ctx, &d.saveTask, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, cli.SetScopedConfig(ctx, req)
	}, func(_ struct{}, err error) {
		if err != nil {
			d.err = err.Error()
			return
		}
		d.message = msg
		p.loadDefaults(true)
	})
}

func (p *Plugin) clearDefault(key, msg string) {
	d := &p.defaults
	d.ensureScope()
	cli, err := p.current()
	if err != nil {
		d.err = err.Error()
		return
	}
	req := protocol.ConfigClearRequest{
		ScopeKind: d.scopeKind,
		ScopeID:   d.scopeID,
		Key:       key,
	}
	d.err, d.message = "", ""
	kernel.Go(p.ctx, &d.saveTask, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, cli.ClearScopedConfig(ctx, req)
	}, func(_ struct{}, err error) {
		if err != nil {
			d.err = err.Error()
			return
		}
		d.message = msg
		p.loadDefaults(true)
	})
}

func (p *Plugin) defaultsSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	d := &p.defaults
	d.ensureScope()

	ui.Column(c.Key("agent-defaults-settings")).FillWidth().MinWidth(0).MaxWidth(640).Gap(20).Children(func() {
		if p.status.State != agent.Ready {
			ui.Text(c, "Connect to wadad to edit scoped defaults.").FontSize(13).TextColor(pal.Muted)
			return
		}
		p.defaultsScopeBar(c, pal)
		if d.err != "" {
			ui.Text(c, d.err).FontSize(12).TextColor(pal.Danger)
		}
		if d.message != "" {
			ui.Text(c, d.message).FontSize(12).TextColor(pal.Muted)
		}
		p.defaultsInstructionsBlock(c, pal)
		p.defaultsBehaviorBlock(c, pal)
		p.defaultsMCPBlock(c, pal)
		p.defaultsProvenanceBlock(c, pal)
	})
}

func (p *Plugin) defaultsScopeBar(c *ui.Context, pal native.Palette) {
	d := &p.defaults
	ui.Column(c.Key("defaults-scope")).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Text(c, "Scope").FontSize(12).FontWeight(600).TextColor(pal.Muted)
			native.Button(c, "Refresh", native.ButtonGhost).OnClick(func() { p.loadDefaults(false) })
		})
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			style := native.ButtonGhost
			if d.scopeKind == "global" {
				style = native.ButtonSecondary
			}
			native.Button(c.Key("scope-global"), "Global", style).OnClick(func() {
				d.scopeKind, d.scopeID = "global", ""
				p.loadDefaults(false)
			})
			if ws, ok := kernel.Use(p.ctx, workspace.ServiceKey); ok {
				for _, pr := range ws.Projects() {
					proj := pr
					st := native.ButtonGhost
					if d.scopeKind == "project" && d.scopeID == string(proj.ID) {
						st = native.ButtonSecondary
					}
					label := proj.Name
					if label == "" {
						label = string(proj.ID)
					}
					native.Button(c.Key("scope-proj-"+string(proj.ID)), "Project: "+label, st).OnClick(func() {
						d.scopeKind, d.scopeID = "project", string(proj.ID)
						p.loadDefaults(false)
					})
				}
				for _, w := range ws.Workspaces() {
					sp := w
					st := native.ButtonGhost
					if d.scopeKind == "workspace" && d.scopeID == string(sp.ID) {
						st = native.ButtonSecondary
					}
					label := sp.Title
					if label == "" {
						label = sp.Branch
					}
					if label == "" {
						label = string(sp.ID)
					}
					native.Button(c.Key("scope-ws-"+string(sp.ID)), "Workspace: "+label, st).OnClick(func() {
						d.scopeKind, d.scopeID = "workspace", string(sp.ID)
						p.loadDefaults(false)
					})
				}
			}
		})
	})
}

func (p *Plugin) defaultsInstructionsBlock(c *ui.Context, pal native.Palette) {
	d := &p.defaults
	ui.Column(c.Key("defaults-instructions")).FillWidth().Padding(12).Gap(8).Radius(8).BorderWidth(1).BorderColor(pal.Hairline).Children(func() {
		ui.Text(c, "Instructions").FontSize(13).FontWeight(600).TextColor(pal.Text)
		ui.Box(c.Key("defaults-instructions-input")).FillWidth().Children(func() {
			native.TextBox(c, &d.instructions, native.TextBoxOptions{Multiline: true}).FillWidth().Height(96).Placeholder("Extra system instructions for this scope…")
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			native.Button(c, "Save Override", native.ButtonPrimary).OnClick(func() {
				p.setDefault("instructions", "override", d.instructions, "Saved instructions override.")
			})
			native.Button(c, "Append", native.ButtonSecondary).OnClick(func() {
				p.setDefault("instructions", "append", d.instructions, "Saved instructions append.")
			})
			native.Button(c, "Clear", native.ButtonGhost).OnClick(func() {
				p.clearDefault("instructions", "Cleared instructions override.")
			})
		})
	})
}

func (p *Plugin) defaultsBehaviorBlock(c *ui.Context, pal native.Palette) {
	d := &p.defaults
	ui.Column(c.Key("defaults-behavior")).FillWidth().Padding(12).Gap(10).Radius(8).BorderWidth(1).BorderColor(pal.Hairline).Children(func() {
		ui.Text(c, "Behavior").FontSize(13).FontWeight(600).TextColor(pal.Text)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "Default mode").FontSize(12).TextColor(pal.Muted).Width(110).Shrink(0)
			askStyle, fullStyle := native.ButtonGhost, native.ButtonGhost
			if d.mode == "ask" {
				askStyle = native.ButtonSecondary
			}
			if d.mode == "full" {
				fullStyle = native.ButtonSecondary
			}
			native.Button(c.Key("mode-ask"), "Ask", askStyle).OnClick(func() {
				p.setDefault("mode_default", "override", "ask", "Default mode set to ask.")
			})
			native.Button(c.Key("mode-full"), "Full", fullStyle).OnClick(func() {
				p.setDefault("mode_default", "override", "full", "Default mode set to full.")
			})
			native.Button(c.Key("mode-clear"), "Inherit", native.ButtonGhost).OnClick(func() {
				p.clearDefault("mode_default", "Cleared default mode.")
			})
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "Code Mode").FontSize(12).TextColor(pal.Muted).Width(110).Shrink(0)
			onStyle, offStyle, inhStyle := native.ButtonGhost, native.ButtonGhost, native.ButtonGhost
			switch d.codemode {
			case "on":
				onStyle = native.ButtonSecondary
			case "off":
				offStyle = native.ButtonSecondary
			default:
				inhStyle = native.ButtonSecondary
			}
			native.Button(c.Key("cm-on"), "Enabled", onStyle).OnClick(func() {
				p.setDefault("codemode", "override", true, "Code Mode enabled.")
			})
			native.Button(c.Key("cm-off"), "Disabled", offStyle).OnClick(func() {
				p.setDefault("codemode", "override", false, "Code Mode disabled.")
			})
			native.Button(c.Key("cm-inherit"), "Inherit", inhStyle).OnClick(func() {
				p.clearDefault("codemode", "Cleared Code Mode override.")
			})
		})
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, "Disabled tools (comma-separated)").FontSize(12).TextColor(pal.Muted)
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Box(c.Key("defaults-disabled-tools")).Grow(1).MinWidth(0).Children(func() {
					native.TextBox(c, &d.disabledTools, native.TextBoxOptions{}).FillWidth().Placeholder("e.g. bash, fetch")
				})
				native.Button(c, "Save", native.ButtonSecondary).OnClick(func() {
					var list []string
					for _, part := range strings.Split(d.disabledTools, ",") {
						if t := strings.TrimSpace(part); t != "" {
							list = append(list, t)
						}
					}
					p.setDefault("disabled_tools", "override", list, "Saved disabled tools.")
				})
				native.Button(c, "Clear", native.ButtonGhost).OnClick(func() {
					p.clearDefault("disabled_tools", "Cleared disabled tools.")
				})
			})
		})
	})
}

func (p *Plugin) defaultsMCPBlock(c *ui.Context, pal native.Palette) {
	d := &p.defaults
	ui.Column(c.Key("defaults-mcp")).FillWidth().Padding(12).Gap(8).Radius(8).BorderWidth(1).BorderColor(pal.Hairline).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, "External MCP Servers").FontSize(13).FontWeight(600).TextColor(pal.Text)
			native.Button(c.Key("mcp-clear"), "Clear All", native.ButtonGhost).OnClick(func() {
				p.clearDefault("mcp_servers", "Cleared MCP servers.")
			})
		})
		for i, srv := range d.effective.MCPServers {
			s := srv
			idx := i
			ui.Row(c.Key(fmt.Sprintf("mcp-row-%d-%s", idx, s.Name))).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Text(c, s.Name+" · "+s.URL).FontSize(12).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				native.Button(c.Key(fmt.Sprintf("mcp-rm-%d", idx)), "Remove", native.ButtonGhost).OnClick(func() {
					next := make([]protocol.MCPServerConfig, 0, len(d.effective.MCPServers))
					for j, cur := range d.effective.MCPServers {
						if j != idx {
							next = append(next, cur)
						}
					}
					p.setDefault("mcp_servers", "override", next, "Removed MCP server "+s.Name+".")
				})
			})
		}
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			ui.Box(c.Key("mcp-name")).Width(120).Children(func() {
				native.TextBox(c, &d.mcpName, native.TextBoxOptions{}).FillWidth().Placeholder("Name")
			})
			ui.Box(c.Key("mcp-url")).Grow(1).MinWidth(0).Children(func() {
				native.TextBox(c, &d.mcpURL, native.TextBoxOptions{}).FillWidth().Placeholder("https://example/mcp")
			})
			ui.Box(c.Key("mcp-token")).Width(120).Children(func() {
				native.TextBox(c, &d.mcpToken, native.TextBoxOptions{}).FillWidth().Placeholder("Token (opt)").Password()
			})
			native.Button(c.Key("mcp-add"), "Add", native.ButtonSecondary).OnClick(func() {
				name, url := strings.TrimSpace(d.mcpName), strings.TrimSpace(d.mcpURL)
				if name == "" || url == "" {
					d.err = "MCP server name and URL are required."
					return
				}
				next := append([]protocol.MCPServerConfig{}, d.effective.MCPServers...)
				next = append(next, protocol.MCPServerConfig{Name: name, URL: url, Token: strings.TrimSpace(d.mcpToken)})
				d.mcpName, d.mcpURL, d.mcpToken = "", "", ""
				p.setDefault("mcp_servers", "override", next, "Added MCP server "+name+".")
			})
		})
	})
}

func (p *Plugin) defaultsProvenanceBlock(c *ui.Context, pal native.Palette) {
	d := &p.defaults
	if len(d.effective.Provenance) == 0 {
		return
	}
	ui.Column(c.Key("defaults-provenance")).FillWidth().Padding(12).Gap(6).Radius(8).BorderWidth(1).BorderColor(pal.Hairline).Children(func() {
		ui.Text(c, "Effective Provenance").FontSize(12).FontWeight(600).TextColor(pal.Muted)
		for _, prov := range d.effective.Provenance {
			src := prov.ScopeKind
			if prov.ScopeID != "" {
				src += ":" + prov.ScopeID
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, prov.Key).FontSize(12).TextColor(pal.Muted).Width(130).Shrink(0)
				ui.Text(c, fmt.Sprintf("%s (%s) %s", src, prov.Mode, prov.Summary)).FontSize(12).TextColor(pal.Text).Grow(1).MinWidth(0)
			})
		}
	})
}
