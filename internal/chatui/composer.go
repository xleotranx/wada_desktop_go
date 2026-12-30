package chatui

import (
	"strings"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/native"
)

// ComposerOptions supplies localized labels and optional controls.
type ComposerOptions struct {
	Label, Placeholder, SendLabel, StopLabel string
	Running                                  bool
	Accessory                                View
	Trailing                                 View
	Attachments, Footer                      View
	AcceptFiles                              bool
	DropOptions                              transfer.DropOptions
	OnPaste                                  func(text string) bool
	SendDisabled                             bool
	StopDisabled                             bool
}

type composerEnterKey struct{}

// composerEnter is the composer's persistent Enter state: the flag a keydown
// raises for the frame after it, and the handler that raises it.
type composerEnter struct {
	pending, composing bool
	handle             func(ui.InputEvent) bool
}

// ComposerResult contains frame-local actions and dropped data.
type ComposerResult struct {
	Send, Stop bool
	Dropped    []string
	Drop       *transfer.Drop
	Dragging   bool
}

// Composer builds a multiline editor card with send/stop and an accessory row.
func Composer(c *ui.Context, draft *string, options ComposerOptions) (result ComposerResult, input, card ui.Element) {
	t := c.Theme()
	empty := strings.TrimSpace(*draft) == ""
	canSend := !empty && !options.SendDisabled
	ui.Column(c).FillWidth().MinWidth(0).Shrink(0).Children(func() {
		card = ui.Column(c).FillWidth().MinWidth(0).Padding(10, 0).Radius(13).Border(1, t.Border).Background(t.Surface).
			Shadow(0, 2, 8, 0, ui.RGB(0, 0, 0).Alpha(.04)).Children(func() {
			if options.Attachments != nil {
				ui.Row(c.Key("attachments")).FillWidth().Wrap().Gap(6).Padding(0, 10, 6, 10).Children(func() { options.Attachments(c) })
			}
			input = native.TextBox(c.Key("input"), draft, native.TextBoxOptions{Multiline: true}).FillWidth().Lines(1, 10).MinHeight(40).
				Label(options.Label).Placeholder(options.Placeholder).Border(0, ui.Color{}).Background(ui.Color{}).Padding(2, 14, 0, 14).FontSize(13.5)
			if options.OnPaste != nil {
				input.OnPaste(options.OnPaste)
			}
			ui.Row(c).FillWidth().MinWidth(0).Margin(8, 0, 0, 0).Padding(0, 10).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
					if options.Accessory != nil {
						options.Accessory(c)
					}
				})
				if options.Trailing != nil {
					ui.Row(c.Key("trailing")).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() { options.Trailing(c) })
				}
				if options.Running && empty {
					background, foreground := t.Danger.Alpha(.14), t.Danger
					if options.StopDisabled {
						background, foreground = overlayStrong(t), tertiary(t)
					}
					ui.Box(c).Disabled(options.StopDisabled).Children(func() {
						result.Stop = pillAction(c, options.StopLabel, background, foreground).Clicked()
					})
				}
				if !options.Running || !empty {
					background, foreground := t.Accent, t.AccentText
					if !canSend {
						background, foreground = overlayStrong(t), tertiary(t)
					}
					ui.Box(c).Disabled(!canSend).Children(func() {
						if pillAction(c, options.SendLabel, background, foreground).Clicked() {
							result.Send = true
						}
					})
				}
			})
		})
		enter := ui.Local(input, composerEnterKey{}, func() composerEnter { return composerEnter{} })
		enter.composing = input.Composing()
		if enter.handle == nil {
			enter.handle = func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter || ev.Mods != 0 || enter.composing {
					return false
				}
				enter.pending = true
				return true
			}
		}
		input.HandleInput(enter.handle)
		if enter.pending {
			enter.pending = false
			result.Send = result.Send || canSend && !enter.composing
		}
		if options.AcceptFiles {
			result.Dropped = card.DroppedFiles()
			result.Dragging = card.FileDragOver()
		}
		if len(options.DropOptions.Formats) > 0 {
			if drop, ok := ui.DropData(card, options.DropOptions); ok {
				result.Drop = &drop
			}
			_, over := ui.DataDragOver(card, options.DropOptions)
			result.Dragging = result.Dragging || over
		}
		if result.Dragging {
			card.BorderColor(t.Accent.Alpha(.7)).Background(t.Surface.Mix(t.Text, .09))
		} else if input.Focused() {
			card.BorderColor(strongBorder(t))
		}
		if options.Footer != nil {
			ui.Row(c.Key("composer-footer")).FillWidth().MinWidth(0).Height(28).Padding(4, 10, 0, 10).AlignItems(ui.Center).Gap(2).
				Children(func() { options.Footer(c) })
		}
	})
	return result, input, card
}

func pillAction(c *ui.Context, label string, background, foreground ui.Color) ui.Element {
	b := ui.ButtonBase(c).Label(label).Height(26).Padding(0, 12).Shrink(0).Radius(13).Center().Background(background).TextColor(foreground)
	if b.Pressed() {
		b.Opacity(.8)
	} else if b.Hovered() {
		b.Opacity(.9)
	}
	b.Children(func() { ui.Text(c, label).SingleLine().FontSize(12.5).FontWeight(600).TextColor(foreground) })
	return b
}
