package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
)

func start(t *testing.T, extra ...kernel.Factory) (*kerneltest.Harness, *Plugin, *plugintest.Agent, *kittest.Host) {
	t.Helper()
	f := plugintest.NewAgent()
	host := &kittest.Host{}
	var p *Plugin
	h := kerneltest.New(t, append([]kernel.Factory{f.New, host.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} })}, extra...)...)
	return h, p, f, host
}

func kinds(p *Plugin) []rowKind {
	var out []rowKind
	for _, r := range p.t.rows {
		out = append(out, r.kind)
	}
	return out
}

func textEvent(kind agent.EventKind, session agent.SessionID, delta, text string) agent.Event {
	return agent.Event{Kind: kind, Session: session, Text: &agent.TextEvent{Message: "m", Delta: delta, Text: text}}
}

func TestFirstMessageCreatesTheConversationThenSends(t *testing.T) {
	h, p, f, _ := start(t)
	var changed []chat.Conversation
	kernel.On(h, chat.Changed, func(c chat.Conversation) { changed = append(changed, c) })
	p.NewChat("/work")
	p.draft = "  hello  "
	p.send()
	if p.draft != "" || !p.running() || !slices.Equal(kinds(p), []rowKind{rowUser}) || p.t.rows[0].text != "hello" {
		t.Fatalf("after send: draft=%q running=%v rows=%v", p.draft, p.running(), kinds(p))
	}
	p.send() // a second send while one is on its way does nothing
	h.Flush()
	if got := f.Calls(); !slices.Equal(got, []string{"create /work", "send new hello"}) {
		t.Fatalf("calls %q", got)
	}
	if p.conv.Session != "new" || changed[len(changed)-1].Session != "new" {
		t.Fatalf("conversation %+v", p.conv)
	}
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "new"}})
	if p.sending || !p.t.busy {
		t.Fatal("the turn did not take over from the send")
	}
}

func TestSkillsGoWithTheMessage(t *testing.T) {
	adder := &extension{setup: func(c *kernel.Context) error {
		kernel.Transform(c, chat.Outgoing, 500, func(d chat.Draft) (chat.Draft, func(), error) {
			d.Skills = []agent.SkillRef{{ID: "git-release"}}
			return d, nil, nil
		})
		return nil
	}}
	h, p, f, _ := start(t, adder.New)
	sent := make(chan agent.Send, 1)
	f.OnSend = func(req agent.Send) { sent <- req }
	p.NewChat("/work")
	p.draft = "cut a release"
	p.send()
	h.Flush()
	select {
	case req := <-sent:
		if !slices.Equal(req.Skills, []agent.SkillRef{{ID: "git-release"}}) || req.Text != "cut a release" {
			t.Fatalf("send %+v", req)
		}
	default:
		t.Fatal("the message was not sent")
	}
}

func TestFolderOfANewChatChangesWithoutLosingTheDraftAndIsAnnounced(t *testing.T) {
	h, p, _, _ := start(t)
	var started []chat.Conversation
	kernel.On(h, chat.Started, func(c chat.Conversation) { started = append(started, c) })
	p.NewChat("/work")
	p.draft = "hello"
	p.SetDirectory("/other")
	if p.draft != "hello" || p.conv.Directory != "/other" {
		t.Fatalf("draft %q conversation %+v", p.draft, p.conv)
	}
	p.send()
	h.Flush()
	if len(started) != 1 || started[0].Session != "new" || started[0].Directory != "/other" {
		t.Fatalf("started %+v", started)
	}
	p.SetDirectory("/elsewhere") // a stored conversation keeps its folder
	if p.conv.Directory != "/other" {
		t.Fatalf("conversation %+v", p.conv)
	}
}

func TestHandledInputReleasesComposerWithoutSettlingAnIndependentRun(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprint(running), func(t *testing.T) {
			h, p, f, _ := start(t)
			f.Disposition = agent.SendHandled
			p.draft = "/extension-command"
			p.send()
			h.RunWork(0) // Create the conversation.
			h.RunPosts() // Queue Send.
			if running {
				kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "new"}})
			}
			h.Flush()
			if p.sending || p.t.busy != running {
				t.Fatalf("handled input: sending=%v busy=%v; independent run=%v", p.sending, p.t.busy, running)
			}
		})
	}
}

func TestLateHandledReceiptDoesNotReleaseTheNextSend(t *testing.T) {
	h, p, f, _ := start(t)
	f.Disposition = agent.SendHandled
	p.draft = "/command"
	p.send()
	h.RunWork(0)
	h.RunPosts() // Create, then queue the first send.
	h.RunWork(0) // The receipt is waiting on the UI queue.
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "new"}, {Kind: agent.TurnSucceeded, Session: "new"}})
	f.Disposition = agent.SendAccepted
	p.draft = "next prompt"
	p.send()
	h.RunPosts() // Apply the first send's handled receipt.
	if !p.sending {
		t.Fatal("an older receipt released the next send")
	}
	h.Flush()
}

func TestOutgoingPipelineRewritesAndRejects(t *testing.T) {
	picker := &extension{setup: func(c *kernel.Context) error {
		kernel.Transform(c, chat.Outgoing, 0, func(d chat.Draft) (chat.Draft, func(), error) {
			if strings.Contains(d.Text, "forbidden") {
				return d, nil, errors.New("not allowed")
			}
			d.Model = agent.ModelRef{Provider: "p", ID: "chosen"}
			d.Text = strings.ToUpper(d.Text)
			return d, nil, nil
		})
		return nil
	}}
	h, p, f, host := start(t, picker.New)
	p.draft = "forbidden words"
	p.send()
	h.Flush()
	if len(f.Calls()) != 0 || p.draft != "forbidden words" || len(host.Toasts) != 1 {
		t.Fatalf("rejected draft went out: calls=%q draft=%q toasts=%q", f.Calls(), p.draft, host.Toasts)
	}
	p.draft = "fine"
	p.send()
	h.Flush()
	if got := f.Calls(); !slices.Equal(got, []string{"create  chosen", "send new FINE"}) {
		t.Fatalf("calls %q", got)
	}
}

func TestTransformsCommitOnlyWhenTheMessageIsSent(t *testing.T) {
	commits := 0
	preparer := &extension{setup: func(c *kernel.Context) error {
		kernel.Transform(c, chat.Outgoing, 0, func(d chat.Draft) (chat.Draft, func(), error) {
			return d, func() { commits++ }, nil
		})
		kernel.Transform(c, chat.Outgoing, 1, func(d chat.Draft) (chat.Draft, func(), error) {
			if d.Text == "rejected" {
				return d, nil, errors.New("not allowed")
			}
			return d, nil, nil
		})
		return nil
	}}
	h, p, f, _ := start(t, preparer.New)
	p.draft = "rejected"
	p.send()
	h.Flush()
	if commits != 0 || len(f.Calls()) != 0 {
		t.Fatalf("a rejected message committed %d times, calls %q", commits, f.Calls())
	}
	p.draft = "fine"
	p.send()
	h.Flush()
	if commits != 1 || len(f.Calls()) == 0 {
		t.Fatalf("a sent message committed %d times, calls %q", commits, f.Calls())
	}
}

func TestChosenModeReachesBackend(t *testing.T) {
	for _, scenario := range []string{"new", "existing", "navigated away"} {
		t.Run(scenario, func(t *testing.T) {
			picker := &extension{setup: func(c *kernel.Context) error {
				kernel.Transform(c, chat.Outgoing, 0, func(d chat.Draft) (chat.Draft, func(), error) {
					d.Mode = "plan"
					return d, nil, nil
				})
				return nil
			}}
			h, p, f, _ := start(t, picker.New)
			if scenario == "existing" {
				p.Open(agent.Session{ID: "s1", Directory: "/work"})
				h.Flush()
			}
			sent := make(chan agent.Send, 1)
			f.OnSend = func(req agent.Send) { sent <- req }
			p.draft = "think first"
			p.send()
			if scenario == "navigated away" {
				p.NewChat("/elsewhere")
			}
			h.Flush()
			select {
			case req := <-sent:
				if req.Mode != "plan" || req.Text != "think first" {
					t.Fatalf("sent %+v", req)
				}
			default:
				t.Fatal("no message was sent")
			}
		})
	}
}

func TestEventsBuildTheOpenConversation(t *testing.T) {
	h, p, _, _ := start(t)
	p.Open(agent.Session{ID: "s1", Title: "One"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{
		{Kind: agent.TurnStarted, Session: "s1"},
		textEvent(agent.TextDelta, "s1", "Hel", ""),
		textEvent(agent.TextDelta, "other", "not ours", ""),
		textEvent(agent.TextDelta, "s1", "lo", ""),
		{Kind: agent.ToolCalled, Session: "s1", Tool: &agent.Tool{ID: "t1", Name: "run_terminal_cmd", Kind: agent.ToolShell, Command: "ls"}},
		{Kind: agent.ToolFinished, Session: "s1", Tool: &agent.Tool{ID: "t1", Output: []string{"a\nb\n"}, Exit: 1}},
		{Kind: agent.ApprovalRequested, Session: "s1", Approval: &agent.Approval{ID: "ap", Kind: agent.ToolShell, Action: "run_terminal_cmd"}},
		{Kind: agent.SessionRenamed, Session: "s1", Title: "Renamed"},
	})
	if !slices.Equal(kinds(p), []rowKind{rowStream, rowTool, rowApproval}) || p.t.rows[0].text != "Hello" {
		t.Fatalf("rows %v, first %q", kinds(p), p.t.rows[0].text)
	}
	if got := p.t.rows[1].tool.detail; !slices.Equal(got, []string{"$ ls", "a", "b", "exit 1"}) {
		t.Fatalf("tool detail %q", got)
	}
	if p.title() != "Renamed" || p.working() {
		t.Fatalf("title %q working %v", p.title(), p.working())
	}
	kernel.Emit(h, agent.Events, []agent.Event{
		textEvent(agent.TextEnded, "s1", "", "Hello there"),
		{Kind: agent.TurnSucceeded, Session: "s1"},
	})
	if !slices.Equal(kinds(p), []rowKind{rowText, rowTool}) || p.t.rows[0].text != "Hello there" || p.running() {
		t.Fatalf("after the turn: rows %v running %v", kinds(p), p.running())
	}
}

func TestOneTimeApprovalShowsResourceAndHidesAlways(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	const command = "printf 'hello'"
	a := agent.Approval{ID: "ap", Kind: agent.ToolShell, Resources: []string{command}, NoAlways: true}
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.ApprovalRequested, Session: "s1", Approval: &a}})

	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText(command) || !tt.HasText("Deny") || tt.HasText("Always") {
		t.Fatalf("one-time approval controls: %q", tt.Texts())
	}
	if err := tt.Click("Allow once"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	if !slices.Contains(f.Calls(), "reply ap") || p.t.waitingApproval() {
		t.Fatalf("calls %q rows %v", f.Calls(), kinds(p))
	}
}

func TestReplyRemovesTheApproval(t *testing.T) {
	for _, decision := range []agent.Decision{agent.Once, agent.Always, agent.Reject} {
		t.Run(fmt.Sprint(decision), func(t *testing.T) { checkReplyRemovesTheApproval(t, decision) })
	}
}

func checkReplyRemovesTheApproval(t *testing.T, decision agent.Decision) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	approval := agent.Approval{ID: "ap", Kind: agent.ToolEdit, Action: "str_replace"}
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.ApprovalRequested, Session: "s1", Approval: &approval}})
	p.reply(approval, decision)
	h.Flush()
	if !slices.Contains(f.Calls(), "reply ap") || p.t.waitingApproval() {
		t.Fatalf("calls %q rows %v", f.Calls(), kinds(p))
	}
}

func TestWorkerApprovalUsesItsOwnerAndClearsOnSettlement(t *testing.T) {
	for _, owner := range []agent.SessionID{"worker", "parent-2", "worker-other"} {
		t.Run(fmt.Sprint(owner), func(t *testing.T) {
			h, p, f, _ := start(t)
			p.Open(agent.Session{ID: "parent"})
			h.Flush()

			show := func(a agent.Approval) {
				kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.ApprovalRequested, Session: "parent", Approval: &a}})
			}
			approval := agent.Approval{ID: "ap", Session: owner, Kind: agent.ToolOther, Action: "create_workspace", NoAlways: true}
			show(approval)
			tt := ui.NewTester(p.view, 1000, 800)
			tt.Frame()
			if err := tt.Click("Allow once"); err != nil {
				t.Fatal(err)
			}
			h.Flush()
			if got := f.Replies(); len(got) != 1 || got[0].Session != owner || got[0].Approval != approval.ID {
				t.Fatalf("replies = %+v", got)
			}

			approval.ID = "canceled"
			show(approval)
			tt.Frame()
			if !tt.HasText("Allow once") {
				t.Fatal("pending worker approval is missing")
			}
			approval.Settled = true
			show(approval)
			tt.Frame()
			if tt.HasText("Allow once") {
				t.Fatal("settled worker approval is still visible")
			}
		})
	}
}

func TestSwitchingDropsTheEarlierConversationsLoad(t *testing.T) {
	h, p, f, _ := start(t)
	f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "from one"}}
	f.Stored["s2"] = []agent.Message{{Role: agent.RoleUser, Text: "from two"}}
	p.Open(agent.Session{ID: "s1"})
	p.Open(agent.Session{ID: "s2"})
	h.RunWork(0) // s1 finishes first
	h.RunPosts()
	h.Flush()
	if len(p.t.rows) != 1 || p.t.rows[0].text != "from two" {
		t.Fatalf("rows %+v", p.t.rows)
	}
}

func TestFailedSendIsReportedNotRetried(t *testing.T) {
	h, p, f, _ := start(t)
	f.Fail["Send"] = errors.New("timeout")
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	p.draft = "hi"
	p.send()
	h.Flush()
	sends := 0
	for _, c := range f.Calls() {
		if strings.HasPrefix(c, "send") {
			sends++
		}
	}
	if sends != 1 || p.running() || p.t.rows[len(p.t.rows)-1].kind != rowNote {
		t.Fatalf("sends=%d running=%v rows=%v", sends, p.running(), kinds(p))
	}
}

func TestReconnectSettlesTheTurnAndReloads(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}, textEvent(agent.TextDelta, "s1", "par", "")})
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Down, Attempt: 1})
	if p.running() || kinds(p)[len(kinds(p))-1] != rowNote {
		t.Fatalf("drop: running=%v rows=%v", p.running(), kinds(p))
	}
	f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "reloaded"}}
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 2})
	h.Flush()
	if got := f.Calls(); !slices.Equal(got, []string{"messages s1", "messages s1"}) || p.t.rows[0].text != "reloaded" {
		t.Fatalf("calls %q rows %+v", got, p.t.rows)
	}
}

func TestComposerSendsAndApprovalButtonsAnswer(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := ui.NewTester(p.view, 1000, 800)
	p.focus = true
	tt.Frame()
	tt.Type("ship it")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	h.Flush()
	tt.Frame()
	if !tt.HasText("ship it") || !slices.Contains(f.Calls(), "send s1 ship it") {
		t.Fatalf("composer send: calls %q texts %q", f.Calls(), tt.Texts())
	}
	kernel.Emit(h, agent.Events, []agent.Event{
		{Kind: agent.TurnStarted, Session: "s1"},
		{Kind: agent.ApprovalRequested, Session: "s1", Approval: &agent.Approval{ID: "ap", Kind: agent.ToolShell, Action: "run_terminal_cmd", Resources: []string{"rm -rf build"}}},
	})
	tt.Frame()
	if !tt.HasText("Approval needed — run a shell command") || !tt.HasText("rm -rf build") {
		t.Fatalf("approval card missing: %q", tt.Texts())
	}
	if err := tt.Click("Allow once"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	h.Flush()
	tt.Frame()
	if !slices.Contains(f.Calls(), "reply ap") || tt.HasText("Allow once") {
		t.Fatalf("approval not answered: %q", f.Calls())
	}
}

func TestStoredConversationLoads(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.load([]agent.Message{
		{Role: agent.RoleUser, Text: " question "},
		{Role: agent.RoleAssistant, Parts: []agent.Part{
			{Kind: agent.PartReasoning, Text: "hidden"},
			{Kind: agent.PartText, Text: "answer"},
			{Kind: agent.PartTool, Tool: &agent.Tool{Name: "fs_read_v2", Kind: agent.ToolRead, Output: []string{"1\n2\n3\n4\n5\n6\n7\n"}, Truncated: true}},
		}},
		{Role: agent.RoleOther, Text: "idle"},
	}, 0)
	if len(tr.rows) != 3 || tr.rows[0].text != "question" || tr.rows[1].text != "answer" {
		t.Fatalf("rows %+v", tr.rows)
	}
	if tool := tr.rows[2].tool; tool.label != "Read files" || !slices.Equal(tool.detail, []string{"2", "3", "4", "5", "6", "7", "…"}) {
		t.Fatalf("tool %+v", tool)
	}
	tr.apply(agent.Event{Kind: agent.TextStarted, Session: "s", Text: &agent.TextEvent{Message: "m"}})
	tr.apply(agent.Event{Kind: agent.TurnInterrupted, Session: "s"})
	if last := tr.rows[len(tr.rows)-1]; last.kind != rowText || last.text != "(the answer was cut short)" {
		t.Fatalf("cut row %+v", last)
	}
}

func TestFailedTurnShowsTheReason(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.apply(agent.Event{Kind: agent.TurnStarted, Session: "s"})
	tr.apply(agent.Event{Kind: agent.TurnFailed, Session: "s", Error: "401: Invalid credential"})
	if last := tr.rows[len(tr.rows)-1]; last.kind != rowNote || last.text != "The agent stopped with an error: 401: Invalid credential" || tr.busy {
		t.Fatalf("note %+v busy %v", last, tr.busy)
	}
}

func TestAStoppedTurnSaysSo(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.apply(agent.Event{Kind: agent.TurnStarted, Session: "s"})
	tr.apply(agent.Event{Kind: agent.TurnInterrupted, Session: "s"})
	if last := tr.rows[len(tr.rows)-1]; last.kind != rowNote || last.text != "The turn was stopped." || tr.busy {
		t.Fatalf("note %+v busy %v", last, tr.busy)
	}
	// An interruption with no turn running has nothing to say.
	tr.apply(agent.Event{Kind: agent.TurnInterrupted, Session: "s"})
	if n := len(tr.rows); n != 1 {
		t.Fatalf("rows %d", n)
	}
}

func TestFilesGoOutAndShowWithTheMessage(t *testing.T) {
	attach := &extension{setup: func(c *kernel.Context) error {
		kernel.Transform(c, chat.Outgoing, 0, func(d chat.Draft) (chat.Draft, func(), error) {
			d.Files = append(d.Files, agent.File{Name: "shot.png", MIME: "image/png", Data: []byte{1}})
			return d, nil, nil
		})
		return kernel.Contribute(c, chat.ComposerAttachments, "extension.chips", 0,
			shell.View{Render: func(c *ui.Context) { ui.Text(c, "pending chip") }})
	}}
	h, p, f, _ := start(t, attach.New)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("pending chip") {
		t.Fatalf("attachments slot missing: %q", tt.Texts())
	}
	p.draft = "look"
	p.send()
	h.Flush()
	tt.Frame()
	if !slices.Contains(f.Calls(), "send s1 look +shot.png") || !tt.HasText("shot.png") {
		t.Fatalf("calls %q texts %q", f.Calls(), tt.Texts())
	}
	f.Fail["Send"] = fmt.Errorf("%w: The agent takes images and text files, not a.zip", agent.ErrNotSent)
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnSucceeded, Session: "s1"}})
	p.draft = "again"
	p.send()
	h.Flush()
	if last := p.t.rows[len(p.t.rows)-1]; last.text != "The message was not sent: The agent takes images and text files, not a.zip." {
		t.Fatalf("note %q", last.text)
	}
}

func TestPasteHandlersTakePastes(t *testing.T) {
	var seen []string
	taker := &extension{setup: func(c *kernel.Context) error {
		return kernel.Contribute(c, chat.Paste, "extension.paste", 0, func(text string) bool {
			seen = append(seen, text)
			return text == "take me"
		})
	}}
	h, p, _, _ := start(t, taker.New)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := ui.NewTester(p.view, 1000, 800)
	p.focus = true
	tt.Frame()
	for _, clip := range []string{"take me", "keep me"} {
		tt.SetClipboard(clip)
		tt.Key(ui.Cmd, ui.KeyV)
		tt.Frame()
	}
	if !slices.Equal(seen, []string{"take me", "keep me"}) || p.draft != "keep me" {
		t.Fatalf("seen %q draft %q", seen, p.draft)
	}
}

func TestHistoryLoadDoesNotReplaceLiveTurn(t *testing.T) {
	for _, finishBeforeLoad := range []bool{false, true} {
		t.Run(fmt.Sprint("finished=", finishBeforeLoad), func(t *testing.T) {
			h, p, f, _ := start(t)
			f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "history"}}
			p.Open(agent.Session{ID: "s1"})
			h.RunWork(0) // an older snapshot is waiting for the UI
			kernel.Emit(h, agent.Events, []agent.Event{
				{Kind: agent.TurnStarted, Session: "s1"},
				textEvent(agent.TextDelta, "s1", "live answer", ""),
			})
			finish := func() {
				f.Stored["s1"] = append(f.Stored["s1"], agent.Message{ID: "m", Role: agent.RoleAssistant,
					Parts: []agent.Part{{Kind: agent.PartText, Text: "live answer"}}})
				kernel.Emit(h, agent.Events, []agent.Event{
					textEvent(agent.TextEnded, "s1", "", "live answer"),
					{Kind: agent.TurnFailed, Session: "s1", Error: "turn error"},
				})
			}
			if finishBeforeLoad {
				finish()
			}
			h.RunPosts()
			if !finishBeforeLoad {
				if !p.running() || len(p.t.rows) != 1 || p.t.rows[0].text != "live answer" {
					t.Fatalf("load erased live turn: running=%v rows=%v", p.running(), kinds(p))
				}
				finish()
			}
			h.Flush()
			if p.running() || len(p.t.rows) != 3 || p.t.rows[0].text != "history" ||
				p.t.rows[1].text != "live answer" || p.t.rows[2].text != "The agent stopped with an error: turn error" {
				t.Fatalf("history did not reconcile after turn: running=%v rows=%v", p.running(), kinds(p))
			}
		})
	}
}

func TestCannotSendWhileHistoryIsLoading(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	p.draft = "wait for history"
	p.send()
	h.Flush()
	if f.Called("send") != 0 || p.draft != "wait for history" {
		t.Fatalf("sent during load: calls=%q draft=%q", f.Calls(), p.draft)
	}
}

func TestAChatLeftWhileStartingIsStillAnnouncedAndSent(t *testing.T) {
	h, p, f, _ := start(t)
	var started []chat.Conversation
	kernel.On(h, chat.Started, func(c chat.Conversation) { started = append(started, c) })
	p.NewChat("/work")
	p.draft = "hello"
	p.send()
	p.SetDirectory("/other") // the folder is fixed once the message is on its way
	if !p.conv.Starting || p.conv.Directory != "/work" {
		t.Fatalf("conversation %+v", p.conv)
	}
	p.NewChat("/next")
	h.Flush()
	if len(started) != 1 || started[0].Session != "new" || started[0].Directory != "/work" {
		t.Fatalf("started %+v", started)
	}
	if got := f.Calls(); !slices.Equal(got, []string{"create /work", "send new hello"}) {
		t.Fatalf("calls %q", got)
	}
	if p.conv.Session != "" || p.conv.Directory != "/next" || len(p.t.rows) != 0 {
		t.Fatalf("the left chat landed in the next one: %+v rows %v", p.conv, kinds(p))
	}
}

// openTurn opens a stored conversation of one turn: "hi", then an answer.
func openTurn(t *testing.T, h *kerneltest.Harness, p *Plugin, f *plugintest.Agent) {
	t.Helper()
	f.Stored["s1"] = []agent.Message{
		{ID: "u1", Role: agent.RoleUser, Text: "hi"},
		{ID: "a1", Role: agent.RoleAssistant, Parts: []agent.Part{{Kind: agent.PartText, Text: "Hello there"}}},
	}
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
}

func TestRetryTakesTheLastTurnBackAndSendsAgain(t *testing.T) {
	h, p, f, _ := start(t)
	openTurn(t, h, p, f)
	p.draft = "half typed"
	p.retry("hi")
	if !p.running() || !slices.Equal(kinds(p), []rowKind{rowUser}) || p.draft != "half typed" {
		t.Fatalf("after retry: running=%v rows=%v draft=%q", p.running(), kinds(p), p.draft)
	}
	h.Flush()
	if got := f.Calls()[1:]; !slices.Equal(got, []string{"messages s1", "rewind s1 u1", "send s1 hi"}) {
		t.Fatalf("calls %q", got)
	}
}

func TestEditReplacesTheLastMessage(t *testing.T) {
	h, p, f, _ := start(t)
	openTurn(t, h, p, f)
	tt := ui.NewTester(p.view, 800, 600)
	tt.Frame()
	hover(t, tt, "hi")
	for _, label := range []string{"Retry message", "Edit message"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("no %q on the last message", label)
		}
	}
	p.edit(p.t.rows[p.t.lastUser()])
	tt.Frame()
	if p.draft != "hi" || !tt.HasText("Editing your last message. Sending replaces it and everything after it.") {
		t.Fatalf("draft %q, texts %q", p.draft, tt.Texts())
	}
	p.draft = "hello instead"
	p.send()
	h.Flush()
	if got := f.Calls()[1:]; !slices.Equal(got, []string{"messages s1", "rewind s1 u1", "send s1 hello instead"}) {
		t.Fatalf("calls %q", got)
	}
	if p.replacing || len(p.t.rows) != 1 || p.t.rows[0].text != "hello instead" {
		t.Fatalf("replacing=%v rows=%+v", p.replacing, p.t.rows)
	}
}

func TestCancelledEditSendsAnOrdinaryMessage(t *testing.T) {
	h, p, f, _ := start(t)
	openTurn(t, h, p, f)
	p.edit(p.t.rows[p.t.lastUser()])
	p.cancelEdit()
	p.draft = "more"
	p.send()
	h.Flush()
	if got := f.Calls()[1:]; !slices.Equal(got, []string{"send s1 more"}) {
		t.Fatalf("calls %q", got)
	}
}

func TestBackendThatForksGoesOnInTheNewConversation(t *testing.T) {
	h, p, f, host := start(t)
	f.Forks = true
	var started []chat.Conversation
	kernel.On(h, chat.Started, func(c chat.Conversation) { started = append(started, c) })
	openTurn(t, h, p, f)
	p.retry("hi")
	h.Flush()
	if p.conv.Session != "s1-fork" || len(started) != 1 || started[0].Session != "s1-fork" {
		t.Fatalf("conversation %+v, started %+v", p.conv, started)
	}
	if got := f.Calls()[1:]; !slices.Equal(got, []string{"messages s1", "rewind s1 u1", "send s1-fork hi"}) {
		t.Fatalf("calls %q", got)
	}
	if len(host.Toasts) == 0 || host.Toasts[0] != "Continued in a new conversation" {
		t.Fatalf("toasts %+v", host.Toasts)
	}
}

func TestFailedRewindSendsNothingAndReadsTheConversationAgain(t *testing.T) {
	h, p, f, _ := start(t)
	openTurn(t, h, p, f)
	f.Fail["Rewind"] = errors.New("server said no")
	p.retry("hi")
	h.Flush()
	if got := f.Calls()[1:]; !slices.Equal(got, []string{"messages s1", "rewind s1 u1", "messages s1"}) {
		t.Fatalf("calls %q", got)
	}
	if p.running() || !slices.Equal(kinds(p), []rowKind{rowUser, rowText, rowNote}) ||
		!strings.Contains(p.t.rows[2].text, "was not replaced: server said no") {
		t.Fatalf("running=%v rows=%v", p.running(), kinds(p))
	}
}

func TestNoRetryWhileATurnRuns(t *testing.T) {
	for _, width := range []int{600, 800, 1200} {
		t.Run(fmt.Sprint(width), func(t *testing.T) { checkNoRetryWhileATurnRuns(t, width) })
	}
}

func checkNoRetryWhileATurnRuns(t *testing.T, width int) {
	h, p, f, _ := start(t)
	openTurn(t, h, p, f)
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}})
	p.retry("hi")
	h.Flush()
	if got := f.Calls()[1:]; len(got) != 0 {
		t.Fatalf("calls %q", got)
	}
	tt := ui.NewTester(p.view, width, 600)
	tt.Frame()
	hover(t, tt, "hi")
	if _, ok := tt.Find("Copy message"); !ok {
		t.Fatal("the hover did not reveal the message's actions")
	}
	if _, ok := tt.Find("Retry message"); ok {
		t.Fatal("retry offered while a turn runs")
	}
}

// hover moves the pointer over the text, revealing the actions of its message.
func hover(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	b, ok := tt.Find(text)
	if !ok {
		t.Fatalf("no %q in %q", text, tt.Texts())
	}
	tt.Move(b.X+b.W/2, b.Y+b.H/2)
	tt.Frame()
}

func TestToolKindFromItsStartCarriesToTheCall(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.apply(agent.Event{Kind: agent.ToolStarted, Tool: &agent.Tool{ID: "t", Name: "str_replace", Kind: agent.ToolEdit}})
	tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "t"}})
	// Until it finishes, as while it waits for approval, the call is in the
	// present tense.
	if got := tr.rows[0].tool; got.label != "Editing files" || got.kind != agent.ToolEdit {
		t.Fatalf("called %+v", got)
	}
	tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "t", Output: []string{"ok"}}})
	if got := tr.rows[0].tool; got.label != "Edited files" || got.kind != agent.ToolEdit {
		t.Fatalf("finished %+v", got)
	}
	if tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "u", Name: "summon_llama"}}); tr.rows[1].tool.label != "Using summon_llama" {
		t.Fatalf("other %+v", tr.rows[1].tool)
	}
	// A turn that ends without finishing the call leaves it in the past.
	tr.apply(agent.Event{Kind: agent.TurnInterrupted})
	if tr.rows[1].tool.label != "Used summon_llama" {
		t.Fatalf("after the turn %+v", tr.rows[1].tool)
	}
	// A stored call still running reads as running.
	tr.load([]agent.Message{{ID: "m", Role: agent.RoleAssistant, Parts: []agent.Part{
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "s", Kind: agent.ToolShell, Command: "go test", Status: "running"}},
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "d", Kind: agent.ToolShell, Command: "ls", Status: "completed"}}}}}, 0)
	if tr.rows[0].tool.label != "Running command" || tr.rows[1].tool.label != "Ran command" {
		t.Fatalf("stored %+v %+v", tr.rows[0].tool, tr.rows[1].tool)
	}
	// It finishes on its own row, keeping its kind.
	tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "s", Output: []string{"ok"}}})
	if len(tr.rows) != 2 || tr.rows[0].tool.label != "Ran command" || tr.rows[0].tool.command != "go test" {
		t.Fatalf("finished stored call: %d rows, %+v", len(tr.rows), tr.rows[0].tool)
	}
}

// A call that failed or was refused says so; one still running doesn't yet.
func TestAFailedCallSaysSo(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "t", Kind: agent.ToolShell, Status: "running"}})
	if tr.rows[0].tool.failed {
		t.Fatal("a running call failed")
	}
	tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "t", Status: "error"}})
	tr.load([]agent.Message{{ID: "m", Role: agent.RoleAssistant, Parts: []agent.Part{
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "a", Kind: agent.ToolShell, Status: "failed"}},
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "b", Kind: agent.ToolShell, Status: "completed"}}}}}, 0)
	if !tr.rows[0].tool.failed || tr.rows[1].tool.failed {
		t.Fatalf("stored %+v %+v", tr.rows[0].tool, tr.rows[1].tool)
	}
	var live transcript
	live.reset()
	live.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "t", Kind: agent.ToolShell, Status: "declined"}})
	if !live.rows[0].tool.failed {
		t.Fatalf("declined %+v", live.rows[0].tool)
	}
}

// A backend that restarts mid-turn reports the round's calls again, finished
// ones included: each stays one row.
func TestARepeatedCallStaysOneRow(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.load([]agent.Message{{ID: "m", Role: agent.RoleAssistant, Parts: []agent.Part{
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "a", Kind: agent.ToolShell, Command: "ls", Status: "error"}},
		{Kind: agent.PartTool, Tool: &agent.Tool{ID: "b", Kind: agent.ToolShell, Command: "go test", Status: "running"}}}}}, 0)
	for _, id := range []string{"a", "b"} {
		tr.apply(agent.Event{Kind: agent.ToolStarted, Tool: &agent.Tool{ID: id, Kind: agent.ToolShell}})
		tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: id, Kind: agent.ToolShell}})
	}
	tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "a", Kind: agent.ToolShell, Status: "error"}})
	tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "b", Kind: agent.ToolShell, Status: "completed"}})
	// And once more after it finished, as a second restart would.
	tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "b", Kind: agent.ToolShell}})
	if len(tr.rows) != 2 || !tr.rows[0].tool.failed || tr.rows[1].tool.running || tr.rows[1].tool.command != "go test" {
		t.Fatalf("%d rows: %+v %+v", len(tr.rows), tr.rows[0].tool, tr.rows[1].tool)
	}
}

func TestFinishedTurnFoldsItsWorkAboveTheAnswer(t *testing.T) {
	var tr transcript
	tr.reset()
	tool := func(id string) *agent.Tool { return &agent.Tool{ID: id, Kind: agent.ToolRead} }
	tr.addUser("question", nil)
	tr.apply(agent.Event{Kind: agent.TurnStarted, Session: "s"})
	tr.apply(textEvent(agent.TextEnded, "s", "", "Let me look."))
	tr.apply(agent.Event{Kind: agent.ToolFinished, Session: "s", Tool: tool("a")})
	tr.apply(agent.Event{Kind: agent.ToolFinished, Session: "s", Tool: tool("b")})
	if items := tr.items(); len(items) != 4 || slices.ContainsFunc(items, func(it item) bool { return it.work != nil || it.answer }) {
		t.Fatalf("turn in flight folded: %+v", items)
	}
	tr.apply(agent.Event{Kind: agent.TextEnded, Session: "s", Text: &agent.TextEvent{Message: "m", Ordinal: 1, Text: "The answer."}})
	tr.apply(agent.Event{Kind: agent.TurnSucceeded, Session: "s"})
	items := tr.items()
	if len(items) != 3 || items[0].row.kind != rowUser || items[0].answer || len(items[1].work) != 3 ||
		items[2].row.text != "The answer." || !items[2].answer {
		t.Fatalf("items %+v", items)
	}
	if label := workLabel(items[1].work); label != "Worked · 2 steps" {
		t.Fatalf("label %q", label)
	}
}

func TestLeavingAConversationHandsOverItsUnsentText(t *testing.T) {
	h, p, _, _ := start(t)
	var left []chat.Unsent
	kernel.On(h, chat.Leaving, func(u chat.Unsent) { left = append(left, u) })
	p.NewChat("/work")
	p.draft = "half a thought"
	conversation := p.conv
	p.Open(agent.Session{ID: "s1"})
	if p.draft != "" {
		t.Fatalf("the draft stayed: %q", p.draft)
	}
	// The last one: what the first NewChat left is the empty start.
	if got := left[len(left)-1]; got != (chat.Unsent{Conversation: conversation, Text: "half a thought"}) {
		t.Fatalf("left %+v", got)
	}
	p.SetDraft("back again")
	if p.draft != "back again" || !p.focus {
		t.Fatalf("draft %q focus %v", p.draft, p.focus)
	}
	// An edit of an earlier message is not left behind as a new message.
	p.replacing, p.draft = true, "edited"
	p.NewChat("")
	if got := left[len(left)-1]; got.Text != "" || got.Conversation.Session != "s1" {
		t.Fatalf("left while editing %+v", got)
	}
}

func reads(f *plugintest.Agent, id agent.SessionID) int {
	n := 0
	for _, c := range f.Calls() {
		if c == "messages "+string(id) {
			n++
		}
	}
	return n
}

func TestAConversationComesBackAtOnceAsItWasLeft(t *testing.T) {
	h, p, f, _ := start(t)
	f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "from one"}}
	f.Stored["s2"] = []agent.Message{{Role: agent.RoleUser, Text: "from two"}}
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	first := p.t.rows[0]
	p.list.FollowEnd = false // scrolled up, away from the end
	p.expanded[first.id] = true
	p.Open(agent.Session{ID: "s2"})
	h.Flush()

	p.Open(agent.Session{ID: "s1"})
	if len(p.t.rows) != 1 || p.t.rows[0] != first || p.list.FollowEnd || !p.expanded[first.id] {
		t.Fatalf("not shown at once as left: rows %+v follow=%v expanded=%v", p.t.rows, p.list.FollowEnd, p.expanded)
	}
	h.Flush()
	if reads(f, "s1") != 2 || p.t.rows[0] != first {
		t.Fatalf("an unchanged read rebuilt the rows: reads %d rows %+v", reads(f, "s1"), p.t.rows)
	}

	f.Stored["s1"] = append(f.Stored["s1"], agent.Message{Role: agent.RoleUser, Text: "added elsewhere"})
	p.Open(agent.Session{ID: "s2"})
	h.Flush()
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	if len(p.t.rows) != 2 || p.t.rows[1].text != "added elsewhere" {
		t.Fatalf("a changed conversation was not read again: rows %+v", p.t.rows)
	}
}

func TestAKeptConversationFollowsItsTurnWhileAway(t *testing.T) {
	h, p, f, _ := start(t)
	f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "go"}}
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	p.Open(agent.Session{ID: "s2"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}, textEvent(agent.TextDelta, "s1", "on it", "")})

	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	if !p.t.busy || p.t.rows[len(p.t.rows)-1].text != "on it" || reads(f, "s1") != 1 {
		t.Fatalf("busy=%v rows=%+v reads=%d", p.t.busy, p.t.rows, reads(f, "s1"))
	}
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnSucceeded, Session: "s1"}})
	h.Flush()
	if reads(f, "s1") != 2 {
		t.Fatalf("the finished turn was not read: reads %d", reads(f, "s1"))
	}
}

func TestADroppedConnectionForgetsKeptTurns(t *testing.T) {
	h, p, _, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	p.Open(agent.Session{ID: "s2"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}})
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Down, Attempt: 1})
	if p.kept.find("s1") != nil {
		t.Fatal("a turn the drop cut off is still kept")
	}
}

func TestOnlyTheRecentConversationsAreKept(t *testing.T) {
	h, p, _, _ := start(t)
	for i := range keptLimit + 2 {
		p.Open(agent.Session{ID: agent.SessionID(fmt.Sprintf("s%d", i))})
		h.Flush()
	}
	if len(p.kept) != keptLimit || p.kept.find("s0") != nil || p.kept[0].id != agent.SessionID(fmt.Sprintf("s%d", keptLimit)) {
		t.Fatalf("kept %d, newest %s", len(p.kept), p.kept[0].id)
	}
}

// When the backend goes and comes back (as on a switch of backend), the chat
// is set up anew: nothing of the conversations it showed for the old one is
// kept or announced as left.
func TestTheChatStartsOverWithANewBackend(t *testing.T) {
	f := plugintest.NewAgent()
	f.Stored["s1"] = []agent.Message{{Role: agent.RoleUser, Text: "go"}}
	var p *Plugin
	h := kerneltest.New(t, f.New, (&kittest.Host{}).New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }))
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	p.Open(agent.Session{ID: "s2"})
	h.Flush()
	if p.kept.find("s1") == nil {
		t.Fatal("the conversation left was not kept")
	}
	first := p
	if err := h.Disable("fake-agent"); err != nil {
		t.Fatal(err)
	}
	var left []chat.Unsent
	kernel.On(h, chat.Leaving, func(u chat.Unsent) { left = append(left, u) })
	if err := h.Enable("fake-agent"); err != nil {
		t.Fatal(err)
	}
	h.Flush()
	if p == first || len(p.kept) != 0 || p.conv.Session != "" || len(left) != 0 {
		t.Fatalf("new instance %v, kept %d, open %q, left %+v", p != first, len(p.kept), p.conv.Session, left)
	}
}

func TestOnlyTheOpenConversationsEventsAskForAFrame(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s2"})
	h.Flush()
	p.Open(agent.Session{ID: "s1"}) // s2 is kept, and follows its events
	h.Flush()
	frames := h.Frames()
	f.Emit(agent.Event{Kind: agent.TurnStarted, Session: "s2"}, textEvent(agent.TextDelta, "s2", "away", ""),
		textEvent(agent.TextDelta, "other", "unknown", ""))
	h.RunPosts()
	if h.Frames() != frames {
		t.Fatalf("frames %d → %d for conversations not on show", frames, h.Frames())
	}
	if k := p.kept.find("s2"); k == nil || len(k.t.rows) != 1 || k.t.rows[0].text != "away" {
		t.Fatalf("the kept conversation did not follow its events: %+v", k)
	}
	f.Emit(agent.Event{Kind: agent.TurnStarted, Session: "s1"}, textEvent(agent.TextDelta, "s1", "here", ""))
	h.RunPosts()
	if h.Frames() != frames+1 || p.t.rows[0].text != "here" {
		t.Fatalf("frames %d → %d, rows %v for the open conversation; want one frame", frames, h.Frames(), kinds(p))
	}
}

func TestALongWaitSaysHowLongInsteadOfShimmering(t *testing.T) {
	h, p, f, _ := start(t)
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	f.Emit(agent.Event{Kind: agent.TurnStarted, Session: "s1"})
	h.RunPosts()
	tt.Frame()
	if !p.working() || tt.HasText("Working · ") {
		t.Fatalf("a wait starts with the shimmer: working %v, texts %q", p.working(), tt.Texts())
	}
	tt.Advance(3*time.Second + time.Millisecond)
	if !tt.HasText("Working · 3s") {
		t.Fatalf("after three seconds: %q", tt.Texts())
	}
	tt.Advance(62 * time.Second)
	if !tt.HasText("Working · 1m 05s") {
		t.Fatalf("after a minute: %q", tt.Texts())
	}
	// Something happening starts the wait over.
	f.Emit(agent.Event{Kind: agent.ToolCalled, Session: "s1", Tool: &agent.Tool{ID: "t1", Kind: agent.ToolShell, Command: "go test ./..."}})
	h.RunPosts()
	tt.Frame()
	if tt.HasText("Working · ") {
		t.Fatalf("the wait did not start over: %q", tt.Texts())
	}
	tt.Advance(2*time.Second + time.Millisecond)
	if !tt.HasText("Working · 2s") {
		t.Fatalf("two seconds into the new wait: %q", tt.Texts())
	}
}

func TestComposerFooterKeepsControlsOutsideInputAndOverflowsAtNarrowWidths(t *testing.T) {
	controls := &extension{setup: func(c *kernel.Context) error {
		kernel.Contribute(c, chat.ComposerPrimary, "extension.model", 0, shell.View{Render: func(c *ui.Context) {
			ui.Button(c, "Selected model").Shrink(0)
		}})
		return kernel.Contribute(c, chat.ComposerAccessory, "extension.settings", 0, shell.View{Render: func(c *ui.Context) {
			ui.Button(c, "Reasoning settings").Shrink(0)
		}})
	}}
	_, p, _, _ := start(t, controls.New)
	p.NewChat(t.TempDir())
	for _, width := range []float32{360, 900} {
		tt := ui.NewTester(p.view, int(width), 600)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		tt.Frame()
		tt.Frame()
		input, ok := tt.Find("Compose")
		if !ok {
			t.Fatal("missing input")
		}
		model, ok := tt.Find("Selected model")
		if !ok || model.Y < input.Y+input.H {
			t.Fatalf("model is not below input: %+v %+v texts=%q", model, input, tt.Texts())
		}
		if width < 600 {
			if tt.HasText("Reasoning settings") {
				t.Fatal("secondary controls should be in overflow")
			}
			if err := tt.Click("More composer options"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("Reasoning settings") {
				t.Fatal("overflow lost secondary controls")
			}
		} else if !tt.HasText("Reasoning settings") {
			t.Fatal("wide footer should show secondary controls")
		}
	}
}

func TestComposerOptionsStayInPopoverAndSurfaceActiveBadge(t *testing.T) {
	active := ""
	opts := &extension{setup: func(c *kernel.Context) error {
		return kernel.Contribute(c, chat.ComposerOptions, "extension.agent", 0, chat.ComposerOption{
			Title:  "Agent",
			Active: func() string { return active },
			Render: func(c *ui.Context) { ui.Button(c, "Pick agent").Shrink(0) },
		})
	}}
	_, p, _, _ := start(t, opts.New)
	p.NewChat(t.TempDir())
	tt := ui.NewTester(p.view, 900, 600)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	tt.Frame()
	if tt.HasText("Pick agent") {
		t.Fatal("composer option should stay inside the Chat options popover")
	}
	if err := tt.Click("Chat options"); err != nil {
		t.Fatalf("click Chat options: %v in %q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("Agent") || !tt.HasText("Pick agent") {
		t.Fatalf("Chat options popover missing option: %q", tt.Texts())
	}
	// Non-default option surfaces its active label on the footer trigger.
	active = "Claude Code"
	p.chatOptions = false
	tt.Frame()
	if !tt.HasText("Claude Code") {
		t.Fatalf("active option badge missing from footer: %q", tt.Texts())
	}
}

// An option's title keeps its line beside a wide control, as the workspace
// chip with a long name.
func TestAComposerOptionTitleStaysOnOneLine(t *testing.T) {
	for _, width := range []int{480, 640, 900, 1280} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			opts := &extension{setup: func(c *kernel.Context) error {
				kernel.Contribute(c, chat.ComposerOptions, "extension.agent", 0, chat.ComposerOption{
					Title:  "Agent",
					Render: func(c *ui.Context) { ui.Button(c, "PiG").Shrink(0) },
				})
				return kernel.Contribute(c, chat.ComposerOptions, "extension.workspace", -1, chat.ComposerOption{
					Title: "Workspace",
					Render: func(c *ui.Context) {
						ui.Box(c).Width(180).Shrink(0).Children(func() {
							ui.Text(c, "Fix Inventory.total() and remove()").SingleLine().Ellipsis("…").MinWidth(0)
						})
					},
				})
			}}
			_, p, _, _ := start(t, opts.New)
			p.NewChat(t.TempDir())
			tt := ui.NewTester(p.view, width, 600)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			tt.Frame()
			trigger := "Chat options"
			if tt.HasText("More composer options") {
				trigger = "More composer options"
			}
			if err := tt.Click(trigger); err != nil {
				t.Fatalf("click Chat options: %v in %q", err, tt.Texts())
			}
			tt.Frame()
			alone := ui.NewTester(func(c *ui.Context) { ui.Row(c).Children(func() { ui.Text(c, "Workspace").FontSize(12) }) }, 400, 100)
			alone.Frame()
			natural, _ := alone.Find("Workspace")
			title, ok := tt.Find("Workspace")
			if !ok || title.H > natural.H*1.5 || title.W < natural.W {
				t.Fatalf("the Workspace title is %+v, %+v on its own", title, natural)
			}
		})
	}
}

func TestTheComposerHintNamesOnlyActiveCompletions(t *testing.T) {
	hinted := &extension{setup: func(c *kernel.Context) error {
		return kernel.Contribute(c, chat.Completions, "extension.files", 0, chat.Completion{Trigger: '@', Hint: "mentions a file"})
	}}
	_, p, _, _ := start(t)
	p.NewChat(t.TempDir())
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("Enter sends  ·  Shift+Enter adds a line") {
		t.Fatalf("hint %q", tt.Texts())
	}
	_, p, _, _ = start(t, hinted.New)
	p.NewChat(t.TempDir())
	tt = ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("Enter sends  ·  Shift+Enter adds a line  ·  @ mentions a file") {
		t.Fatalf("hint %q", tt.Texts())
	}
}

type extension struct{ setup func(*kernel.Context) error }

func (f *extension) New() kernel.Plugin            { return f }
func (*extension) Manifest() kernel.Manifest       { return kernel.Manifest{ID: "extension"} }
func (e *extension) Setup(c *kernel.Context) error { return e.setup(c) }

func TestANewChatWithoutAFolderAsksForOne(t *testing.T) {
	dir := t.TempDir()
	ws := &plugintest.Workspace{Chosen: dir}
	_, p, _, _ := start(t, ws.New)
	p.NewChat("")
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("Choose a project") {
		t.Fatalf("gate missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("Compose"); ok {
		t.Fatal("the composer shows before a folder")
	}
	if err := tt.Click("Add a project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p.conv.Directory != dir {
		t.Fatalf("folder %q", p.conv.Directory)
	}
	if _, ok := tt.Find("Compose"); !ok {
		t.Fatal("the composer does not show after a folder")
	}
}

func TestTheFolderGateOffersTheBackendsProjects(t *testing.T) {
	for _, project := range []string{"inventory", "a b", "dự án"} {
		t.Run(fmt.Sprint(project), func(t *testing.T) {
			ws := &plugintest.Workspace{Dirs: []string{"/work/" + project, "/inbox"}, Inbox: "/inbox"}
			_, p, _, _ := start(t, ws.New)
			p.NewChat("")
			tt := ui.NewTester(p.view, 1000, 800)
			tt.Frame()
			if !tt.HasText("Choose a project") || tt.HasText("inbox") {
				t.Fatalf("gate %q", tt.Texts())
			}
			if err := tt.Click(project); err != nil {
				t.Fatalf("the gate does not offer the project: %v %q", err, tt.Texts())
			}
			tt.Frame()
			if p.conv.Directory != "/work/"+project {
				t.Fatalf("folder %q", p.conv.Directory)
			}
			if _, ok := tt.Find("Compose"); !ok {
				t.Fatal("the composer does not show after choosing a project")
			}
		})
	}
}

func TestAskingWithoutAFolderOpensTheComposer(t *testing.T) {
	_, p, _, _ := start(t)
	p.NewChat("")
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if err := tt.Click("Ask in the Inbox"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p.inbox {
		t.Fatal("the chat did not choose the Inbox")
	}
	if _, ok := tt.Find("Compose"); !ok {
		t.Fatal("the composer does not show for the Inbox")
	}
}

func TestARequirementStandsBeforeTheChat(t *testing.T) {
	required := &extension{setup: func(c *kernel.Context) error {
		return kernel.Contribute(c, chat.Requirements, "extension.required", 0, chat.Requirement{
			Needed: func() bool { return true },
			Render: func(c *ui.Context) { ui.Text(c, "Connect a provider") },
		})
	}}
	_, p, _, _ := start(t, required.New)
	p.NewChat("")
	tt := ui.NewTester(p.view, 1000, 800)
	tt.Frame()
	if !tt.HasText("Connect a provider") {
		t.Fatalf("requirement missing: %q", tt.Texts())
	}
	if tt.HasText("Choose a project") {
		t.Fatalf("the folder gate shows under a requirement: %q", tt.Texts())
	}
	if _, ok := tt.Find("Compose"); ok {
		t.Fatal("the composer shows under a requirement")
	}
}
func TestInitialReadRecoversWhenSameConnectionBecomesReady(t *testing.T) {
	h, p, a, _ := start(t)
	a.Fail["Messages"] = agent.ErrNotConnected
	p.Open(agent.Session{ID: "main"})
	h.Flush()
	if p.t.loaded {
		t.Fatal("failed read marked loaded")
	}
	delete(a.Fail, "Messages")
	a.Stored["main"] = []agent.Message{{ID: "first", Role: agent.RoleUser, Text: "restored task"}}
	kernel.Emit(h, agent.StatusChanged, a.State)
	h.Flush()
	if !p.t.loaded || len(p.t.rows) != 1 || p.t.rows[0].text != "restored task" {
		t.Fatal("first ready event did not restore transcript")
	}
}

func TestPendingRequestsSurviveHistoryReload(t *testing.T) {
	h, p, a, _ := start(t)
	p.Open(agent.Session{ID: "main"})
	h.Flush()
	request := agent.Interaction{ID: "question", Session: "main", Kind: agent.Confirm, Title: "Decision"}
	a.Emit(agent.Event{Kind: agent.InteractionRequested, Session: "main", Interaction: &request})
	approval := agent.Approval{ID: "approval", Session: "main", Kind: agent.ToolShell}
	a.Emit(agent.Event{Kind: agent.ApprovalRequested, Session: "main", Approval: &approval})
	h.Flush()
	p.load()
	h.Flush()
	var questions, approvals int
	for _, row := range p.t.rows {
		if row.interaction != nil && row.interaction.request.ID == "question" {
			questions++
		}
		if row.approval != nil && row.approval.ID == "approval" {
			approvals++
		}
	}
	if questions != 1 || approvals != 1 {
		t.Fatalf("requests lost: questions=%d approvals=%d", questions, approvals)
	}
}

func TestMessagesDuringATurnSteerQueueOrInterrupt(t *testing.T) {
	h, p, f, _ := start(t)
	var delivered []agent.Delivery
	f.OnSend = func(req agent.Send) { delivered = append(delivered, req.Deliver) }
	p.Open(agent.Session{ID: "s1", Directory: "/work"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}})
	if !p.running() {
		t.Fatal("the turn isn't running")
	}
	p.draft = "keep it short"
	p.send()
	h.Flush()
	p.draft = "then add tests"
	p.sendDuring(agent.DeliverQueue)
	h.Flush()
	p.draft = "stop, do this instead"
	p.sendDuring(agent.DeliverInterrupt)
	h.Flush()
	if !slices.Equal(delivered, []agent.Delivery{agent.DeliverSteer, agent.DeliverQueue, agent.DeliverInterrupt}) {
		t.Fatalf("delivered %v", delivered)
	}
	if got := f.Calls(); !slices.Contains(got, "send s1 keep it short") || p.draft != "" || !p.reloadAfterTurn {
		t.Fatalf("calls %q, draft %q, reload %v", got, p.draft, p.reloadAfterTurn)
	}

	// A refusal is said in the transcript.
	f.Fail = map[string]error{"Send": fmt.Errorf("%w: a message for a running turn takes text only", agent.ErrNotSent)}
	p.draft = "more"
	p.send()
	h.Flush()
	last := p.t.rows[len(p.t.rows)-1]
	if !strings.Contains(last.text, "The message was not sent: a message for a running turn takes text only.") {
		t.Fatalf("last row %+v", last)
	}
}

type approvalSnapshotAgent struct {
	agent.Service
	pending []agent.Approval
}

func (a *approvalSnapshotAgent) PendingApprovals(context.Context, agent.SessionID) ([]agent.Approval, error) {
	return a.pending, nil
}

func TestReconnectRestoresPendingToolApproval(t *testing.T) {
	for _, action := range []string{"run tests", "read file", "write changes"} {
		t.Run(fmt.Sprint(action), func(t *testing.T) { checkReconnectRestoresPendingToolApproval(t, action) })
	}
}

func checkReconnectRestoresPendingToolApproval(t *testing.T, action string) {
	h, p, f, _ := start(t)
	a := &approvalSnapshotAgent{Service: f}
	p.agent = a
	p.Open(agent.Session{ID: "s1"})
	h.Flush()
	kernel.Emit(h, agent.Events, []agent.Event{{Kind: agent.TurnStarted, Session: "s1"}})
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Down, Attempt: 1})
	a.pending = []agent.Approval{{ID: "approval", Session: "s1", Kind: agent.ToolShell, Action: action}}
	kernel.Emit(h, agent.StatusChanged, agent.Status{State: agent.Ready, Attempt: 2})
	h.Flush()
	if !p.t.waitingApproval() || !p.running() {
		t.Fatal("the reconnected conversation lost its pending approval or running state")
	}
}

type runningAgent struct {
	agent.Service
	running bool
}

func (a *runningAgent) Running(context.Context, agent.SessionID) (bool, error) { return a.running, nil }

// A conversation opened while a turn started elsewhere is running shows its
// history and steers that turn instead of sending a new one.
func TestOpenMidTurnSteers(t *testing.T) {
	for _, end := range []agent.EventKind{agent.TurnSucceeded, agent.TurnInterrupted, agent.TurnFailed} {
		t.Run(fmt.Sprint(end), func(t *testing.T) {
			h, p, f, _ := start(t)
			f.Stored["s1"] = []agent.Message{{ID: "u1", Role: agent.RoleUser, Text: "do the work"}}
			var delivered []agent.Delivery
			f.OnSend = func(req agent.Send) { delivered = append(delivered, req.Deliver) }
			a := &runningAgent{Service: f, running: true}
			p.agent = a
			p.Open(agent.Session{ID: "s1"})
			h.Flush()
			if !p.running() || p.t.lastUser() < 0 {
				t.Fatalf("running %v, rows %d: the open turn or its history is missing", p.running(), len(p.t.rows))
			}
			p.draft = "also check the headers"
			p.send()
			h.Flush()
			if !slices.Equal(delivered, []agent.Delivery{agent.DeliverSteer}) {
				t.Fatalf("delivered %v, want a steer", delivered)
			}

			// Its end settles the conversation as usual.
			a.running = false
			kernel.Emit(h, agent.Events, []agent.Event{{Kind: end, Session: "s1"}})
			h.Flush()
			if p.running() {
				t.Fatal("still running after the turn ended")
			}
		})
	}
}
