package filechanges

import (
	"path"
	"strconv"
	"strings"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/tabs"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	lucide "wada-desktop-go/internal/icons"
)

const patchShown = 400 // lines of one file's diff

// panelView is the work panel's section.
func (p *Plugin) panelView(c *ui.Context) {
	p.changesView(c, func() {
		if _, ok := kernel.Use(p.ctx, tabs.ServiceKey); !ok {
			return
		}
		pal := native.PaletteFor(c)
		c.Key("open-tab")
		b := ui.ButtonBase(c).Label("Open changes in a tab").Tooltip("Open the workspace’s changes in a tab  ⇧⌘D").
			Size(28, 28).Radius(6).Cursor(ui.CursorPointer).Center().OnClick(p.openTab)
		if b.Hovered() {
			b.Background(pal.Hover)
		}
		b.Children(func() { ui.Icon(c, lucide.Maximize2()).FontSize(13).TextColor(pal.Faint) })
	})
}

// paneView is a workspace's Changes tab: the same list, across the page.
func (p *Plugin) paneView(c *ui.Context) {
	pal := native.PaletteFor(c)
	v := &p.pane
	ui.Column(c).Fill().Background(pal.Bg).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(14, 20, 6, 20).Gap(2).Children(func() {
			ui.Text(c, "Changes").FontSize(15).FontWeight(600).TextColor(pal.Text)
			ui.Text(c, native.Tilde(v.directory)).FontSize(11.5).TextColor(pal.Muted).SingleLine().Ellipsis("…")
		})
		ui.Scroll(c.Key("changes")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(980).Padding(6, 20, 20, 20).Children(func() { v.changesView(c, nil) })
		})
	})
}

// changesView lists the changed files with their line counts; a file opens
// to its diff. extra draws buttons beside the source picker.
func (p *changeView) changesView(c *ui.Context, extra func()) {
	pal := native.PaletteFor(c)
	p.sourcePicker(c, pal, extra)
	if p.mode == uncommittedChanges {
		ui.Text(c, "Staged, unstaged & untracked").FontSize(11).TextColor(pal.Faint).Padding(0, 0, 6, 0)
	}
	if w, ok := p.base(); ok && p.mode == baseChanges {
		ui.Text(c, "Commits and uncommitted work since "+w.BaseRef).FontSize(11).TextColor(pal.Faint).Padding(0, 0, 6, 0)
	}
	if p.problem != "" {
		ui.Text(c, p.problem).FontSize(12).TextColor(pal.Muted)
	} else if !p.known {
		ui.Text(c, "Loading file changes…").FontSize(12).TextColor(pal.Faint)
		return
	}
	if len(p.changes) == 0 {
		if p.problem == "" {
			empty := "No file changes"
			switch p.mode {
			case uncommittedChanges:
				empty = "No uncommitted changes"
			case baseChanges:
				empty = "No changes since the base"
			case sessionChanges:
			}
			ui.Text(c, empty).FontSize(12).TextColor(pal.Faint)
		}
		return
	}
	added, removed := 0, 0
	for _, ch := range p.changes {
		added, removed = added+ch.Added, removed+ch.Removed
	}
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		p.summary(c, pal, added, removed)
		if !p.expanded {
			return
		}
		previous := ""
		for _, ch := range p.changes {
			dir := path.Dir(ch.Path)
			if dir != previous {
				previous = dir
				folder := dir
				if dir == "." {
					folder = "Root files"
				}
				ui.Row(c.Key("folder:"+dir)).FillWidth().AlignItems(ui.Center).Gap(6).Padding(8, 6, 4, 6).Children(func() {
					ui.Icon(c, lucide.Folder()).FontSize(11).TextColor(pal.Faint).Shrink(0)
					ui.Text(c, folder).FontSize(10.5).TextColor(pal.Muted).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(folder)
				})
			}
			ui.Column(c.Key(ch.Path)).FillWidth().Children(func() { p.file(c, pal, ch) })
		}
	})
}

func (p *changeView) summary(c *ui.Context, pal native.Palette, added, removed int) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(2).Padding(0, 0, 4, 0).Children(func() {
		label, chevron := "Collapse file list", lucide.ChevronDown
		if !p.expanded {
			label, chevron = "Expand file list", lucide.ChevronRight
		}
		c.Key("file-list")
		b := ui.ButtonBase(c).Label(label).Role(ui.RoleDisclosure).Expanded(p.expanded).
			Grow(1).MinWidth(0).Height(28).Padding(0, 6).Gap(6).Radius(6).Cursor(ui.CursorPointer).
			OnClick(func() { p.expanded = !p.expanded })
		if b.Hovered() {
			b.Background(pal.Hover)
		}
		b.Children(func() {
			ui.Icon(c, chevron()).FontSize(11).TextColor(pal.Faint).Shrink(0)
			files := strconv.Itoa(len(p.changes)) + " files"
			if len(p.changes) == 1 {
				files = "1 file"
			}
			ui.Text(c, files).FontSize(12.5).TextColor(pal.Text).Grow(1).SingleLine()
			counts(c, pal, added, removed)
		})
		if !p.expanded {
			return
		}
		expanded := 0
		for _, ch := range p.changes {
			if p.open[ch.Path] {
				expanded++
			}
		}
		for _, action := range []struct {
			label    string
			icon     func() *ui.SVG
			open     bool
			disabled bool
		}{
			{"Expand all diffs", lucide.ChevronsUpDown, true, expanded == len(p.changes)},
			{"Collapse all diffs", lucide.ChevronsDownUp, false, expanded == 0},
		} {
			c.Key(action.label)
			b := ui.ButtonBase(c).Label(action.label).Tooltip(action.label).Size(24, 28).Radius(6).
				Disabled(action.disabled).Cursor(ui.CursorPointer).Center().OnClick(func() {
				for _, ch := range p.changes {
					p.open[ch.Path] = action.open
				}
			})
			if b.Hovered() {
				b.Background(pal.Hover)
			}
			b.Children(func() { ui.Icon(c, action.icon()).FontSize(13).TextColor(pal.Faint) })
		}
	})
}

func (p *changeView) sourcePicker(c *ui.Context, pal native.Palette, extra func()) {
	ui.Row(c).FillWidth().Gap(6).Padding(0, 0, 8, 0).Children(func() {
		c.Key("source")
		sel := ui.SelectBase(c, &p.mode)
		sel.Trigger.Label("Change source").Height(28).Grow(1).MinWidth(0).Radius(6).Padding(0, 8).
			Background(pal.Bg).Cursor(ui.CursorPointer).OnChange(p.chooseSource)
		if sel.Trigger.Hovered() {
			sel.Trigger.Background(pal.Hover)
		}
		sel.Trigger.Children(func() {
			ui.Text(c, p.mode.label()).FontSize(12).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(pal.Faint).Shrink(0)
		})
		sel.Popup(func(panel ui.Element) {
			panel.Width(252).Padding(4).Radius(8).Background(pal.Bg).Border(1, pal.Hairline)
			for _, source := range p.sources() {
				c.Key(source)
				item := sel.Item(source).Label(source.label()).Height(30).Padding(0, 8).Radius(4)
				if item.Highlighted() {
					item.Background(pal.Hover)
				}
				item.Children(func() { ui.Text(c, source.label()).FontSize(12).TextColor(pal.Text) })
			}
		})
		c.Key("refresh")
		ui.ButtonBase(c).Label("Refresh file changes").Tooltip("Refresh file changes").Size(28, 28).Radius(6).
			Disabled(p.load.Running()).Cursor(ui.CursorPointer).Center().OnClick(p.readChanges).Children(func() {
			ui.Icon(c, lucide.RefreshCw()).FontSize(13).TextColor(pal.Faint)
		})
		if extra != nil {
			extra()
		}
	})
}

func (p *changeView) file(c *ui.Context, pal native.Palette, ch agent.FileChange) {
	open := p.open[ch.Path]
	status, marker, color := "Modified", "M", pal.Faint
	switch ch.Status {
	case agent.FileAdded:
		status, marker, color = "Added", "A", pal.DiffAdd
	case agent.FileDeleted:
		status, marker, color = "Deleted", "D", pal.DiffDel
	case agent.FileModified:
	}
	c.Key("file")
	b := ui.ButtonBase(c).Label(ch.Path).Description(status).Tooltip(ch.Path+" · "+status).
		Role(ui.RoleDisclosure).Expanded(open).FillWidth().Height(28).Radius(6).Padding(4, 6).Gap(6).
		AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(pal.Hover)
	}
	b.OnClick(func() { p.open[ch.Path] = !open })
	b.Children(func() {
		chevron := lucide.ChevronRight
		if open {
			chevron = lucide.ChevronDown
		}
		ui.Icon(c, chevron()).FontSize(11).TextColor(pal.Faint).Shrink(0)
		ui.Text(c, path.Base(ch.Path)).FontSize(12.5).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Text(c, marker).FontSize(10.5).FontWeight(600).TextColor(color).Width(12).Tooltip(status).Shrink(0)
		counts(c, pal, ch.Added, ch.Removed)
	})
	if open {
		c.Key("patch")
		patch(c, pal, ch.Patch)
	}
}

func patchHeader(line string) bool {
	return strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "diff ") ||
		strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "===") || strings.HasPrefix(line, "Index:")
}

// patch draws a unified diff's hunks, added and removed lines on their tints.
func patch(c *ui.Context, pal native.Palette, text string) {
	text = strings.TrimRight(text, "\n")
	total, only := 0, ""
	for line := range strings.SplitSeq(text, "\n") {
		if patchHeader(line) {
			continue
		}
		total++
		if total == 1 {
			only = line
		}
	}
	ui.Column(c).FillWidth().Radius(6).Clip().Background(pal.Bg).Padding(4, 0).Margin(2, 0, 6, 0).Children(func() {
		if total == 0 || (total == 1 && only == "") {
			ui.Text(c, "No diff to show").FontSize(12).TextColor(pal.Faint).Padding(4, 8)
			return
		}
		shown := 0
		for line := range strings.SplitSeq(text, "\n") {
			if patchHeader(line) {
				continue
			}
			if shown == patchShown {
				ui.Text(c, strconv.Itoa(total-shown)+" more lines").FontSize(11.5).TextColor(pal.Faint).Padding(2, 8)
				break
			}
			row := ui.Text(c, line).Font("monospace").FontSize(11.5).LineHeight(1.5).TextColor(pal.Text).
				FillWidth().Padding(0, 8).SingleLine()
			switch {
			case strings.HasPrefix(line, "@@"):
				row.TextColor(pal.Faint)
			case strings.HasPrefix(line, "+"):
				row.Background(pal.DiffAddBg)
			case strings.HasPrefix(line, "-"):
				row.Background(pal.DiffDelBg)
			}
			shown++
		}
	})
}

func counts(c *ui.Context, pal native.Palette, added, removed int) {
	ui.Row(c).Gap(6).Shrink(0).Children(func() {
		ui.Text(c, "+"+strconv.Itoa(added)).FontSize(11.5).TextColor(pal.DiffAdd).FontFeatures("tnum")
		ui.Text(c, "−"+strconv.Itoa(removed)).FontSize(11.5).TextColor(pal.DiffDel).FontFeatures("tnum")
	})
}
