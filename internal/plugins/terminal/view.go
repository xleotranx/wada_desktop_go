package terminal

import (
	"cmp"
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/icons/lucide"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/tabs"
	contractterm "wada-desktop-go/internal/contract/terminal"
)

const (
	lineFontSize = 11.5
	// lineHeight is one row of output: the text's line height plus the gap.
	lineHeight   = lineFontSize*1.4 + 1
	viewportPadX = 12
	viewportPadY = 10
)

// paneView is a terminal tab: its header, interactive viewport, and status bar.
func (p *Plugin) paneView(c *ui.Context, t tabs.Tab) {
	pal := native.PaletteFor(c)
	active, hasActive := p.activeTerminal()
	hasActive = hasActive && t.Ref == p.activeID
	ui.Column(c.Key("terminal-pane")).Fill().Background(pal.Bg).Label("Terminal").Children(func() {
		p.paneHeader(c, pal, t, active, hasActive)
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(pal.Hairline)
		p.paneViewport(c, pal, active, hasActive)
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(pal.Hairline)
		p.paneFooter(c, pal, active, hasActive)
	})
}

func (p *Plugin) paneHeader(c *ui.Context, pal native.Palette, t tabs.Tab, active contractterm.Info, hasActive bool) {
	sub := "Interactive PTY shell"
	if hasActive {
		dir := native.Tilde(active.Directory)
		sh := filepath.Base(active.Shell)
		switch {
		case sh != "" && sh != "." && dir != "":
			sub = sh + " · " + dir
		case dir != "":
			sub = dir
		case sh != "" && sh != ".":
			sub = sh
		}
	}

	ui.Row(c).FillWidth().Height(44).Shrink(0).Padding(0, 10, 0, 14).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, cmp.Or(p.title(t.Ref), t.Title, "Terminal")).FontSize(13.5).FontWeight(600).TextColor(pal.Text).SingleLine().Ellipsis("…")
			ui.Text(c, sub).FontSize(11).TextColor(pal.Muted).SingleLine().Ellipsis("…")
		})
		p.iconButton(c, pal, "new-term", "New terminal", "New terminal  ⇧⌘J", lucide.Plus(), func() { p.createTerminal(t.Folder) })
		if hasActive {
			p.iconButton(c, pal, "copy-term", "Copy output", "Copy output", lucide.Copy(), p.copyOutput)
			p.iconButton(c, pal, "kill-term", "Kill terminal", "Kill terminal and close its tab", lucide.Trash(), func() { p.killTerminal(t.Ref) })
		}
	})
}

func (p *Plugin) iconButton(c *ui.Context, pal native.Palette, key, label, tip string, icon *ui.SVG, on func()) {
	b := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(tip).Size(26, 26).Radius(6).
		Center().Cursor(ui.CursorPointer).OnClick(on)
	if b.Hovered() {
		b.Background(pal.Hover)
	}
	b.Children(func() { ui.Icon(c, icon).FontSize(13).TextColor(pal.Muted) })
}

func (p *Plugin) paneViewport(c *ui.Context, pal native.Palette, active contractterm.Info, hasActive bool) {
	svc := c.Services()
	vp := ui.Column(c.Key("viewport")).Bind(&p.viewport).FillWidth().Grow(1).MinHeight(0).Background(pal.DetailBg).Label("Terminal viewport")
	interactive := hasActive && active.Running
	if interactive {
		vp.Focusable().TextCaret(p.caretRect()).Cursor(ui.CursorText).
			HandleInput(func(ev ui.InputEvent) bool { return p.handleInput(ev, svc) })
		if p.focusViewport {
			p.focusViewport = false
			vp.Focus()
		}
	}
	focused := p.viewport.Focused(c)

	vp.Children(func() {
		if p.errText != "" {
			ui.Box(c).FillWidth().Padding(6, 12).Background(pal.Danger.Alpha(.12)).Children(func() {
				ui.Text(c, p.errText).FontSize(11.5).TextColor(pal.Danger)
			})
		}
		if !hasActive {
			ui.Column(c).Fill().Center().Gap(10).Padding(24).Children(func() {
				ui.Icon(c, lucide.Terminal()).FontSize(22).TextColor(pal.Muted)
				ui.Text(c, "Connecting to the terminal…").FontSize(13).TextColor(pal.Muted)
			})
			return
		}

		p.fitTo(c)
		cw := p.cellWidth
		if cw <= 0 {
			cw = lineFontSize * 0.6
		}
		listKey := "term-lines:" + p.activeID
		ui.List(c.Key(listKey), &p.listState, p.screen.LineCount()).Fill().Padding(viewportPadY, viewportPadX).Gap(1).
			ItemKey(func(i int) any { return i }).
			Rows(func(r ui.ListRow) {
				if runs, styled := p.screen.LineRuns(r.Index, interactive, focused); styled {
					ui.Row(r.Context).AlignItems(ui.Center).Children(func() {
						for _, run := range runs {
							switch run.style {
							case runNormal:
								// The run's cells fix its width: measured, a run's
								// trailing spaces don't count, and its text would be
								// elided where the next run starts.
								ui.Text(r.Context, run.text).Font("monospace").FontSize(lineFontSize).LineHeight(1.4).TextColor(pal.Text).SingleLine().
									Width(float32(run.cells) * cw).Shrink(0)
							case runReverse:
								ui.Box(r.Context).MinWidth(float32(run.cells) * cw).Height(lineHeight - 1).Background(pal.Text).Children(func() {
									ui.Text(r.Context, run.text).Font("monospace").FontSize(lineFontSize).LineHeight(1.4).TextColor(pal.Bg).SingleLine()
								})
							case runCursorFilled:
								ui.Box(r.Context).MinWidth(float32(run.cells) * cw).Height(lineHeight - 1).Background(pal.Text).Children(func() {
									ui.Text(r.Context, run.text).Font("monospace").FontSize(lineFontSize).LineHeight(1.4).TextColor(pal.Bg).SingleLine()
								})
							case runCursorOutline:
								ui.Box(r.Context).MinWidth(float32(run.cells) * cw).Height(lineHeight - 1).Border(1, pal.Muted).Children(func() {
									ui.Text(r.Context, run.text).Font("monospace").FontSize(lineFontSize).LineHeight(1.4).TextColor(pal.Text).SingleLine()
								})
							}
						}
					})
					return
				}
				line := p.screen.Line(r.Index)
				if line == "" {
					line = " "
				}
				ui.Text(r.Context, line).Font("monospace").FontSize(lineFontSize).LineHeight(1.4).TextColor(pal.Text).SingleLine()
			})
	})
}

func (p *Plugin) paneFooter(c *ui.Context, pal native.Palette, active contractterm.Info, hasActive bool) {
	statusText := "idle"
	statusColor := pal.Faint
	if hasActive {
		if active.Running {
			if active.PID > 0 {
				statusText = "running · pid " + strconv.Itoa(active.PID)
			} else {
				statusText = "running"
			}
			statusColor = pal.GreenBadge
		} else {
			statusText = "exited (" + strconv.Itoa(active.ExitCode) + ")"
			statusColor = pal.Muted
		}
	}

	ui.Row(c).FillWidth().Shrink(0).Padding(8, 12).AlignItems(ui.Center).Gap(6).Background(pal.Bg).Children(func() {
		p.controlChip(c, pal, "ctrl-c", "Ctrl+C", func() { p.sendControl(0x03) }, hasActive && active.Running)
		p.controlChip(c, pal, "ctrl-d", "Ctrl+D", func() { p.sendControl(0x04) }, hasActive && active.Running)
		p.controlChip(c, pal, "esc", "Esc", func() { p.sendControl(0x1b) }, hasActive && active.Running)
		p.controlChip(c, pal, "clear", "Clear", p.clearScreen, hasActive)
		ui.Spacer(c)
		if hasActive && active.Running && !p.viewport.Focused(c) {
			ui.Text(c, "Click terminal to type").FontSize(11).TextColor(pal.Faint).SingleLine()
		}
		ui.Text(c, statusText).FontSize(11).TextColor(statusColor).SingleLine()
	})
}

func (p *Plugin) controlChip(c *ui.Context, pal native.Palette, key, label string, onClick func(), enabled bool) {
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(24).Padding(0, 8).Radius(6).
		Border(1, pal.Hairline).Center().Cursor(ui.CursorPointer)
	if enabled {
		b.OnClick(onClick)
		if b.Hovered() {
			b.Background(pal.Hover)
		}
	}
	b.Children(func() {
		col := pal.Faint
		if enabled {
			col = pal.Muted
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(col).SingleLine()
	})
}
