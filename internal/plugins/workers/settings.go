package workers

import (
	"cmp"
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/agent"
)

type profileEditorState struct {
	open         bool
	name         string
	description  string
	provider     string
	model        string // "provider/id"
	effort       string
	mode         string
	instructions string
	err          string
	busy         bool
}

func (p *Plugin) profilesSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	svc, hasProfiles := kernel.Use(p.ctx, agent.ProfilesKey)
	ui.Column(c.Key("workers-profiles-settings")).FillWidth().MinWidth(0).Gap(16).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "Agent profiles").FontSize(13.5).FontWeight(500).TextColor(pal.Text).Grow(1).MinWidth(0)
			if hasProfiles && !p.profEdit.open {
				components.Button(c.Key("new-profile"), "New Profile", components.ButtonSecondary).OnClick(func() {
					p.profEdit = profileEditorState{open: true, provider: "pig", mode: "ask"}
					p.ctx.Invalidate()
				})
			}
		})

		if p.profEdit.err != "" {
			ui.Text(c, p.profEdit.err).FontSize(12.5).TextColor(pal.Danger)
		}

		if p.profEdit.open && hasProfiles {
			p.profileEditorForm(c, pal, svc)
		}

		if len(p.profiles) == 0 {
			ui.Text(c, "No agent profiles configured yet.").FontSize(12.5).TextColor(pal.Muted)
			return
		}
		for _, pr := range p.profiles {
			prof := pr
			ui.Row(c.Key("profile-row-"+prof.Name)).FillWidth().AlignItems(ui.Center).Gap(8).
				Padding(8, 10, 8, 10).Radius(8).Background(pal.Raised).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					meta := cmp.Or(prof.Provider, "pig")
					if !prof.Model.IsZero() {
						meta += " · " + prof.Model.Provider + "/" + prof.Model.ID
					}
					if prof.Effort != "" {
						meta += " (" + prof.Effort + ")"
					}
					if prof.Mode != "" {
						meta += " · " + prof.Mode
					}
					if prof.Source == agent.ProfileProject {
						meta += " · wada.json"
					}
					ui.Text(c, prof.Name).FontSize(13).FontWeight(500).TextColor(pal.Text).SingleLine().Ellipsis("…")
					ui.Text(c, meta).FontSize(11.5).TextColor(pal.Muted).SingleLine().Ellipsis("…")
					if prof.Description != "" {
						ui.Text(c, prof.Description).FontSize(12).TextColor(pal.Muted).SingleLine().Ellipsis("…")
					}
				})
				if prof.Source == agent.ProfileUser && hasProfiles {
					components.Button(c.Key("edit-"+prof.Name), "Edit", components.ButtonGhost).OnClick(func() {
						modelStr := ""
						if !prof.Model.IsZero() {
							modelStr = prof.Model.Provider + "/" + prof.Model.ID
						}
						p.profEdit = profileEditorState{
							open:         true,
							name:         prof.Name,
							description:  prof.Description,
							provider:     cmp.Or(prof.Provider, "pig"),
							model:        modelStr,
							effort:       prof.Effort,
							mode:         cmp.Or(prof.Mode, "ask"),
							instructions: prof.Instructions,
						}
						p.ctx.Invalidate()
					})
					components.Button(c.Key("delete-"+prof.Name), "Delete", components.ButtonGhost).OnClick(func() {
						p.deleteUserProfile(svc, prof.Name)
					})
				}
			})
		}
	})
}

func (p *Plugin) profileEditorForm(c *ui.Context, pal native.Palette, svc agent.Profiles) {
	ui.Column(c.Key("profile-editor")).FillWidth().MinWidth(0).Gap(8).
		Padding(12, 12, 12, 12).Radius(8).Background(pal.Raised).Children(func() {
		ui.Box(c.Key("prof-name")).FillWidth().Children(func() {
			components.TextBox(c, &p.profEdit.name, components.TextBoxOptions{}).
				FillWidth().Placeholder("Profile name (e.g. reviewer)").Label("Name")
		})
		ui.Box(c.Key("prof-desc")).FillWidth().Children(func() {
			components.TextBox(c, &p.profEdit.description, components.TextBoxOptions{}).
				FillWidth().Placeholder("Short description").Label("Description")
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Box(c.Key("prof-provider")).Grow(1).MinWidth(0).Children(func() {
				components.TextBox(c, &p.profEdit.provider, components.TextBoxOptions{}).
					FillWidth().Placeholder("pig, claude, codex, opencode, gemini").Label("Harness")
			})
			ui.Box(c.Key("prof-mode")).Grow(1).MinWidth(0).Children(func() {
				components.TextBox(c, &p.profEdit.mode, components.TextBoxOptions{}).
					FillWidth().Placeholder("ask or full").Label("Mode")
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Box(c.Key("prof-model")).Grow(1).MinWidth(0).Children(func() {
				components.TextBox(c, &p.profEdit.model, components.TextBoxOptions{}).
					FillWidth().Placeholder("provider/model-id (optional)").Label("Model")
			})
			ui.Box(c.Key("prof-effort")).Grow(1).MinWidth(0).Children(func() {
				components.TextBox(c, &p.profEdit.effort, components.TextBoxOptions{}).
					FillWidth().Placeholder("low, medium, high (optional)").Label("Effort")
			})
		})
		ui.Box(c.Key("prof-instructions")).FillWidth().Children(func() {
			components.TextBox(c, &p.profEdit.instructions, components.TextBoxOptions{}).
				FillWidth().Placeholder("Opening instructions for this agent").Label("Instructions")
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			saveLabel := "Save Profile"
			if p.profEdit.busy {
				saveLabel = "Saving…"
			}
			components.Button(c.Key("prof-save"), saveLabel, components.ButtonPrimary).OnClick(func() {
				p.saveUserProfile(svc)
			})
			components.Button(c.Key("prof-cancel"), "Cancel", components.ButtonGhost).OnClick(func() {
				p.profEdit = profileEditorState{}
				p.ctx.Invalidate()
			})
		})
	})
}

func parseProfileModel(raw, effort string) agent.ModelRef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return agent.ModelRef{Variant: strings.TrimSpace(effort)}
	}
	prov, id, ok := strings.Cut(raw, "/")
	if !ok {
		return agent.ModelRef{ID: raw, Variant: strings.TrimSpace(effort)}
	}
	return agent.ModelRef{
		Provider: strings.TrimSpace(prov),
		ID:       strings.TrimSpace(id),
		Variant:  strings.TrimSpace(effort),
	}
}

func (p *Plugin) saveUserProfile(svc agent.Profiles) {
	if p.profEdit.busy {
		return
	}
	pr := agent.Profile{
		Name:         strings.TrimSpace(p.profEdit.name),
		Description:  strings.TrimSpace(p.profEdit.description),
		Provider:     strings.TrimSpace(p.profEdit.provider),
		Model:        parseProfileModel(p.profEdit.model, p.profEdit.effort),
		Effort:       strings.TrimSpace(p.profEdit.effort),
		Mode:         strings.TrimSpace(p.profEdit.mode),
		Instructions: strings.TrimSpace(p.profEdit.instructions),
	}
	p.profEdit.busy = true
	p.profEdit.err = ""
	p.ctx.Invalidate()
	kernel.Go(p.ctx, &p.saveProfile, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, svc.SaveProfile(ctx, pr)
	}, func(_ struct{}, err error) {
		p.profEdit.busy = false
		if err != nil {
			p.profEdit.err = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.profEdit = profileEditorState{}
		p.reloadProfiles()
		p.ctx.Invalidate()
	})
}

func (p *Plugin) deleteUserProfile(svc agent.Profiles, name string) {
	p.profEdit.err = ""
	kernel.Go(p.ctx, &p.deleteProfile, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, svc.DeleteProfile(ctx, name)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.profEdit.err = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.reloadProfiles()
		p.ctx.Invalidate()
	})
}
