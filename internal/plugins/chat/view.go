package chat

import (
	"fmt"
	"strings"
	"time"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	onechat "wada-desktop-go/internal/chatui"
	lucide "wada-desktop-go/internal/icons"
)

// view draws the page: the transcript over the composer or, for a chat with
// nothing in it yet, the greeting, the composer and suggestions centered
// together. The composer keeps its place in the tree either way, so it keeps
// its focus when the first message moves it to the foot of the page.
func (p *Plugin) view(c *ui.Context) {
	pal := native.PaletteFor(c)
	p.pal = pal
	p.prepareMarkdown(pal)
	p.frameDue = p.pace(c)
	blank := len(p.t.rows) == 0 && !p.working() && !p.loading.Running()
	var work []kernel.Entry[chat.WorkSection]
	if p.workWanted() {
		work = p.workSections()
	}
	drawers := kernel.Items(p.ctx, chat.Drawers)
	ui.Row(c).Fill().MinHeight(0).Children(func() {
		p.page(c, pal, blank)
		if len(work) > 0 {
			p.work(c, pal, work)
		}
		for i := range drawers {
			e := drawers[i]
			c.Key(&drawers[i]) // the pointer keys the cached entry without boxing its ID
			kernel.Invoke(p.ctx, e, func(v shell.View) { v.Render(c) })
		}
	})
}

// page is the conversation itself, beside the work panel.
func (p *Plugin) page(c *ui.Context, pal native.Palette, blank bool) {
	if blank && p.requirement(c) {
		return
	}
	if blank && p.folderGate() {
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() { p.folderGateView(c, pal) })
		return
	}
	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
		top := ui.Column(c).FillWidth().Grow(1).MinHeight(0)
		if blank {
			top.Justify(ui.End)
		}
		top.Children(func() {
			switch {
			case len(p.t.rows) > 0 || p.working():
				p.transcriptView(c, pal)
			case p.loading.Running():
				ui.Column(c).Fill().Center().Children(func() {
					onechat.Shimmer(c, "Loading the conversation…", 13, pal.Muted, pal.Text)
				})
			default:
				p.greeting(c, pal)
			}
		})
		p.composer(c, pal)
		bottom := ui.Box(c).FillWidth()
		if blank {
			bottom.Grow(1).MinHeight(0)
		}
		bottom.Children(func() {
			if blank {
				p.starterView(c, pal)
			}
		})
	})
}

// working reports a turn in flight with nothing arriving right now: the
// shimmer stands at the foot of the transcript until words land, and steps
// aside while an approval waits.
func (p *Plugin) working() bool {
	return p.running() && !p.t.streaming() && !p.t.waitingApproval()
}

func (p *Plugin) prepareMarkdown(pal native.Palette) {
	p.mdTheme = native.MarkdownTheme(pal)
	p.md.Theme = &p.mdTheme
}

func (p *Plugin) openLink(url string) {
	url = strings.TrimSpace(url)
	if ui.SafeToOpen(url) {
		p.host.OpenURL(url)
	}
}

// greetingKey is what the greeting's title and detail depend on.
type greetingKey struct {
	session   agent.SessionID
	directory string
	inbox     bool
}

// greeting stands over the composer of a chat with nothing in it yet.
func (p *Plugin) greeting(c *ui.Context, pal native.Palette) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(14).Padding(24, 24, 22, 24).Children(func() {
		ui.Box(c).Size(44, 44).Radius(13).Center().Background(pal.Orange.Alpha(.12)).Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(21).TextColor(pal.Orange)
		})
		if key := (greetingKey{p.conv.Session, p.conv.Directory, p.inbox}); key != p.greetKey || p.greetDetail == "" {
			p.greetKey = key
			p.greetTitle, p.greetDetail = "What should we work on?", "Ask anything, or pick a folder so the agent can read and write there."
			switch {
			case p.conv.Session != "":
				p.greetTitle, p.greetDetail = "This conversation is empty", "Send a message to pick it up."
			case p.conv.Directory != "":
				p.greetDetail = "Working in " + native.Tilde(p.conv.Directory)
			case p.inbox:
				p.greetDetail = "No folder selected. Wada answers in its Inbox, without your work files."
			}
		}
		ui.Column(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, p.greetTitle).FontSize(24).FontWeight(600).TextColor(pal.Text)
			ui.Text(c, p.greetDetail).FontSize(13).TextColor(pal.Muted).SingleLine().Ellipsis("…")
		})
	})
}

func (p *Plugin) transcriptView(c *ui.Context, pal native.Palette) {
	count := len(p.t.items())
	if p.working() {
		count++
	}
	list := ui.List(c.Key(p.sessionKey), &p.list, count).Fill().Selectable().Padding(26, 24, 18, 24).Gap(13).
		ItemKey(p.itemKey).
		Rows(p.drawRow)
	p.selectionPopover(c, pal, list)
	if !p.list.AtEnd() {
		ui.Row(c).Absolute().Left(0).Right(0).Bottom(12).Justify(ui.Center).Children(func() {
			native.Button(c, "Latest", native.ButtonSecondary).Label("Jump to latest").Height(28).Radius(14).OnClick(p.showLatest)
		})
	}
}

// shimmerFor is how long the foot of a turn in flight shimmers before it says
// how long the wait has been instead: the shimmer repaints the window 30
// times a second, the time once a second.
const shimmerFor = 2 * time.Second

// waiting stands at the foot of a turn in flight with nothing arriving: a
// shimmer, then, as the wait goes on, how long it has been since the
// conversation last changed, as while a long command runs.
func (p *Plugin) waiting(c *ui.Context, pal native.Palette) {
	now := c.Now()
	if since := (waitMark{p.conv.Session, p.version}); since != p.waitMark || p.waitSince.IsZero() {
		p.waitMark, p.waitSince = since, now
	}
	waited := now.Sub(p.waitSince)
	if waited < shimmerFor {
		onechat.Shimmer(c, "Working…", 13, pal.Muted, pal.Text)
		c.After(shimmerFor - waited)
		return
	}
	ui.Text(c, "Working · "+elapsed(waited)).FontSize(13).TextColor(pal.Muted).SingleLine()
	c.After(time.Second - waited%time.Second)
}

// waitMark is the conversation and the count of its events as a wait began.
type waitMark struct {
	session agent.SessionID
	version uint64
}

// elapsed words a wait: 12s, 1m 05s, 1h 02m.
func elapsed(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
}

func column(c *ui.Context) ui.Element {
	return ui.Column(c).FillWidth().MaxWidth(onechat.ContentWidth).Margin(0, ui.Auto).Gap(10)
}

// rowView draws one row. Of the agent's words, only a finished turn's answer
// can be copied; the user's always can.
func (p *Plugin) rowView(c *ui.Context, pal native.Palette, r *row, answer bool) {
	block := column(c)
	copyable := (r.kind == rowUser || answer) && strings.TrimSpace(r.text) != ""
	// The last message can be retried or edited, taking its turn back.
	replaceable := false
	if copyable && r.kind == rowUser && !p.replacing && p.canReplace() {
		if i := p.t.lastUser(); i >= 0 && p.t.rows[i] == r {
			replaceable = true
		}
	}
	showCopy := copyable && (block.Hovered() || block.FocusWithin())
	block.Children(func() {
		switch r.kind {
		case rowUser:
			onechat.Message(c, true, func(c *ui.Context) {
				if len(r.files) > 0 {
					ui.Row(c).Wrap().Gap(6).Justify(ui.End).Children(func() {
						for i, f := range r.files {
							c.Key(i)
							onechat.Attachment(c, onechat.AttachmentOptions{Label: f.Name, Icon: fileIcon(f.MIME)})
						}
					})
				}
				if r.text != "" {
					onechat.Bubble(c, func(c *ui.Context) { ui.Text(c, r.text).FontSize(14).LineHeight(1.45) })
				}
			})
		case rowText:
			if r.reveal != nil {
				markdown.Stream(c, shownText(r), &p.md) // still catching up
			} else {
				markdown.View(c, r.text, &p.md)
			}
		case rowStream:
			markdown.Stream(c, shownText(r), &p.md)
		case rowTool:
			p.toolView(c, pal, r)
		case rowApproval:
			p.approvalView(c, pal, *r.approval)
		case rowInteraction:
			p.interactionView(c, pal, r.interaction)
		case rowNote:
			ui.Text(c, r.text).FontSize(13).LineHeight(1.45).TextColor(pal.Faint)
		}
		if copyable {
			if !showCopy {
				// Keep the action row's height so showing it on hover moves nothing.
				ui.Box(c).FillWidth().Height(24).Invisible()
				return
			}
			justify := ui.Start
			if r.kind == rowUser {
				justify = ui.End
			}
			actions := ui.Row(c).FillWidth().Justify(justify).Gap(2)
			actions.Children(func() {
				if replaceable {
					if len(r.files) == 0 {
						c.Key("retry")
						action(c, pal, "Retry message", "Retry", lucide.RotateCcw(), func() { p.retry(r.text) })
					}
					c.Key("edit")
					action(c, pal, "Edit message", "Edit", lucide.Pencil(), func() { p.edit(r) })
				}
				c.Key("copy")
				action(c, pal, "Copy message", "Copy", lucide.Copy(), func() { p.copy(r.text) })
			})
		}
	})
}

// action is a quiet button under a message.
func action(c *ui.Context, pal native.Palette, label, text string, icon *ui.SVG, on func()) {
	b := ui.ButtonBase(c).Label(label).Height(24).Radius(6).Padding(0, 7).Center().Gap(4).Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(pal.Hover)
	}
	b.OnClick(on)
	b.Children(func() {
		ui.Icon(c, icon).FontSize(12).TextColor(pal.Muted)
		ui.Text(c, text).FontSize(11.5).TextColor(pal.Muted).SingleLine()
	})
}

func (p *Plugin) copy(text string) {
	if err := p.host.Copy(text); err != nil {
		p.host.Toast(ui.Toast{Title: "Could not copy the message", Description: err.Error(), Type: native.ToastError})
		return
	}
	p.host.Toast(ui.Toast{Title: "Message copied", Type: native.ToastSuccess})
}

// workView folds a finished turn's steps under one quiet header; opened, it
// shows them as they were.
func (p *Plugin) workView(c *ui.Context, pal native.Palette, work *workFold) {
	id := work.rows[0].id
	open := p.worked[id]
	click := p.workClicks[id]
	if click == nil {
		if p.workClicks == nil {
			p.workClicks = map[uint64]func(){}
		}
		click = func() { p.worked[id] = !p.worked[id] }
		p.workClicks[id] = click
	}
	column(c).Gap(6).Children(func() {
		label := work.label
		color := pal.Muted
		if work.failed {
			color = pal.Danger
		}
		head := ui.ButtonBase(c).Label(label).Height(28).Radius(6).Padding(0, 6).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer)
		if head.Hovered() {
			head.Background(pal.Hover)
		}
		head.OnClick(click)
		head.Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(color).SingleLine()
			chev := lucide.ChevronRight()
			if open {
				chev = lucide.ChevronDown()
			}
			ui.Icon(c, chev).FontSize(11).TextColor(pal.Faint).Shrink(0)
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
		if open {
			ui.Column(c).FillWidth().Gap(13).Padding(4, 0, 0, 0).Children(func() {
				for _, r := range work.rows {
					c.Key(r.id)
					p.rowView(c, pal, r, false)
				}
			})
		}
	})
}

func (p *Plugin) toolView(c *ui.Context, pal native.Palette, r *row) {
	open := p.expanded[r.id]
	card := ui.Column(c).FillWidth().Radius(9).Clip()
	if open {
		card.Border(1, pal.Hairline).Background(pal.DetailBg)
	}
	card.Children(func() {
		name := r.tool.label
		if r.tool.failed {
			name += ", failed"
		}
		head := ui.ButtonBase(c).Label(name).Height(30).Radius(0).Padding(0, 9).FillWidth().
			Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer)
		if head.Hovered() {
			head.Background(pal.Hover)
		}
		head.OnClick(func() { p.expanded[r.id] = !p.expanded[r.id] })
		head.Children(func() {
			icon := toolIcon(r.tool.kind)
			ui.Icon(c, icon).FontSize(12).TextColor(pal.Muted).Shrink(0)
			ui.Text(c, r.tool.label).FontSize(12.5).FontWeight(500).TextColor(pal.Muted).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if r.tool.failed {
				ui.Text(c, "Failed").FontSize(11.5).FontWeight(500).TextColor(pal.Danger).Shrink(0)
			}
			chev := lucide.ChevronRight()
			if open {
				chev = lucide.ChevronDown()
			}
			ui.Icon(c, chev).FontSize(10).TextColor(pal.Faint).Shrink(0)
		})
		if open && len(r.tool.detail) > 0 {
			ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
			ui.Column(c).FillWidth().Padding(9, 12).Gap(3).Children(func() {
				for _, line := range r.tool.detail {
					ui.Text(c, line).Font("monospace").FontSize(12).LineHeight(1.55).TextColor(pal.Text).SingleLine()
				}
			})
		}
	})
}

func (p *Plugin) approvalView(c *ui.Context, pal native.Palette, a agent.Approval) {
	ui.Box(c).FillWidth().Radius(12).Padding(12, 14).Background(pal.DetailBg).Border(1, pal.Hairline).Children(func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, lucide.ShieldCheck()).FontSize(15).TextColor(pal.Orange)
				ui.Text(c, "Approval needed — "+approvalAsk(a)).FontSize(13).FontWeight(600).SingleLine()
			})
			for _, res := range a.Resources {
				ui.Box(c).FillWidth().Radius(7).Padding(6, 10).Background(pal.Bg).Border(1, pal.Hairline).Children(func() {
					ui.Text(c, res).Font("monospace").FontSize(12).LineHeight(1.5).TextColor(pal.Text)
				})
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				native.Button(c, "Allow once", native.ButtonPrimary).OnClick(func() { p.reply(a, agent.Once) })
				if !a.NoAlways {
					native.Button(c, "Always", native.ButtonSecondary).OnClick(func() { p.reply(a, agent.Always) })
				}
				native.Button(c, "Deny", native.ButtonGhost).OnClick(func() { p.reply(a, agent.Reject) })
			})
			if !a.NoAlways && len(a.Save) > 0 {
				ui.Text(c, "Always would remember "+strings.Join(a.Save, ", ")+".").FontSize(12).TextColor(pal.Muted).SingleLine()
			}
		})
	})
}

func toolIcon(kind agent.ToolKind) *ui.SVG {
	switch kind {
	case agent.ToolShell:
		return lucide.Terminal()
	case agent.ToolRead:
		return lucide.BookOpen()
	case agent.ToolSearch:
		return lucide.Search()
	case agent.ToolEdit:
		return lucide.FilePen()
	case agent.ToolFetch:
		return lucide.Globe()
	case agent.ToolOther:
	}
	return lucide.Plug()
}

// approvalAsk words what an approval asks to do, for "Approval needed — …".
func approvalAsk(a agent.Approval) string {
	switch a.Kind {
	case agent.ToolShell:
		return "run a shell command"
	case agent.ToolRead:
		return "read files"
	case agent.ToolSearch:
		return "search files"
	case agent.ToolEdit:
		return "edit files"
	case agent.ToolFetch:
		return "fetch from the web"
	case agent.ToolOther:
	}
	if a.Action == "" {
		return "continue"
	}
	return "use " + a.Action
}

// fileIcon is the chip icon for a file of this MIME type.
func fileIcon(mime string) func() *ui.SVG {
	if strings.HasPrefix(mime, "image/") {
		return lucide.Image
	}
	return lucide.FileText
}

func (p *Plugin) composer(c *ui.Context, pal native.Palette) {
	accessories := kernel.Items(p.ctx, chat.ComposerAccessory)
	chatOpts := kernel.Items(p.ctx, chat.ComposerOptions)
	trailing := kernel.Items(p.ctx, chat.ComposerTrailing)
	attachments := kernel.Items(p.ctx, chat.ComposerAttachments)
	strip := kernel.Items(p.ctx, chat.ComposerStrip)
	drops := kernel.Items(p.ctx, chat.FileDrop)
	pastes := kernel.Items(p.ctx, chat.Paste)
	completions := kernel.Items(p.ctx, chat.Completions)
	ui.Column(c).FillWidth().Padding(8, 24, 16, 24).Children(func() {
		ui.Column(c).MaxWidth(onechat.ContentWidth).Margin(0, ui.Auto).FillWidth().Children(func() {
			if p.replacing {
				p.editBanner(c, pal)
			}
			p.completionList(c, pal)
			var shown []*kernel.Entry[chat.StripView]
			for i := range strip {
				e := strip[i]
				kernel.Invoke(p.ctx, e, func(v chat.StripView) {
					if v.Shown == nil || v.Shown() {
						shown = append(shown, &strip[i])
					}
				})
			}
			if len(shown) > 0 {
				c.Key("composer-strip")
				ui.Row(c).FillWidth().Gap(6).Margin(0, 0, 6, 0).Wrap().Children(func() {
					for _, ep := range shown {
						e := *ep
						c.Key(ep)
						kernel.Invoke(p.ctx, e, func(v chat.StripView) { v.Render(c) })
					}
				})
			}
			sendLabel, placeholder := "Send", "Message the agent"
			if p.running() && p.conv.Session != "" {
				sendLabel, placeholder = "Steer", "Steer the agent — ⇧⌘↩ after this turn, ⌥⌘↩ to interrupt"
			}
			options := onechat.ComposerOptions{
				Label: "Compose", Placeholder: placeholder, SendLabel: sendLabel, StopLabel: "Stop",
				Running: p.running(), SendDisabled: p.agent.Status().State != agent.Ready || p.loading.Running(),
			}
			if len(attachments) > 0 {
				options.Attachments = p.composerAttach
			}
			options.AcceptFiles = len(drops) > 0
			if len(pastes) > 0 {
				options.OnPaste = p.composerPaste
			}
			result, input, card := onechat.Composer(c, &p.draft, options)
			p.composerFooter(c, pal, accessories, chatOpts, trailing)
			card.Radius(16).Shadow(0, 6, 22, -6, pal.Text.Alpha(.12))
			if p.focus {
				input.Focus()
				p.focus = false
			}
			p.complete(c, input, completions)
			if result.Send {
				// Enter while the list is up chooses from it, as Tab does; the Send
				// button, which has the focus when it is pressed, always sends.
				if p.comp.shown() && input.Focused() {
					p.chooseSoon(p.comp.choices[p.comp.active])
				} else {
					p.send()
				}
			}
			if result.Stop {
				p.stop()
			}
			if paths := result.Dropped; len(paths) > 0 && len(drops) > 0 {
				// Handlers may change state, so they run after the frame.
				p.ctx.Post(func() {
					kernel.Invoke(p.ctx, drops[0], func(drop func([]string)) { drop(paths) })
				})
			}
			if st := p.agent.Status(); st.State != agent.Ready {
				ui.Text(c, connectionLine(st)).FontSize(12).TextColor(pal.Muted).Margin(6, 0, 0, 0).SingleLine()
			}
		})
	})
}

// composerFooter keeps the editor's action row free of settings. The committed
// footer width follows the chat pane, including drawers and the work panel.
func (p *Plugin) composerFooter(c *ui.Context, pal native.Palette, accessories []kernel.Entry[shell.View], chatOpts []kernel.Entry[chat.ComposerOption], trailing []kernel.Entry[shell.View]) {
	width := p.footer.Bounds(c).W
	p.footerCompact = width == 0 || width < 600
	compact := p.footerCompact
	p.footerServices = c.Services()
	shownOpts := p.shownOpts[:0]
	var badges []string
	for i := range chatOpts {
		e := chatOpts[i]
		kernel.Invoke(p.ctx, e, func(o chat.ComposerOption) {
			if o.Shown == nil || o.Shown() {
				shownOpts = append(shownOpts, &chatOpts[i])
				if o.Active != nil {
					if label := strings.TrimSpace(o.Active()); label != "" {
						badges = append(badges, label)
					}
				}
			}
		})
	}
	p.shownOpts = shownOpts
	render := func(entries []kernel.Entry[shell.View]) {
		for i := range entries {
			e := entries[i]
			c.Key(&entries[i]) // the pointer keys the cached entry without boxing its ID
			kernel.Invoke(p.ctx, e, func(v shell.View) { v.Render(c) })
		}
	}
	renderOptions := func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			for _, ep := range shownOpts {
				e := *ep
				c.Key(ep)
				kernel.Invoke(p.ctx, e, func(o chat.ComposerOption) {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						// The title keeps its width; the control, such as the
						// workspace chip with a long name, gives way.
						if o.Title != "" {
							ui.Text(c, o.Title).FontSize(12).TextColor(pal.Muted).SingleLine().Shrink(0)
						}
						ui.Box(c).Grow(1).MinWidth(0)
						o.Render(c)
					})
				})
			}
		})
	}
	ui.Row(c.Key("settings")).Bind(&p.footer).FillWidth().MinWidth(0).MinHeight(32).Wrap().Shrink(0).Padding(4, 0, 0, 0).AlignItems(ui.Center).Gap(6).
		DrawOver(p.footerCheck).Children(func() {
		if !compact {
			render(accessories)
			if len(shownOpts) > 0 {
				var trigger ui.Element
				if len(badges) > 0 {
					summary := strings.Join(badges, " · ")
					trigger = onechat.Chip(c.Key("chat-options"), summary, onechat.ChipOptions{Icon: lucide.SlidersHorizontal})
					trigger.MaxWidth(150).Background(pal.Selected).Tooltip("Chat options: " + summary)
				} else {
					trigger = onechat.IconAction(c.Key("chat-options"), "Chat options", lucide.SlidersHorizontal)
				}
				trigger.OnClick(p.toggleChat)
				native.Popover(c, trigger, &p.chatOptions, func(panel ui.Element) {
					panel.Label("Chat options").Width(300).Children(func() {
						renderOptions(c)
					})
				})
			}
		}
		ui.Box(c).Grow(1).MinWidth(0)
		render(kernel.Items(p.ctx, chat.ComposerPrimary))
		if compact && len(accessories)+len(shownOpts)+len(trailing) > 0 {
			trigger := onechat.IconAction(c.Key("overflow"), "More composer options", lucide.Ellipsis)
			trigger.OnClick(p.toggleComposer)
			native.Popover(c, trigger, &p.composerOptions, func(panel ui.Element) {
				panel.Label("Composer options").Width(300).Children(func() {
					if len(accessories)+len(trailing) > 0 {
						ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
							render(accessories)
							render(trailing)
						})
					}
					if len(shownOpts) > 0 {
						if len(accessories)+len(trailing) > 0 {
							ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
						}
						renderOptions(c)
					}
				})
			})
		} else if !compact {
			render(trailing)
		}
	})
}

func (p *Plugin) composerAttachments(c *ui.Context) {
	entries := kernel.Items(p.ctx, chat.ComposerAttachments)
	for i := range entries {
		e := entries[i]
		kernel.Invoke(p.ctx, e, func(v shell.View) { v.Render(c) })
	}
}

func (p *Plugin) pasteText(text string) bool {
	took := false
	entries := kernel.Items(p.ctx, chat.Paste)
	for i := range entries {
		if took {
			break
		}
		e := entries[i]
		kernel.Invoke(p.ctx, e, func(paste func(string) bool) { took = paste(text) })
	}
	return took
}

// editBanner stands over the composer while it edits the last message.
func (p *Plugin) editBanner(c *ui.Context, pal native.Palette) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(0, 4, 8, 12).Children(func() {
		ui.Icon(c, lucide.Pencil()).FontSize(12).TextColor(pal.Orange).Shrink(0)
		detail := "Editing your last message. Sending replaces it and everything after it."
		if p.replacingFiles {
			detail += " Its files are not sent again."
		}
		ui.Text(c, detail).FontSize(12).TextColor(pal.Muted).Grow(1).MinWidth(0)
		native.Button(c, "Cancel", native.ButtonGhost).Label("Cancel edit").Height(24).OnClick(p.cancelEdit)
	})
}

func connectionLine(st agent.Status) string {
	switch st.State {
	case agent.Connecting:
		return "Connecting to the agent…"
	case agent.Down:
		if st.Err != nil {
			return "The agent is unavailable: " + st.Err.Error() + ". Retrying…"
		}
		return "The agent is unavailable. Retrying…"
	case agent.Stopped:
		return "The agent is not running."
	case agent.Ready:
	}
	return ""
}
