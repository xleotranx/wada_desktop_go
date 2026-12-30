package tabs

import (
	"cmp"
	"slices"
	"strconv"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/tabs"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/settings"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	lucide "wada-desktop-go/internal/icons"
)

const (
	// Tabs are pills as tall as the strip's buttons, centered in the strip.
	tabHeight   = controlSize
	tabMaxWidth = 220
	tabMinWidth = 80
	tabGap      = 4
	closeSize   = 18
	controlSize = 28
)

// strip draws the space switcher, then the space's tabs and the pages, the
// overflow menu when some do not fit, the new-chat button, and search and
// settings at the end. The tabs are fitted to the width their row had in
// the previous frame.
func (p *Plugin) strip(c *ui.Context) {
	pal := native.PaletteFor(c)
	ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
		c.Key("space")
		p.switcher(c, pal)
		c.Key("tabs")
		row := ui.Row(c).Grow(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Gap(tabGap).Clip()
		width := row.Bounds().W
		if width <= 0 && len(p.tabs) > 0 {
			// Not laid out yet: draw everything once, then fit.
			c.Services().Invalidate()
		}
		p.shown = p.visibleInto(p.shown)
		var shown, hidden []tabs.Tab
		shown, hidden, p.fitted = fit(p.shown, p.active, width-newButtonWidth, p.fitted)
		row.Children(func() {
			for _, t := range shown {
				c.Key(t.ID)
				p.tab(c, pal, t)
			}
			if len(hidden) > 0 {
				c.Key("more")
				p.overflow(c, pal, hidden)
			}
			c.Key("new")
			add := ui.ButtonBase(c).Label("New chat").Tooltip("New chat  ⌘N").Size(controlSize, controlSize).Radius(7).
				Center().Shrink(0).Margin(0, 0, 0, 4).Cursor(ui.CursorPointer)
			if add.Hovered() {
				add.Background(pal.Hover)
			}
			add.OnClick(p.newChat)
			add.Children(func() { ui.Icon(c, lucide.Plus()).FontSize(15).TextColor(pal.Muted) })
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(2).Children(func() {
			for _, e := range kernel.Items(p.ctx, tabs.EndActions) {
				c.Key(e.ID)
				kernel.Invoke(p.ctx, e, func(a tabs.EndAction) {
					p.endButton(c, pal, a.Label, a.Tooltip, a.Icon(), func() {
						// Opening a dialog is not the click handler's job.
						p.ctx.Post(func() { kernel.Invoke(p.ctx, e, func(a tabs.EndAction) { a.Run() }) })
					})
				})
			}
			if p.hasPage(settings.PageID) {
				c.Key("settings")
				p.endButton(c, pal, "Settings", "Settings  ⌘,", lucide.Settings(), func() { p.host.ShowPage(settings.PageID) })
			}
		})
	})
}

// spaceName is what the strip calls a space: its workspace's name.
func (p *Plugin) spaceName(space string) string { return p.ws.Name(space) }

// switcher is the space on show, in its project color, opening the list of
// spaces.
func (p *Plugin) switcher(c *ui.Context, pal native.Palette) {
	name := p.spaceName(p.space)
	b := ui.ButtonBase(c).Label("Space "+name).Height(controlSize).MaxWidth(220).Padding(0, 8).Radius(8).Gap(7).AlignItems(ui.Center).Shrink(0).
		Cursor(ui.CursorPointer)
	if !p.switching { // the tooltip would cover the list
		dir := p.space
		if box, ok := p.ws.At(""); ok && dir == "" {
			dir = box.Directory
		}
		b.Tooltip(native.Tilde(cmp.Or(dir, "the agent's default folder")))
	}
	switch {
	case p.switching:
		b.Background(pal.Selected)
	case b.Hovered():
		b.Background(pal.Hover)
	}
	b.OnClick(func() { p.switching = !p.switching })
	b.Children(func() {
		p.spaceDot(c, pal, p.space)
		ui.Text(c, name).FontSize(14).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if p.elsewhere() != tabs.Idle {
			ui.Box(c).Size(6, 6).Radius(3).Background(pal.Orange).Shrink(0).Label("Activity in another space")
		}
		ui.Icon(c, lucide.ChevronsUpDown()).FontSize(12).TextColor(pal.Faint).Shrink(0)
	})
	native.Popover(c, b, &p.switching, func(panel ui.Element) {
		panel.Label("Spaces").Width(280).Gap(2).Children(func() { p.spaces(c, pal) })
	})
}

// spaces lists the workspaces to switch between, then what acts on them.
func (p *Plugin) spaces(c *ui.Context, pal native.Palette) {
	ui.Text(c, "Spaces").FontSize(11.5).FontWeight(600).TextColor(pal.Faint).Padding(2, 8, 4, 8)
	// A project with more than one workspace shows its name above them.
	count := map[agent.ProjectID]int{}
	for _, w := range p.ws.Workspaces() {
		count[w.Project]++
	}
	var heading agent.ProjectID
	for _, folder := range p.spaceList() {
		w, known := p.ws.At(folder)
		nested := known && count[w.Project] > 1
		if nested && w.Project != heading {
			heading = w.Project
			if pr, ok := p.ws.Project(w.Project); ok {
				c.Key("project:" + string(pr.ID))
				ui.Text(c, pr.Name).FontSize(12).FontWeight(500).TextColor(pal.Muted).Padding(6, 8, 2, 8).SingleLine().Ellipsis("…")
			}
		} else if !nested {
			heading = ""
		}
		c.Key("space:" + folder)
		n, state := 0, tabs.Idle
		for _, t := range p.tabs {
			if t.Kind != tabs.Page && t.Folder == folder {
				n++
				state = busier(state, p.state(t))
			}
		}
		current := folder == p.space
		row := ui.ButtonBase(c).Label("Switch to "+p.spaceName(folder)).FillWidth().Height(30).Padding(0, 8).Radius(6).Gap(8).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if nested {
			row.Padding(0, 8, 0, 20)
		}
		if current {
			row.Background(pal.Selected)
		} else if row.Hovered() {
			row.Background(pal.Hover)
		}
		row.OnClick(func() {
			p.switching = false
			p.showSpace(folder)
		})
		row.Children(func() {
			p.spaceDot(c, pal, folder)
			ui.Text(c, p.spaceName(folder)).FontSize(13).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			stateMark(c, pal, state)
			if n > 0 {
				ui.Text(c, strconv.Itoa(n)).FontSize(12).TextColor(pal.Faint).FontFeatures("tnum").Shrink(0)
			}
			check := ui.Icon(c, lucide.Check()).FontSize(13).TextColor(pal.Text).Shrink(0)
			if !current {
				check.Opacity(0)
			}
		})
	}
	ui.Box(c).FillWidth().Height(1).Background(pal.Hairline).Margin(4, 0)
	action := func(label string, run func()) {
		c.Key(label)
		b := ui.ButtonBase(c).Label(label).FillWidth().Height(30).Padding(0, 8).Radius(6).AlignItems(ui.Center).
			Justify(ui.Start).Cursor(ui.CursorPointer)
		if b.Hovered() {
			b.Background(pal.Hover)
		}
		b.OnClick(func() {
			p.switching = false
			run()
		})
		b.Children(func() { ui.Text(c, label).FontSize(13).TextColor(pal.Text).SingleLine().Ellipsis("…") })
	}
	space := p.space
	action("New Chat in "+p.spaceName(space), func() { p.openDraft(space) })
	action("Add Project…", func() { p.ws.ChooseProject(func(w agent.Workspace) { p.openDraft(p.spaceOf(w.Directory)) }) })
	if p.hasCommand(newWorkspaceID) {
		action("New Workspace…", func() { p.runCommand(newWorkspaceID) })
	}
	if p.hasCommand(restoreWorkspaceID) {
		action("Restore Workspace…", func() { p.runCommand(restoreWorkspaceID) })
	}
	if w, ok := p.ws.At(space); ok && space != "" {
		if w.Isolation == agent.IsolateProject {
			action("Remove “"+p.spaceName(space)+"”…", func() { p.removing, p.removeOn = space, true })
		} else if p.hasCommand(archiveWorkspaceID) {
			action("Archive “"+p.spaceName(space)+"”…", func() { p.runCommand(archiveWorkspaceID) })
		}
	}
	if p.hasPage(settings.PageID) {
		action("Tab Settings…", func() { p.host.ShowPage(settings.PageID) })
	}
}

// spaceList is every space: the active workspaces, the inbox last, then the
// directories open tabs work in that no active workspace has.
func (p *Plugin) spaceList() []string {
	var out []string
	for _, w := range p.ws.Workspaces() {
		if sp := p.spaceOf(w.Directory); !slices.Contains(out, sp) {
			out = append(out, sp)
		}
	}
	for _, t := range p.tabs {
		if t.Kind != tabs.Page && !slices.Contains(out, t.Folder) {
			out = append(out, t.Folder)
		}
	}
	if !slices.Contains(out, p.space) {
		out = append(out, p.space)
	}
	return out
}

// elsewhere is what the other spaces' conversations are doing, the most
// urgent first: waiting for the user, then unread.
func (p *Plugin) elsewhere() tabs.State {
	state := tabs.Idle
	for _, t := range p.tabs {
		if t.Kind == tabs.Conversation && t.Folder != p.space {
			if s := p.state(t); s == tabs.Waiting || s == tabs.Unread {
				state = busier(state, s)
			}
		}
	}
	return state
}

// busier is the state of the two that asks more of the user.
func busier(a, b tabs.State) tabs.State {
	rank := func(s tabs.State) int {
		switch s {
		case tabs.Waiting:
			return 3
		case tabs.Unread:
			return 2
		case tabs.Working:
			return 1
		case tabs.Idle:
		}
		return 0
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func (p *Plugin) spaceDot(c *ui.Context, pal native.Palette, folder string) {
	color := pal.Faint
	if folder != "" {
		color = pal.Projects[p.colorIndex(folder)].Mark
	}
	ui.Box(c).Size(8, 8).Radius(4).Background(color).Shrink(0)
}

// tab is as wide as its title, up to tabMaxWidth. The close button sits over
// its end and shows on the active tab, on hover and on focus; only the active
// tab keeps room for it.
func (p *Plugin) tab(c *ui.Context, pal native.Palette, t tabs.Tab) {
	id, title := t.ID, t.Title
	active := id == p.active
	b := ui.ButtonBase(c).Label(title).MaxWidth(tabMaxWidth).MinWidth(tabMinWidth).Shrink(1).Height(tabHeight).
		Radius(8).Cursor(ui.CursorPointer)
	fill := pal.StripBg
	switch {
	case active:
		fill = pal.ActiveTab
		b.Shadow(0, 1, 2, 0, pal.Text.Alpha(.08))
	case b.Hovered():
		fill = pal.Hover
	}
	if fill != pal.StripBg {
		b.Background(fill)
	}
	b.OnClick(func() { p.Select(id) })
	b.ContextMenu(func(m *ui.Menu) { p.tabMenu(m, t) })
	b.Children(func() {
		end := float32(10)
		if active {
			end = 4 + closeSize + 4
		}
		ui.Row(c).Fill().MinWidth(0).AlignItems(ui.Center).Gap(5).Padding(0, end, 0, 10).Children(func() {
			p.marker(c, pal, t)
			text := pal.Muted
			if active {
				text = pal.Text
			}
			ui.Text(c, title).FontSize(14).TextColor(text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		})
		c.Key("close")
		x := ui.ButtonBase(c).Label("Close "+title).Size(closeSize, closeSize).Radius(5).Center().
			Absolute().Right(4).Top((tabHeight - closeSize) / 2).Background(fill).Cursor(ui.CursorPointer)
		if x.Hovered() {
			x.Background(pal.Selected)
		}
		// Keep the button mounted so Tab reaches it on any tab.
		if !active && !b.Hovered() && !x.Focused() {
			x.Opacity(0)
		}
		x.OnClick(func() { p.Close(id) })
		x.Children(func() { ui.Icon(c, lucide.X()).FontSize(11).TextColor(pal.Muted) })
	})
}

// marker shows what a tab's conversation is doing; a new chat shows a plus.
func (p *Plugin) marker(c *ui.Context, pal native.Palette, t tabs.Tab) {
	state := tabs.Idle
	if t.Kind != tabs.Draft {
		state = p.state(t)
	}
	switch {
	case state != tabs.Idle:
		stateMark(c, pal, state)
	case t.Kind == tabs.Draft:
		ui.Icon(c, lucide.Plus()).FontSize(12).TextColor(pal.Muted).Shrink(0)
	case t.Kind == tabs.Pane:
		p.invokePane(t.Pane, func(k tabs.PaneKind) {
			if k.Icon != nil {
				ui.Icon(c, k.Icon()).FontSize(12).TextColor(pal.Muted).Shrink(0)
			}
		})
	}
}

// stateMark is a conversation's state as a small mark; idle shows none.
func stateMark(c *ui.Context, pal native.Palette, state tabs.State) {
	switch state {
	case tabs.Working:
		ui.Icon(c, lucide.LoaderCircle()).FontSize(12).TextColor(pal.Muted).Shrink(0).Label("Working")
	case tabs.Waiting:
		ui.Box(c).Size(8, 8).Radius(2).Background(pal.Waiting).Shrink(0).Label("Waiting for you")
	case tabs.Unread:
		ui.Box(c).Size(7, 7).Radius(4).Background(pal.Text).Shrink(0).Label("Unread")
	case tabs.Idle:
	}
}

func (p *Plugin) endButton(c *ui.Context, pal native.Palette, label, tip string, icon *ui.SVG, on func()) {
	b := ui.ButtonBase(c).Label(label).Tooltip(tip).Size(controlSize, controlSize).Radius(7).Center().
		Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(pal.Hover)
	}
	b.OnClick(on)
	b.Children(func() { ui.Icon(c, icon).FontSize(15).TextColor(pal.Muted) })
}

// newButtonWidth is the new-chat button and the gap before it.
const newButtonWidth = controlSize + 6 + tabGap

// newChat opens a new chat in the space on show (⌘N, and "+").
func (p *Plugin) newChat() { p.openDraft(p.space) }

// openDraft opens a new chat in the folder; following the chat gives it a tab.
func (p *Plugin) openDraft(folder string) {
	p.chat.NewChat(folder)
	p.host.ShowPage(chat.PageID)
}

func (p *Plugin) colorIndex(folder string) int {
	return max(p.colors.Get()[folder], 0) % len(native.Palette{}.Projects)
}

// overflow is the button whose menu reaches the tabs that do not fit.
func (p *Plugin) overflow(c *ui.Context, pal native.Palette, hidden []tabs.Tab) {
	b := ui.ButtonBase(c).Label("More tabs").Tooltip(strconv.Itoa(len(hidden))+" more tabs").
		Height(controlSize).Padding(0, 8).Radius(7).Gap(4).AlignItems(ui.Center).Shrink(0).
		Margin(0, 0, 0, 4).Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(pal.Hover)
	}
	b.Menu(func(m *ui.Menu) { p.tabItems(m, hidden) })
	b.Children(func() {
		ui.Icon(c, lucide.ChevronsRight()).FontSize(14).TextColor(pal.Muted)
		ui.Text(c, strconv.Itoa(len(hidden))).FontSize(12).TextColor(pal.Muted).FontFeatures("tnum")
	})
}

// The worktrees plugin's commands, which the switcher offers when they are
// there.
const (
	newWorkspaceID     = "worktrees.new"
	archiveWorkspaceID = "worktrees.archive"
	restoreWorkspaceID = "worktrees.restore"
)

func (p *Plugin) hasCommand(id string) bool {
	for _, e := range kernel.Items(p.ctx, kernel.Commands) {
		if e.ID == id {
			return true
		}
	}
	return false
}

// runCommand runs a contributed command when it is enabled.
func (p *Plugin) runCommand(id string) {
	for _, e := range kernel.Items(p.ctx, kernel.Commands) {
		if e.ID == id {
			kernel.Invoke(p.ctx, e, func(cmd kernel.Command) {
				if cmd.Run != nil && (cmd.Enabled == nil || cmd.Enabled()) {
					cmd.Run()
				}
			})
		}
	}
}
