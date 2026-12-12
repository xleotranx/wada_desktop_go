package pig

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	durableharness "github.com/Pi-in-Go/PiG/durable/harness"
	"wada-desktop-go/internal/protocol"
)

func generating(text string) *durableharness.LiveState {
	return &durableharness.LiveState{
		Run: &durableharness.LiveRun{},
		Generation: &durableharness.LiveGeneration{Attempt: 1, Message: &ai.AssistantMessage{
			Content: []ai.AssistantContentBlock{ai.TextContent{Text: text}},
		}},
	}
}

func answered(text string) []durable.EntryRecord {
	return []durable.EntryRecord{{Id: 1, Model: []ai.Message{
		ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: text}}},
	}}}
}

func textEvents(evs []protocol.Event) []string {
	var out []string
	label := map[protocol.EventKind]func(protocol.Event) string{
		protocol.EventTextDelta:     func(ev protocol.Event) string { return fmt.Sprintf("delta %q", ev.Text.Delta) },
		protocol.EventTextEnded:     func(ev protocol.Event) string { return fmt.Sprintf("ended %q", ev.Text.Text) },
		protocol.EventTurnSucceeded: func(protocol.Event) string { return "succeeded" },
	}
	for _, ev := range evs {
		if f, ok := label[ev.Kind]; ok {
			out = append(out, f(ev))
		}
	}
	return out
}

// The live message is a throttled partial: text the model wrote after the
// last live state is sent from the committed answer before the block ends.
func TestTranslateSendsTheTextTheLiveMessageNeverShowed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []durable.EntryRecord
		want    string
	}{
		{"committed answer", answered("Hello world."), `[delta "Hello wor" delta "ld." ended "Hello world."]`},
		{"an older answer", answered("Something else"), `[delta "Hello wor" ended "Hello wor"]`},
		{"no answer yet", nil, `[delta "Hello wor" ended "Hello wor"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &translator{session: "s"}
			evs, _ := tr.translate(generating("Hello wor"), nil)
			more, ended := tr.translate(&durableharness.LiveState{Run: &durableharness.LiveRun{}}, tc.entries)
			if got := fmt.Sprint(textEvents(append(evs, more...))); got != tc.want || ended {
				t.Fatalf("text events = %s (ended %v), want %s", got, ended, tc.want)
			}
		})
	}

	// The turn's end flushes the same way when the generation and the run end
	// together.
	tr := &translator{session: "s"}
	evs, _ := tr.translate(generating("Done, say the word if you want"), nil)
	more, ended := tr.translate(&durableharness.LiveState{}, answered("Done, say the word if you want them committed."))
	want := `[delta "Done, say the word if you want" delta " them committed." ended "Done, say the word if you want them committed." succeeded]`
	if got := fmt.Sprint(textEvents(append(evs, more...))); got != want || !ended {
		t.Fatalf("text events = %s (ended %v), want %s", got, ended, want)
	}
}

// A tool slot carries no arguments, so the command its rows show comes from
// the committed call that started the round.
func TestTranslateToolEventsCarryTheCommand(t *testing.T) {
	call := []durable.EntryRecord{{Id: 1, Model: []ai.Message{
		ai.AssistantMessage{Content: []ai.AssistantContentBlock{
			ai.ToolCall{ID: "c1", Name: "bash", Arguments: ai.JsonObject{"command": "python3 -m unittest"}},
		}},
	}}}
	slot := func(status durableharness.ToolSlotStatus) *durableharness.LiveState {
		return &durableharness.LiveState{Run: &durableharness.LiveRun{}, Tools: []durableharness.ToolSlot{
			{CallId: "c1", Name: "bash", Status: status},
		}}
	}
	tr := &translator{session: "s"}
	evs, _ := tr.translate(slot(durableharness.ToolSlotRunning), call)
	more, _ := tr.translate(slot(durableharness.ToolSlotDone), call)
	var got []string
	for _, ev := range append(evs, more...) {
		if ev.Tool != nil {
			got = append(got, fmt.Sprintf("%s %q", ev.Kind, ev.Tool.Command))
		}
	}
	want := fmt.Sprint([]string{
		fmt.Sprintf("%s %q", protocol.EventToolStarted, "python3 -m unittest"),
		fmt.Sprintf("%s %q", protocol.EventToolCalled, "python3 -m unittest"),
		fmt.Sprintf("%s %q", protocol.EventToolFinished, "python3 -m unittest"),
	})
	if fmt.Sprint(got) != want {
		t.Fatalf("tool events = %v, want %s", got, want)
	}
}

// A run the user stopped ends as interrupted; one the host's crashes cut off
// is a failure that says what happened.
func TestTranslateTurnEndReasons(t *testing.T) {
	ended := func(reason durableharness.RunFailureReason, detail string) protocol.Event {
		tr := &translator{session: "s"}
		tr.translate(&durableharness.LiveState{Run: &durableharness.LiveRun{}}, nil)
		end := &durableharness.RunFailure{Reason: reason}
		if detail != "" {
			end.Detail = &detail
		}
		evs, _ := tr.translate(&durableharness.LiveState{RunFailure: end}, nil)
		return evs[len(evs)-1]
	}
	if ev := ended(durableharness.RunAborted, ""); ev.Kind != protocol.EventTurnInterrupted || ev.Error != "" {
		t.Fatalf("aborted run ended as %s %q", ev.Kind, ev.Error)
	}
	if ev := ended(durableharness.RunInterrupted, "the host stopped 3 times"); ev.Kind != protocol.EventTurnFailed || ev.Error != "the host stopped 3 times" {
		t.Fatalf("interrupted run ended as %s %q", ev.Kind, ev.Error)
	}
}

// The live output is throttled: a finished call shows its committed result,
// and the live output only while no result has been committed.
func TestAFinishedCallShowsItsWholeResult(t *testing.T) {
	call := durable.EntryRecord{Id: 1, Model: []ai.Message{ai.AssistantMessage{Content: []ai.AssistantContentBlock{
		ai.ToolCall{ID: "c1", Name: "bash", Arguments: ai.JsonObject{"command": "cat a; cat b"}},
	}}}}
	result := durable.EntryRecord{Id: 2, Model: []ai.Message{ai.ToolResultMessage{ToolCallID: "c1",
		Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "a\nb\n"}}}}}
	partial := "a"
	finished := func(entries []durable.EntryRecord, entry *durable.EntryId) []string {
		tr := &translator{session: "s"}
		tr.translate(&durableharness.LiveState{Run: &durableharness.LiveRun{}, Tools: []durableharness.ToolSlot{
			{CallId: "c1", Name: "bash", Status: durableharness.ToolSlotRunning, Output: &partial},
		}}, entries[:1])
		evs, _ := tr.translate(&durableharness.LiveState{Run: &durableharness.LiveRun{}, Tools: []durableharness.ToolSlot{
			{CallId: "c1", Name: "bash", Status: durableharness.ToolSlotDone, Output: &partial, Entry: entry},
		}}, entries)
		for _, ev := range evs {
			if ev.Kind == protocol.EventToolFinished {
				return ev.Tool.Output
			}
		}
		return nil
	}
	id := durable.EntryId(2)
	if got := finished([]durable.EntryRecord{call, result}, &id); fmt.Sprint(got) != fmt.Sprint([]string{"a\nb\n"}) {
		t.Fatalf("a committed call shows %q", got)
	}
	if got := finished([]durable.EntryRecord{call}, nil); fmt.Sprint(got) != fmt.Sprint([]string{"a"}) {
		t.Fatalf("an uncommitted call shows %q", got)
	}
}

func TestShownOutputUnwrapsDiagnostics(t *testing.T) {
	for in, want := range map[string]string{
		"<harness>\n[error] Tool call blocked: The user rejected this action.\n</harness>": "[error] Tool call blocked: The user rejected this action.",
		"ok\n<harness>\n[warn] Output truncated\n</harness>":                               "ok\n[warn] Output truncated",
		"plain\n":                     "plain\n",
		"a<harness>\nx\n</harness>":   "a<harness>\nx\n</harness>",
		"echo </harness>\n</harness>": "echo </harness>\n</harness>",
	} {
		if got := shownOutput(in); got != want {
			t.Errorf("shownOutput(%q) = %q, want %q", in, got, want)
		}
	}
}

// aae04c0: repeated live snapshots followed by a committed suffix emit each byte once.
func FuzzCommittedAnswer(f *testing.F) {
	f.Add("hé", "llo", " 🌏")
	f.Add("x", "", "")
	f.Fuzz(func(t *testing.T, prefix, middle, tail string) {
		if prefix == "" {
			return
		}
		tr := translator{session: "s"}
		answer := prefix + middle + tail
		var events []protocol.Event
		for _, s := range []string{prefix, prefix, prefix + middle} {
			next, _ := tr.translate(generating(s), nil)
			events = append(events, next...)
		}
		last, ended := tr.translate(&durableharness.LiveState{}, answered(answer))
		var text strings.Builder
		ends := 0
		for _, ev := range append(events, last...) {
			if ev.Kind == protocol.EventTextDelta {
				text.WriteString(ev.Text.Delta)
			}
			if ev.Kind == protocol.EventTextEnded {
				ends++
				if ev.Text.Text != answer {
					t.Fatal("wrong final text")
				}
			}
		}
		if !ended || ends != 1 || text.String() != answer {
			t.Fatalf("ended %t, %d blocks, %q", ended, ends, text.String())
		}
	})
}

// 307f35f: mutations to a candidate metadata record cannot leak into the live one.
func TestRecordCopyIsolation(t *testing.T) {
	for n := 1; n <= 16; n++ {
		r := record{Allowed: map[string]bool{}, Attachments: map[string]attachment{}, Policy: &protocol.ToolPolicy{}}
		for i := range n {
			key := fmt.Sprint(i)
			r.Allowed[key] = true
			r.Attachments[key] = attachment{Files: []protocol.File{{Name: key}}}
			r.Policy.Allow = append(r.Policy.Allow, protocol.ToolShell)
			r.Policy.Deny = append(r.Policy.Deny, protocol.ToolShell)
		}
		candidate := cloneRecord(r)
		for i := range n {
			key := fmt.Sprint(i)
			delete(candidate.Allowed, key)
			candidate.Attachments[key].Files[0].Name = "changed"
			delete(candidate.Attachments, key)
			candidate.Policy.Allow[i] = ""
			candidate.Policy.Deny[i] = ""
			if !r.Allowed[key] || len(r.Attachments[key].Files) != 1 || r.Attachments[key].Files[0].Name != key || r.Policy.Allow[i] != protocol.ToolShell || r.Policy.Deny[i] != protocol.ToolShell {
				t.Fatal("record shares mutable state")
			}
		}
	}
}

// 438e68a, 6f43a6e, 78606af, d83ffd2, 97fe3e3. Use the same input at
// the approval, live call, committed result and repeated snapshot boundaries.
func FuzzToolLifecycle(f *testing.F) {
	f.Add("echo 'a && b'", "partial", "\nlast", true, uint8(0))
	f.Add("cat <file>", "é", "", false, uint8(1))
	f.Fuzz(func(t *testing.T, command, partial, tail string, failed bool, which uint8) {
		if !utf8.ValidString(command) || command == "" {
			return
		}
		name := []string{"bash", "create_workspace", "stop_agent", "list_profiles", "wait_agent", "spawn_agent"}[which%6]
		args := ai.JsonObject{"command": command, "path": "fallback"}
		raw, err := json.Marshal(args)
		if err != nil || approvalResource(raw) != command {
			t.Fatal("approval lost command")
		}
		call := durable.EntryRecord{Id: 1, Model: []ai.Message{ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "c", Name: name, Arguments: args}}}}}
		text := partial + tail
		result := durable.EntryRecord{Id: 2, Model: []ai.Message{ai.ToolResultMessage{ToolCallID: "c", IsError: failed, Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text + "\n<harness>\nnotice\n</harness>"}}}}}
		slot := durableharness.ToolSlot{CallId: "c", Name: name, Status: durableharness.ToolSlotRunning, Output: &partial}
		live := &durableharness.LiveState{Run: &durableharness.LiveRun{}, Tools: []durableharness.ToolSlot{slot}}
		tr := translator{session: "s"}
		entries := []durable.EntryRecord{call}
		var kinds []protocol.EventKind
		for i := range 4 {
			if i == 2 {
				entries = append(entries, result)
				live.Tools[0].Entry = &result.Id
				live.Tools[0].Status = durableharness.ToolSlotDone
			}
			events, _ := tr.translate(live, entries)
			for _, ev := range events {
				if ev.Tool == nil {
					continue
				}
				kinds = append(kinds, ev.Kind)
				expected := protocol.ToolOther
				if name == "bash" {
					expected = protocol.ToolShell
				}
				if ev.Tool.Command != command || ev.Tool.Name != name || ev.Tool.Kind != expected {
					t.Fatalf("wrong tool identity %+v", ev.Tool)
				}
				if ev.Kind == protocol.EventToolFinished && (!slices.Equal(ev.Tool.Output, []string{text + "\nnotice"}) || (ev.Tool.Status == "error") != failed) {
					t.Fatalf("wrong committed result %+v", ev.Tool)
				}
			}
		}
		if !slices.Equal(kinds, []protocol.EventKind{protocol.EventToolStarted, protocol.EventToolCalled, protocol.EventToolFinished}) {
			t.Fatalf("duplicate or missing events %v", kinds)
		}
	})
}

func FuzzTurnTermination(f *testing.F) {
	f.Add("interrupted", true)
	f.Add("", false)
	f.Fuzz(func(t *testing.T, detail string, aborted bool) {
		tr := translator{session: "s"}
		tr.translate(generating("live"), nil)
		failure := &durableharness.RunFailure{Reason: durableharness.RunInterrupted, Detail: &detail}
		if aborted {
			failure.Reason = durableharness.RunAborted
		}
		final := &durableharness.LiveState{RunFailure: failure}
		events, ended := tr.translate(final, nil)
		if !ended || len(events) == 0 {
			t.Fatal("missing terminal event")
		}
		last := events[len(events)-1]
		if aborted && (last.Kind != protocol.EventTurnInterrupted || last.Error != "") || !aborted && (last.Kind != protocol.EventTurnFailed || last.Error == "" || detail != "" && last.Error != detail) {
			t.Fatalf("wrong termination %+v", last)
		}
		if again, ended := tr.translate(final, nil); ended || len(again) > 0 {
			t.Fatal("duplicate termination")
		}
	})
}
