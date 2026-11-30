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
