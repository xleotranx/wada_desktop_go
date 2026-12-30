package chat

import (
	"reflect"
	"slices"
	"strings"

	"testing"

	"wada-desktop-go/internal/contract/agent"
)

func TestWorkLabelNamesWhatTheTurnChanged(t *testing.T) {
	tool := func(kind agent.ToolKind, failed bool) *row {
		return &row{kind: rowTool, tool: &toolRow{kind: kind, failed: failed}}
	}
	for _, tc := range []struct {
		name string
		work []*row
		want string
	}{
		{"edits and commands", []*row{tool(agent.ToolEdit, false), tool(agent.ToolShell, false), tool(agent.ToolRead, false)}, "1 edit · 1 command"},
		{"failures", []*row{tool(agent.ToolShell, true), tool(agent.ToolShell, true)}, "2 commands · 2 failures"},
		{"only looking", []*row{tool(agent.ToolRead, false), tool(agent.ToolSearch, false)}, "2 steps"},
		{"a call still running", []*row{tool(agent.ToolEdit, false), {kind: rowTool, tool: &toolRow{kind: agent.ToolShell, running: true}}}, "1 edit · 1 command"},
	} {
		if got := workLabel(tc.work); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if !workFailed([]*row{tool(agent.ToolRead, false), tool(agent.ToolEdit, true)}) {
		t.Error("a failed edit does not mark the work failed")
	}
	if workFailed([]*row{tool(agent.ToolRead, false)}) {
		t.Error("work without failures marks the work failed")
	}
}

func (t *transcript) fold() []item {
	f := folding{items: make([]item, 0, len(t.rows))}
	t.foldInto(&f)
	return f.items
}

func workLen(it item) int {
	if it.work == nil {
		return 0
	}
	return len(it.work.rows)
}

func TestReadSumTracksEveryMessageField(t *testing.T) {
	messages := []agent.Message{{
		ID: "m1", Role: agent.RoleAssistant, Text: "hi",
		Files: []agent.File{{Name: "a.txt", MIME: "text/plain", Data: []byte("a")}},
		Parts: []agent.Part{{Kind: agent.PartTool, Tool: &agent.Tool{
			ID: "t1", Name: "shell", Kind: agent.ToolShell, Command: "ls",
			Output: []string{"a", "b"}, Status: "completed", Exit: 1, Truncated: true,
		}}},
		Model: agent.ModelRef{Provider: "p", ID: "m", Variant: "v"},
		Cost:  1.5, Tokens: agent.Tokens{Input: 1, Output: 2, Reasoning: 3, CacheRead: 4, CacheWrite: 5},
	}}
	base := readSum(messages)
	if again := readSum(messages); again != base {
		t.Fatalf("same messages summed %d then %d", base, again)
	}
	changed := []func(*agent.Message){
		func(m *agent.Message) { m.ID = "m2" },
		func(m *agent.Message) { m.Role = agent.RoleUser },
		func(m *agent.Message) { m.Text = "bye" },
		func(m *agent.Message) { m.Files[0].Name = "b.txt" },
		func(m *agent.Message) { m.Files[0].MIME = "image/png" },
		func(m *agent.Message) { m.Files[0].Data = []byte("b") },
		func(m *agent.Message) { m.Parts[0].Kind = agent.PartText },
		func(m *agent.Message) { m.Parts[0].Text = "x" },
		func(m *agent.Message) { m.Parts[0].Tool.ID = "t2" },
		func(m *agent.Message) { m.Parts[0].Tool.Name = "read" },
		func(m *agent.Message) { m.Parts[0].Tool.Kind = agent.ToolRead },
		func(m *agent.Message) { m.Parts[0].Tool.Command = "cat" },
		func(m *agent.Message) { m.Parts[0].Tool.Output = []string{"a"} },
		func(m *agent.Message) { m.Parts[0].Tool.Status = "failed" },
		func(m *agent.Message) { m.Parts[0].Tool.Exit = 2 },
		func(m *agent.Message) { m.Parts[0].Tool.Truncated = false },
		func(m *agent.Message) { m.Parts[0].Tool = nil },
		func(m *agent.Message) { m.Model.Provider = "q" },
		func(m *agent.Message) { m.Model.ID = "n" },
		func(m *agent.Message) { m.Model.Variant = "w" },
		func(m *agent.Message) { m.Cost = 2.5 },
		func(m *agent.Message) { m.Tokens.Input = 9 },
		func(m *agent.Message) { m.Tokens.Output = 9 },
		func(m *agent.Message) { m.Tokens.Reasoning = 9 },
		func(m *agent.Message) { m.Tokens.CacheRead = 9 },
		func(m *agent.Message) { m.Tokens.CacheWrite = 9 },
	}
	for i, change := range changed {
		copy := slices.Clone(messages)
		copy[0].Files = slices.Clone(copy[0].Files)
		copy[0].Parts = slices.Clone(copy[0].Parts)
		tool := *copy[0].Parts[0].Tool
		tool.Output = slices.Clone(tool.Output)
		copy[0].Parts[0].Tool = &tool
		change(&copy[0])
		if got := readSum(copy); got == base {
			t.Fatalf("change %d summed as unchanged", i)
		}
	}
}

// The folded items are built again only when what folding reads changes:
// words streaming into a row reuse them, a row added, a row changing kind,
// a row removed or the turn settling builds them anew.
func TestItemsAreReusedUntilTheShapeChanges(t *testing.T) {
	var tr transcript
	tr.reset()
	tr.addUser("go", nil)
	tr.apply(agent.Event{Kind: agent.TurnStarted})
	tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "t1", Kind: agent.ToolShell, Command: "ls"}})
	tr.apply(textEvent(agent.TextDelta, "", "Here", ""))
	first := tr.items()
	same := func(a, b []item) bool { return len(a) == len(b) && len(a) > 0 && &a[0] == &b[0] }

	tr.apply(textEvent(agent.TextDelta, "", " it is", ""))
	if got := tr.items(); !same(got, first) || got[len(got)-1].row.text != "Here it is" {
		t.Fatal("a streamed word built the items again, or was not seen")
	}
	if n := testing.AllocsPerRun(50, func() { tr.items() }); n != 0 {
		t.Fatalf("reading unchanged items allocates %v times", n)
	}
	steps := []struct {
		name   string
		change func()
		folded bool // the turn's work is folded after it
	}{
		{"the words end", func() { tr.apply(textEvent(agent.TextEnded, "", "", "Here it is")) }, true},
		{"the turn settles", func() { tr.apply(agent.Event{Kind: agent.TurnSucceeded}) }, true},
		{"a note is added", func() { tr.note("noted") }, true},
		{"the turn is dropped", func() { tr.dropLastTurn() }, false},
	}
	prev := tr.items()
	for _, s := range steps {
		s.change()
		got := tr.items()
		if same(got, prev) && len(got) == len(prev) {
			t.Fatalf("%s: the items were not built again", s.name)
		}
		folded := false
		for _, it := range got {
			folded = folded || it.work != nil
		}
		if folded != s.folded {
			t.Fatalf("%s: folded %v, want %v", s.name, folded, s.folded)
		}
		fresh := tr.fold()
		if len(fresh) != len(got) {
			t.Fatalf("%s: %d items kept, %d built afresh", s.name, len(got), len(fresh))
		}
		for i := range fresh {
			if fresh[i].key != got[i].key || fresh[i].row != got[i].row || workLen(fresh[i]) != workLen(got[i]) {
				t.Fatalf("%s: item %d differs from one built afresh", s.name, i)
			}
		}
		prev = got
	}
}

func BenchmarkTranscriptItems(b *testing.B) {
	var tr transcript
	tr.reset()
	for range 2500 {
		tr.addUser("question", nil)
		tr.add(&row{kind: rowText, text: "answer"})
	}
	tr.items()
	for b.Loop() {
		tr.items()
	}
}

func BenchmarkToolPreview(b *testing.B) {
	tool := agent.Tool{Output: []string{strings.Repeat("build output\n", 20000)}}
	for b.Loop() {
		newToolRow(tool, false)
	}
}

// 1983ca0, 64ce05b, 97fe3e3: repeated tools keep one row and the final status.
func FuzzToolPreview(f *testing.F) {
	f.Add("a\nb\n\nc\nd", "e\nf\ng\n", uint8(3))
	f.Add("", "\n", uint8(0))
	f.Fuzz(func(t *testing.T, a, b string, repeats uint8) {
		if len(a)+len(b) > 65536 {
			return
		}
		tool := agent.Tool{ID: "call", Command: "build", Kind: agent.ToolShell, Status: "running"}
		var tr transcript
		tr.load([]agent.Message{{Role: agent.RoleAssistant, Parts: []agent.Part{{Kind: agent.PartTool, Tool: &tool}}}}, 1)
		for range int(repeats%8) + 1 {
			tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &tool})
		}
		tool.Status = "failed"
		tool.Output = []string{a, b}
		for range 2 {
			tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &tool})
		}
		var lines []string
		for _, piece := range tool.Output {
			lines = append(lines, strings.Split(strings.TrimRight(piece, "\n"), "\n")...)
		}
		want := append([]string{"$ build"}, lines[max(0, len(lines)-6):]...)
		if len(tr.rows) != 1 || tr.rows[0].tool.running || !tr.rows[0].tool.failed || !slices.Equal(tr.rows[0].tool.detail, want) {
			t.Fatalf("unexpected tool rows %v", tr.rows)
		}
	})
}

func FuzzTranscriptFold(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{0, 1, 3, 4, 2, 7, 0, 1, 2, 5})
	f.Fuzz(func(t *testing.T, ops []byte) {
		var tr transcript
		tr.reset()
		for i, op := range ops[:min(len(ops), 80)] {
			switch op % 10 {
			case 0:
				tr.addUser("ask", nil)
			case 1:
				tr.apply(agent.Event{Kind: agent.TurnStarted})
			case 2:
				tr.apply(textEvent(agent.TextDelta, "", "word", ""))
			case 3:
				tr.apply(textEvent(agent.TextEnded, "", "", "answer"))
			case 4:
				tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "t"}})
			case 5:
				tr.apply(agent.Event{Kind: agent.TurnInterrupted})
			case 6:
				tr.settle()
			case 7:
				tr.settle()
				tr.dropLastTurn()
				tr.note("replacement")
			case 8:
				tr.reset()
			case 9:
				tr.note("note")
			}
			if !reflect.DeepEqual(tr.items(), tr.fold()) {
				t.Fatalf("stale cache after %v", ops[:i+1])
			}
		}
	})
}

func TestToolAndStopTransitions(t *testing.T) {
	for kind, labels := range map[agent.ToolKind][2]string{
		agent.ToolShell: {"Running command", "Ran command"}, agent.ToolRead: {"Reading files", "Read files"}, agent.ToolSearch: {"Searching", "Searched"}, agent.ToolEdit: {"Editing files", "Edited files"}, agent.ToolFetch: {"Fetching from the web", "Fetched from the web"}, agent.ToolOther: {"Using custom", "Used custom"},
	} {
		for _, status := range []string{"running", "error", "failed", "declined", "completed"} {
			var tr transcript
			tr.reset()
			tr.apply(agent.Event{Kind: agent.TurnStarted})
			tool := agent.Tool{ID: "t", Name: "custom", Kind: kind}
			tr.apply(agent.Event{Kind: agent.ToolStarted, Tool: &tool})
			tr.apply(agent.Event{Kind: agent.ToolCalled, Tool: &agent.Tool{ID: "t"}})
			if got := tr.rows[0].tool.label; got != labels[0] {
				t.Fatalf("%v: %q", kind, got)
			}
			if status != "running" {
				tr.apply(agent.Event{Kind: agent.ToolFinished, Tool: &agent.Tool{ID: "t", Status: status}})
			}
			for range 3 {
				tr.apply(agent.Event{Kind: agent.TurnInterrupted})
			}
			got := tr.rows[0].tool
			if got.label != labels[1] || got.running || got.failed != (status != "running" && status != "completed") || tr.busy || len(tr.rows) != 2 || tr.rows[1].text != "The turn was stopped." {
				t.Fatalf("kind %v status %s: %+v", kind, status, got)
			}
		}
	}
}

func BenchmarkTranscriptTurnLayout(b *testing.B) {
	var tr transcript
	tr.reset()
	for range 2500 {
		tr.addUser("question", nil)
		tr.add(&row{kind: rowText, text: "answer"})
	}
	tr.items()
	b.Run("full", func(b *testing.B) {
		for b.Loop() {
			tr.busy = !tr.busy
			tr.fold()
		}
	})
	b.Run("incremental", func(b *testing.B) {
		for b.Loop() {
			tr.busy = !tr.busy
			tr.items()
		}
	})
}
