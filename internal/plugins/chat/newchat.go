package chat

import (
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/workspace"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	lucide "wada-desktop-go/internal/icons"
)

// folderGate reports that the page should ask for a folder instead of the
// composer. Asking to work without one opens the composer in the Inbox.
func (p *Plugin) folderGate() bool {
	return p.conv.Session == "" && p.conv.Directory == "" && !p.inbox && p.draft == ""
}

// requirement draws the first setup a new chat needs before it can start,
// such as a connected provider.
func (p *Plugin) requirement(c *ui.Context) bool {
	for _, e := range kernel.Items(p.ctx, chat.Requirements) {
		needed, render := false, false
		kernel.Invoke(p.ctx, e, func(r chat.Requirement) {
			needed = r.Needed == nil || r.Needed()
			render = r.Render != nil
		})
		if !needed || !render {
			continue
		}
		c.Key(e.ID)
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			kernel.Invoke(p.ctx, e, func(r chat.Requirement) { r.Render(c) })
		})
		return true
	}
	return false
}

// askWithoutFolder opens the composer for a chat with no folder. The backend
// answers in its Inbox, with no folder of the user's to read or write.
func (p *Plugin) askWithoutFolder() {
	p.inbox = true
	p.focus = true
	p.ctx.Invalidate()
}

// chooseFolder asks for a folder and gives it to the chat that asked, unless
// the user has moved on while the dialog was open.
func (p *Plugin) chooseFolder() {
	ws, ok := kernel.Use(p.ctx, workspace.ServiceKey)
	if !ok {
		p.host.Toast(ui.Toast{Title: "The folder picker is unavailable"})
		return
	}
	draft := p.conv.DraftID
	ws.ChooseProject(func(w agent.Workspace) {
		if p.conv.DraftID != draft {
			return
		}
		p.SetDirectory(w.Directory)
		p.focus = true
	})
}

// gateChoices is how many of the backend's workspaces the folder gate offers.
const gateChoices = 6

// knownWorkspace is a workspace the folder gate offers by name.
type knownWorkspace struct {
	ID        agent.WorkspaceID
	Name      string
	Directory string
}

// knownWorkspaces lists the backend's active workspaces outside the inbox, in
// the order of their projects, so a new chat can start in one without asking
// for its folder again.
func (p *Plugin) knownWorkspaces() []knownWorkspace {
	ws, ok := kernel.Use(p.ctx, workspace.ServiceKey)
	if !ok {
		return nil
	}
	var known []knownWorkspace
	for _, w := range ws.Workspaces() {
		if pr, ok := ws.Project(w.Project); !ok || pr.Inbox || w.Directory == "" {
			continue
		}
		known = append(known, knownWorkspace{ID: w.ID, Name: ws.Name(w.Directory), Directory: w.Directory})
		if len(known) == gateChoices {
			break
		}
	}
	return known
}

// folderGateView asks for the project that everything else depends on,
// offering the ones the backend already has.
func (p *Plugin) folderGateView(c *ui.Context, pal native.Palette) {
	ui.Column(c).Fill().Center().Padding(32).Children(func() {
		ui.Column(c).AlignItems(ui.Center).MaxWidth(440).Gap(16).Children(func() {
			ui.Box(c).Size(48, 48).Radius(14).Center().Background(pal.Orange.Alpha(.12)).Children(func() {
				ui.Icon(c, lucide.FolderOpen()).FontSize(22).TextColor(pal.Orange)
			})
			ui.Column(c).AlignItems(ui.Center).Gap(7).Children(func() {
				ui.Text(c, "Choose a project").FontSize(24).FontWeight(600).TextColor(pal.Text).TextAlign(ui.Center)
				ui.Text(c, "Wada reads and writes in the project you choose, so the work stays where you can see it.").
					FontSize(13).TextColor(pal.Muted).TextAlign(ui.Center)
			})
			known := p.knownWorkspaces()
			if len(known) > 0 {
				ui.Row(c).Wrap().Justify(ui.Center).Gap(8).Children(func() {
					for _, w := range known {
						c.Key(string(w.ID))
						native.Button(c, w.Name, native.ButtonSecondary).OnClick(func() {
							p.SetDirectory(w.Directory)
							p.focus = true
						})
					}
				})
			}
			add := native.ButtonPrimary
			if len(known) > 0 {
				add = native.ButtonGhost
			}
			ui.Row(c).Gap(8).Children(func() {
				native.Button(c, "Add a project", add).OnClick(p.chooseFolder)
				native.Button(c, "Ask in the Inbox", native.ButtonGhost).OnClick(p.askWithoutFolder)
			})
			ui.Text(c, "You can change the workspace from the composer.").FontSize(11.5).TextColor(pal.Faint).TextAlign(ui.Center)
		})
	})
}

// starterView draws what plugins offer under the composer of an empty new
// chat, then the keys the composer takes.
func (p *Plugin) starterView(c *ui.Context, pal native.Palette) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(14).Padding(10, 24, 22, 24).Children(func() {
		starters := kernel.Items(p.ctx, chat.Starters)
		for i := range starters {
			e := starters[i]
			c.Key(&starters[i])
			kernel.Invoke(p.ctx, e, func(v shell.View) { v.Render(c) })
		}
		p.composerHint(c, pal)
	})
}

// composerHint names the keys the composer takes, then each active trigger.
func (p *Plugin) composerHint(c *ui.Context, pal native.Palette) {
	entries := kernel.Items(p.ctx, chat.Completions)
	var first *kernel.Entry[chat.Completion]
	if len(entries) > 0 {
		first = &entries[0]
	}
	if !p.hintSet || p.hintFirst != first || p.hintN != len(entries) {
		hint := "Enter sends  ·  Shift+Enter adds a line"
		for _, e := range entries {
			if e.Value.Hint != "" {
				hint += "  ·  " + string(e.Value.Trigger) + " " + e.Value.Hint
			}
		}
		p.hint, p.hintFirst, p.hintN, p.hintSet = hint, first, len(entries), true
	}
	ui.Text(c, p.hint).FontSize(11.5).TextColor(pal.Faint)
}
