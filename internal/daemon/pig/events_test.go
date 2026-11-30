package pig

import (
	"fmt"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableharness "github.com/MichaelKinsy/PiG/durable/harness"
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
		"ok\n<harness>\n[warn] Output truncated\n</harness>":                              "ok\n[warn] Output truncated",
		"plain\n":                         "plain\n",
		"a<harness>\nx\n</harness>":       "a<harness>\nx\n</harness>",
		"echo </harness>\n</harness>":     "echo </harness>\n</harness>",
	} {
		if got := shownOutput(in); got != want {
			t.Errorf("shownOutput(%q) = %q, want %q", in, got, want)
		}
	}
}
