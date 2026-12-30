package tabs

import (
	"fmt"
	"slices"
	"testing"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/tabs"
	"wada-desktop-go/internal/contract/workspace"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
)

func many(n int) []tabs.Tab {
	out := make([]tabs.Tab, n)
	for i := range out {
		out[i] = tabs.Tab{ID: fmt.Sprintf("#%d", i), Kind: tabs.Conversation, Title: fmt.Sprintf("Chat %d", i)}
	}
	return out
}

func TestFitKeepsEveryTabWhileThereIsRoom(t *testing.T) {
	for _, width := range []float32{0, 12 * tabMinWidth} {
		if shown, hidden, _ := fit(many(12), "#0", width, nil); len(shown) != 12 || hidden != nil {
			t.Fatalf("width %v: %d shown, %d hidden", width, len(shown), len(hidden))
		}
	}
}

func TestFitMovesTabsIntoTheOverflowButNeverTheActiveOne(t *testing.T) {
	width := float32(4*tabMinWidth + overflowWidth)
	shown, hidden, _ := fit(many(12), "#11", width, nil)
	if len(shown) != 4 || len(hidden) != 8 || shown[3].ID != "#11" || hidden[0].ID != "#3" {
		t.Fatalf("shown %v hidden %v", shown, hidden)
	}
	if !slices.IsSortedFunc(append(slices.Clone(shown[:3]), hidden...), func(a, b tabs.Tab) int { return len(a.ID) - len(b.ID) }) {
		t.Fatal("the order changed")
	}
}

func agentID(i int) agent.SessionID { return agent.SessionID(fmt.Sprintf("c%d", i)) }

func TestANarrowStripStillReachesEveryTab(t *testing.T) {
	ws := &plugintest.Workspace{Dirs: []string{"/w/app"}}
	for i := range 12 {
		ws.Convs = append(ws.Convs, workspace.Conversation{ID: agentID(i), Title: fmt.Sprintf("Chat %d", i), Directory: "/w/app"})
	}
	f := start(t, nil, ws)
	for i := range 12 {
		f.open(agentID(i))
		if i < 11 {
			f.chat.NewChat("/w/app")
		}
	}
	tt := ui.NewTester(f.p.strip, 700, 50)
	tt.Frame()
	tt.Frame() // fitted to the width the first frame measured
	if tt.HasText("Chat 11") == false || tt.HasText("Chat 10") {
		t.Fatalf("strip %q", tt.Texts())
	}
	if err := tt.Click("More tabs"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Chat 10"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Frame()
	f.h.Flush()
	if a, _ := f.p.Active(); a.Title != "Chat 10" {
		t.Fatalf("active %q", a.Title)
	}
}

func BenchmarkOverflow(b *testing.B) {
	list := many(500)
	var buf []tabs.Tab
	for b.Loop() {
		var shown, hidden []tabs.Tab
		shown, hidden, buf = fit(list, "#499", 800, buf)
		if len(shown) == 0 || len(hidden) == 0 {
			b.Fatal("empty partition")
		}
	}
}

func FuzzTabPartition(f *testing.F) {
	f.Add(uint8(10), uint8(9), uint16(50))
	f.Add(uint8(1), uint8(1), uint16(2))
	f.Fuzz(func(t *testing.T, count, selected uint8, width uint16) {
		list := many(int(count))
		active := fmt.Sprintf("#%d", selected)
		shown, hidden, _ := fit(list, active, float32(width), nil)
		// The reference removes the last inactive tab until the strip fits.
		want := slices.Clone(list)
		var overflow []tabs.Tab
		if width > 0 && float32(len(list))*tabMinWidth > float32(width) {
			for i := len(want) - 1; i >= 0 && float32(len(want))*tabMinWidth+overflowWidth > float32(width); i-- {
				if want[i].ID != active {
					overflow = append(overflow, want[i])
					want = slices.Delete(want, i, i+1)
				}
			}
		}
		slices.Reverse(overflow)
		same := func(a, b tabs.Tab) bool { return a.ID == b.ID }
		if !slices.EqualFunc(shown, want, same) || !slices.EqualFunc(hidden, overflow, same) || !slices.EqualFunc(list, many(int(count)), same) {
			t.Fatal("partition or input changed")
		}
	})
}
