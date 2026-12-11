// Package chatui provides Wada's native chat transcript, composer, picker,
// and attachment UI widgets on MyGo and wada-kit/native.
package chatui

import (
	"math"
	"time"

	"wada-desktop-go/internal/icons"

	"github.com/egoist/mygo/ui"
)

// ContentWidth is the reading width of transcripts and the composer.
const ContentWidth = 720

// View builds arbitrary UI content.
type View func(*ui.Context)

func secondary(t *ui.Theme) ui.Color    { return t.Text.Mix(t.TextMuted, .45) }
func tertiary(t *ui.Theme) ui.Color     { return t.TextMuted }
func strongBorder(t *ui.Theme) ui.Color { return t.Border.Mix(t.Text, .08) }
func overlay(t *ui.Theme) ui.Color      { return t.Text.Alpha(.05) }
func overlayStrong(t *ui.Theme) ui.Color {
	return t.Text.Alpha(.09)
}

// Message lays out a message independently of its surface. Outgoing messages
// align to the trailing edge; incoming content uses the available width.
func Message(c *ui.Context, outgoing bool, content View) ui.Element {
	e := ui.Column(c).FillWidth().MinWidth(0).Shrink(0)
	if outgoing {
		e.AlignItems(ui.End)
	}
	return e.Children(func() {
		if content != nil {
			content(c)
		}
	})
}

// Bubble is the raised surface of an outgoing message.
func Bubble(c *ui.Context, content View) ui.Element {
	t := c.Theme()
	return ui.Column(c).MinWidth(0).MaxWidth(540).Padding(9, 14, 8, 14).Gap(7).Radius(12).
		Background(t.Background.Mix(t.Text, .06)).Children(func() {
		if content != nil {
			content(c)
		}
	})
}

// ChipOptions describes a Chip's leading content and role.
type ChipOptions struct {
	Icon     func() *ui.SVG
	Image    ui.ImageSource
	Leading  func(c *ui.Context, size float32)
	Caret    bool
	ReadOnly bool
}

// Chip is a compact composer or footer control for a setting such as a model,
// reasoning level, project or branch.
func Chip(c *ui.Context, label string, options ChipOptions) ui.Element {
	t := c.Theme()
	var b ui.Element
	if options.ReadOnly {
		b = ui.Row(c).Justify(ui.Center).Shrink(0).Cursor(ui.CursorNotAllowed)
	} else {
		b = ui.ButtonBase(c)
	}
	b.Label(label).Height(26).MinWidth(0).Shrink(1).Padding(0, 7).Radius(6).AlignItems(ui.Center).Gap(6).
		Background(ui.Color{}).TextColor(secondary(t))
	if !options.ReadOnly && (b.Hovered() || b.Focused()) {
		b.Background(overlay(t))
	}
	if b.IsDisabled() {
		b.Opacity(.7)
	}
	b.Children(func() {
		switch {
		case options.Leading != nil:
			options.Leading(c, 14)
		case options.Image != nil:
			ui.Image(c, options.Image).Size(14, 14).Fit(ui.Contain).Radius(3).Shrink(0)
		case options.Icon != nil:
			ui.Icon(c, options.Icon()).Size(12, 12).Shrink(0).TextColor(tertiary(t))
		}
		ui.Text(c, label).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12.5).TextColor(secondary(t))
		if options.Caret && !options.ReadOnly {
			ui.Icon(c, icons.ChevronDown()).Size(10.5, 10.5).Shrink(0).TextColor(tertiary(t).Alpha(.7))
		}
	})
	return b
}

// IconAction is a keyboard-operable, named icon button with a focus tooltip.
func IconAction(c *ui.Context, label string, icon func() *ui.SVG) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Label(label).Tooltip(label).Size(26, 26).Shrink(0).Radius(6).Center().
		Background(ui.Color{}).TextColor(tertiary(t))
	if b.Hovered() || b.Focused() {
		b.Background(overlay(t)).TextColor(t.Text)
	}
	b.Children(func() { ui.Icon(c, icon()).Size(14, 14) })
	return b
}

// AttachmentOptions describes a prepared attachment chip.
type AttachmentOptions struct {
	Label, Detail, RemoveLabel string
	Image                      ui.ImageSource
	Icon                       func() *ui.SVG
}

// Attachment shows a compact file chip with an optional remove action and
// reports whether removal was clicked in this frame.
func Attachment(c *ui.Context, options AttachmentOptions) bool {
	removed := false
	t := c.Theme()
	ui.Row(c).MinWidth(0).MaxWidth(220).Height(30).AlignItems(ui.Center).Gap(6).Padding(0, 4).
		Radius(7).Border(1, strongBorder(t)).Background(t.Background.Mix(t.Text, .035)).Children(func() {
		if options.Image != nil {
			ui.Image(c, options.Image).Size(22, 22).Fit(ui.Cover).Radius(4).Shrink(0)
		} else {
			icon := options.Icon
			if icon == nil {
				icon = icons.FileText
			}
			ui.Row(c).Size(22, 22).Shrink(0).Center().Children(func() {
				ui.Icon(c, icon()).Size(13, 13).TextColor(tertiary(t))
			})
		}
		ui.Text(c, options.Label).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12.5).TextColor(secondary(t))
		if options.Detail != "" {
			ui.Text(c, options.Detail).Shrink(0).FontSize(11.5).TextColor(tertiary(t))
		}
		if options.RemoveLabel == "" {
			ui.Box(c).Width(2)
			return
		}
		b := ui.ButtonBase(c).Label(options.RemoveLabel).Size(18, 18).Shrink(0).Radius(4).Center().
			Background(ui.Color{}).TextColor(tertiary(t))
		if b.Hovered() || b.Focused() {
			b.Background(overlayStrong(t)).TextColor(t.Text)
		}
		b.Children(func() { ui.Icon(c, icons.X()).Size(11, 11) })
		removed = b.Clicked()
	})
	return removed
}

const shimmerPeriod = 1800 * time.Millisecond

// Shimmer draws a single line of text with a highlight sweeping across it.
func Shimmer(c *ui.Context, text string, size float32, color, highlight ui.Color) ui.Element {
	if c.Preferences().ReduceMotion {
		return ui.Text(c, text).Shrink(0).SingleLine().Ellipsis("…").FontSize(size).TextColor(color)
	}
	font := ui.Font{Size: size}
	glyphs := ui.Shape(text, font)
	width := advance(glyphs)
	ellipsis := ui.Shape("…", font)
	m := font.Metrics()
	return ui.Box(c).Label(text).Size(width, m.Ascent+m.Descent).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		p.After(33 * time.Millisecond)
		shown, w := glyphs, width
		if r.W+.5 < width {
			room := r.W - advance(ellipsis)
			n := 0
			for n < len(glyphs) && glyphs[n].X+glyphs[n].Advance <= room {
				n++
			}
			shown = append(glyphs[:n:n], ellipsis...)
			end := advance(glyphs[:n])
			for i := n; i < len(shown); i++ {
				shown[i].X += end
			}
			w = advance(shown)
		}
		band := max(w*.25, size*1.25)
		phase := float32(p.Now().UnixMilli()%shimmerPeriod.Milliseconds()) / float32(shimmerPeriod.Milliseconds())
		center := -band + phase*(w+3*band)
		baseline := r.Y + m.Ascent
		for i := range shown {
			g := shown[i : i+1]
			d := float64((g[0].X + g[0].Advance/2 - center) / band)
			p.Glyphs(g, r.X, baseline, color.Mix(highlight, float32(math.Exp(-d*d*2))*.75))
		}
	})
}

func advance(glyphs []ui.Glyph) float32 {
	if n := len(glyphs); n > 0 {
		return glyphs[n-1].X + glyphs[n-1].Advance
	}
	return 0
}
