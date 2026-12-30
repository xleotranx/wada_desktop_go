package chat

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"wada-desktop-go/internal/contract/agent"
)

type rowKind uint8

const (
	rowUser        rowKind = iota // the user's words
	rowText                       // a finished answer, as markdown
	rowStream                     // an answer still arriving
	rowTool                       // one tool call
	rowApproval                   // a permission waiting on the user
	rowInteraction                // a general question waiting on the user
	rowNote                       // a faint note from the app
)

// row is one transcript entry. Rows are owned by the transcript and read on
// the UI thread.
type row struct {
	id          uint64
	kind        rowKind
	text        string
	files       []agent.File // rowUser: what went with the words
	stream      *strings.Builder
	tool        *toolRow
	approval    *agent.Approval
	interaction *interactionState
	loadFailed  bool  // rowNote: a read of history failed; a later read replaces it
	reveal      *pace // an answer of the last turn with words still to show
}

type interactionState struct {
	request    agent.Interaction
	answers    map[string][]string
	custom     map[string]*string
	value      string
	submitting bool
}

type toolRow struct {
	label   string
	running bool // the call hasn't finished: it runs, or waits for approval
	failed  bool // it ended in an error, or was refused
	kind    agent.ToolKind
	name    string // the backend's name, for ToolOther
	command string
	detail  []string
}

type textKey struct {
	message agent.MessageID
	ordinal int
}

// transcript is the open conversation's rows, built from stored messages and
// then from live events. It is pure state: no I/O, no UI.
type transcript struct {
	rows    []*row
	pacing  []*row // live text and finished answers still catching up
	nextID  uint64
	live    map[textKey]*row
	tools   map[string]*row       // calls by ID until the turn settles, finished ones too: a repeated event lands on its row
	started map[string]agent.Tool // what ToolStarted said of a call, by ID
	busy    bool
	// read is the readSum of the read the rows were built from, until
	// anything changes them; loaded tells that a read built them once.
	read   uint64
	loaded bool
	folded folding
}

// folding keeps the items built from the rows until their shape changes.
type folding struct {
	// Rows before start belong to settled turns. Their layout items end at prefix.
	start, prefix int
	boundary      *row
	dirty         bool
	rows          int
	busy          bool
	items         []item
}

func (t *transcript) reset() {
	*t = transcript{nextID: t.nextID, live: map[textKey]*row{}, tools: map[string]*row{}, started: map[string]agent.Tool{}}
}

func (t *transcript) add(r *row) *row {
	t.read = 0
	t.folded.dirty = true
	t.nextID++
	r.id = t.nextID
	t.rows = append(t.rows, r)
	return r
}

func (t *transcript) finishPacing() {
	for _, r := range t.pacing {
		r.reveal = nil
	}
	t.pacing = nil
}

func (t *transcript) addUser(text string, files []agent.File) {
	t.finishPacing()
	t.add(&row{kind: rowUser, text: text, files: files})
}

func (t *transcript) note(text string) { t.add(&row{kind: rowNote, text: text}) }

// lastUser is the index of the last user row, or -1.
func (t *transcript) lastUser() int {
	for i := len(t.rows) - 1; i >= 0; i-- {
		if t.rows[i].kind == rowUser {
			return i
		}
	}
	return -1
}

// dropLastTurn removes the last user row and everything after it.
func (t *transcript) dropLastTurn() {
	if i := t.lastUser(); i >= 0 {
		t.finishPacing()
		t.rows, t.read = t.rows[:i], 0
	}
}

// load replaces the rows with a stored conversation, which sum identifies.
func (t *transcript) load(messages []agent.Message, sum uint64) {
	t.reset()
	defer func() { t.read, t.loaded = sum, true }()
	for _, m := range messages {
		switch m.Role {
		case agent.RoleUser:
			if text := strings.TrimSpace(m.Text); text != "" || len(m.Files) > 0 {
				t.addUser(text, m.Files)
			}
		case agent.RoleAssistant:
			for _, part := range m.Parts {
				switch part.Kind {
				case agent.PartText:
					if text := strings.TrimSpace(part.Text); text != "" {
						t.add(&row{kind: rowText, text: text})
					}
				case agent.PartTool:
					if part.Tool != nil {
						running := part.Tool.Status == "running"
						r := t.add(&row{kind: rowTool, tool: newToolRow(*part.Tool, running)})
						// A call still running, as when the conversation opens
						// mid-turn, finishes through live events on this row;
						// a finished one the backend reports again stays one row.
						if part.Tool.ID != "" {
							t.tools[part.Tool.ID] = r
						}
					}
				case agent.PartReasoning, agent.PartOther:
				}
			}
		case agent.RoleOther:
		}
	}
}

// apply folds one event of this conversation into the rows.
func (t *transcript) apply(ev agent.Event) {
	t.read = 0
	switch ev.Kind {
	case agent.TextStarted:
		t.liveText(ev.Text.Message, ev.Text.Ordinal)
	case agent.TextDelta:
		r := t.liveText(ev.Text.Message, ev.Text.Ordinal)
		if r.stream == nil {
			r.stream = new(strings.Builder)
			r.stream.WriteString(r.text)
		}
		r.stream.WriteString(ev.Text.Delta)
		r.text = r.stream.String()
	case agent.TextEnded:
		r := t.liveText(ev.Text.Message, ev.Text.Ordinal)
		delete(t.live, textKey{ev.Text.Message, ev.Text.Ordinal})
		t.invalidateEarlier(r)
		t.folded.dirty = true
		r.kind, r.text, r.stream = rowText, ev.Text.Text, nil
	case agent.ToolStarted:
		t.started[ev.Tool.ID] = *ev.Tool
	case agent.ToolCalled:
		t.toolCall(*ev.Tool)
	case agent.ToolFinished:
		r := t.toolCall(*ev.Tool)
		done := t.known(*ev.Tool)
		done.Command = cmp.Or(done.Command, r.tool.command)
		if done.Kind == agent.ToolOther {
			done.Kind, done.Name = r.tool.kind, cmp.Or(done.Name, r.tool.name)
		}
		r.tool = newToolRow(done, false)
		t.invalidateEarlier(r)
		t.folded.dirty = true
		delete(t.started, ev.Tool.ID)
	case agent.ApprovalRequested:
		if ev.Approval.Settled {
			t.removeApproval(ev.Approval.ID)
			break
		}
		if !slices.ContainsFunc(t.rows, func(r *row) bool { return r.approval != nil && r.approval.ID == ev.Approval.ID }) {
			a := *ev.Approval
			t.add(&row{kind: rowApproval, approval: &a})
		}
	case agent.InteractionRequested:
		if ev.Interaction.Settled {
			t.rows = slices.DeleteFunc(t.rows, func(r *row) bool { return r.interaction != nil && r.interaction.request.ID == ev.Interaction.ID })
			break
		}
		if !slices.ContainsFunc(t.rows, func(r *row) bool { return r.interaction != nil && r.interaction.request.ID == ev.Interaction.ID }) {
			state := &interactionState{request: *ev.Interaction, value: ev.Interaction.Prefill, custom: map[string]*string{}}
			for _, q := range ev.Interaction.Questions {
				state.custom[q.Key] = new(string)
			}
			t.add(&row{kind: rowInteraction, interaction: state})
		}
	case agent.TurnStarted:
		t.busy = true
	case agent.TurnSucceeded:
		t.settle()
	case agent.TurnInterrupted:
		running := t.busy
		t.settle()
		if running {
			t.note("The turn was stopped.")
		}
	case agent.TurnFailed:
		t.settle()
		if ev.Error != "" {
			t.note("The agent stopped with an error: " + ev.Error)
		} else {
			t.note("The agent stopped with an error.")
		}
	case agent.ModelChanged, agent.SessionRenamed:
	}
}

func (t *transcript) liveText(message agent.MessageID, ordinal int) *row {
	key := textKey{message, ordinal}
	if r := t.live[key]; r != nil {
		return r
	}
	r := t.add(&row{kind: rowStream})
	t.live[key] = r
	t.pacing = append(t.pacing, r)
	return r
}

func (t *transcript) toolCall(tool agent.Tool) *row {
	if r := t.tools[tool.ID]; r != nil {
		return r
	}
	r := t.add(&row{kind: rowTool, tool: newToolRow(t.known(tool), true)})
	t.tools[tool.ID] = r
	return r
}

// settle ends the turn: answers still streaming stand as they are, and
// approvals it was waiting on no longer apply.
func (t *transcript) settle() {
	t.folded.dirty = true
	t.read = 0
	for _, r := range t.live {
		t.invalidateEarlier(r)
		r.kind, r.stream = rowText, nil
		if strings.TrimSpace(r.text) == "" {
			r.text = "(the answer was cut short)"
		}
	}
	t.rows = slices.DeleteFunc(t.rows, func(r *row) bool { return r.kind == rowApproval || r.kind == rowInteraction })
	// A call the turn never finished no longer runs.
	for _, r := range t.rows {
		if r.tool != nil && r.tool.running {
			r.tool.running = false
			r.tool.label = toolLabel(agent.Tool{Kind: r.tool.kind, Name: r.tool.name}, false)
			t.invalidateEarlier(r)
		}
	}
	clear(t.live)
	clear(t.tools)
	clear(t.started)
	t.busy = false
}

func (t *transcript) removeApproval(id agent.ApprovalID) {
	t.read = 0
	t.rows = slices.DeleteFunc(t.rows, func(r *row) bool { return r.approval != nil && r.approval.ID == id })
}

// streaming reports whether words are arriving right now.
func (t *transcript) streaming() bool {
	for _, r := range t.live {
		if strings.TrimSpace(r.text) != "" {
			return true
		}
	}
	return false
}

func (t *transcript) waitingApproval() bool {
	return slices.ContainsFunc(t.rows, func(r *row) bool { return r.kind == rowApproval || r.kind == rowInteraction })
}

// known fills what a later event of a call leaves out from its ToolStarted.
func (t *transcript) known(tool agent.Tool) agent.Tool {
	start := t.started[tool.ID]
	tool.Name = cmp.Or(tool.Name, start.Name)
	tool.Kind = cmp.Or(tool.Kind, start.Kind)
	return tool
}

// newToolRow labels a tool call and cuts its detail: the command, then the
// last lines of output, the exit status and a truncation mark.
func newToolRow(tool agent.Tool, running bool) *toolRow {
	r := &toolRow{label: toolLabel(tool, running), running: running, failed: !running && tool.Failed(),
		kind: tool.Kind, name: tool.Name, command: tool.Command}
	if tool.Command != "" {
		r.detail = append(r.detail, "$ "+tool.Command)
	}
	// The preview only needs the last six lines, even for multi-MiB logs.
	var tail [6]string
	start := len(tail)
	for i := len(tool.Output) - 1; i >= 0 && start > 0; i-- {
		piece := strings.TrimRight(tool.Output[i], "\n")
		for start > 0 {
			j := strings.LastIndexByte(piece, '\n')
			start--
			tail[start] = strings.Clone(piece[j+1:])
			if j < 0 {
				break
			}
			piece = piece[:j]
		}
	}
	r.detail = append(r.detail, tail[start:]...)
	if tool.Exit != 0 {
		r.detail = append(r.detail, fmt.Sprintf("exit %d", tool.Exit))
	}
	if tool.Truncated {
		r.detail = append(r.detail, "…")
	}
	return r
}

// toolLabel says what a call did, or does while it runs or waits for
// approval, from its kind; only an unknown kind needs the backend's name.
func toolLabel(tool agent.Tool, running bool) string {
	pick := func(done, doing string) string {
		if running {
			return doing
		}
		return done
	}
	switch tool.Kind {
	case agent.ToolShell:
		return pick("Ran command", "Running command")
	case agent.ToolRead:
		return pick("Read files", "Reading files")
	case agent.ToolSearch:
		return pick("Searched", "Searching")
	case agent.ToolEdit:
		return pick("Edited files", "Editing files")
	case agent.ToolFetch:
		return pick("Fetched from the web", "Fetching from the web")
	case agent.ToolOther:
	}
	return pick("Used ", "Using ") + cmp.Or(tool.Name, "tool")
}

// workFold is a finished turn's tool calls and the words between them,
// folded under one header, with the header's summary kept from the fold.
type workFold struct {
	rows   []*row
	label  string
	failed bool
}

// item is one entry of the list the page draws: a row, or the work of a
// finished turn folded under one header.
type item struct {
	row    *row
	work   *workFold // the turn's folded work
	answer bool      // row is the final answer of a finished turn
	// key identifies the item across frames; a fold takes its first row,
	// which is never a row of its own.
	key *row
}

func (t *transcript) invalidateEarlier(r *row) {
	if b := t.folded.boundary; b != nil && r.id < b.id {
		t.folded = folding{}
	}
}

// items folds each turn's work, from its first answer or tool call through
// its last tool call, under one entry, so the answer that follows stands
// alone as the answer. The turn in flight folds the same way, so a busy turn
// is one line and not a row per call; the Working… shimmer at the foot of the
// transcript says it is still going, and opening the fold shows the calls.
//
// Folding depends only on the rows' order, ids and kinds and on busy, so the
// items are built again only when those change; between changes, as while
// words stream into a row, a frame reuses them. Callers must not change the
// slice.
func (t *transcript) items() []item {
	f := &t.folded
	if !f.dirty && f.items != nil && f.busy == t.busy && f.rows == len(t.rows) {
		return f.items
	}
	// Deletion or rewind can shift the boundary. Rebuild if it moved.
	if f.start >= len(t.rows) || t.rows[f.start] != f.boundary || f.start == 0 {
		*f = folding{items: make([]item, 0, len(t.rows))}
	} else {
		clear(f.items[f.prefix:])
		f.items = f.items[:f.prefix]
	}
	t.foldInto(f)
	return f.items
}

func (t *transcript) foldInto(f *folding) {
	out := f.items
	first := len(out)
	for start := f.start; start < len(t.rows); {
		f.start, f.prefix, f.boundary = start, len(out), t.rows[start]
		end := start + 1
		for end < len(t.rows) && t.rows[end].kind != rowUser {
			end++
		}
		last := -1 // the turn's last tool call
		for i := end - 1; i >= start && last < 0; i-- {
			if t.rows[i].kind == rowTool {
				last = i
			}
		}
		settled := !t.busy || end < len(t.rows)
		fold := -1 // where the turn's fold stands in out
		for i := start; i < end; i++ {
			r := t.rows[i]
			if i > last || (r.kind != rowTool && r.kind != rowText) {
				out = append(out, item{row: r, answer: settled && r.kind == rowText})
				continue
			}
			if fold < 0 {
				fold = len(out)
				out = append(out, item{work: &workFold{}})
			}
			out[fold].work.rows = append(out[fold].work.rows, r)
		}
		start = end
	}
	for i := first; i < len(out); i++ {
		if w := out[i].work; w != nil {
			out[i].key = w.rows[0]
			w.label, w.failed = workSummary(w.rows)
		} else {
			out[i].key = out[i].row
		}
	}
	f.items, f.rows, f.busy, f.dirty = out, len(t.rows), t.busy, false
}

// workSummary heads a fold with what the turn changed or broke; a turn that
// only looked around is counted in steps. It also reports whether any call
// failed.
func workSummary(work []*row) (label string, anyFailed bool) {
	var edits, commands, failed, calls int
	for _, r := range work {
		if r.kind != rowTool {
			continue
		}
		calls++
		if r.tool.kind == agent.ToolEdit {
			edits++
		}
		if r.tool.kind == agent.ToolShell {
			commands++
		}
		if r.tool.failed {
			failed++
		}
	}
	var parts []string
	if edits > 0 {
		parts = append(parts, counted(edits, "edit"))
	}
	if commands > 0 {
		parts = append(parts, counted(commands, "command"))
	}
	if failed > 0 {
		parts = append(parts, counted(failed, "failure"))
	}
	if len(parts) == 0 {
		parts = append(parts, counted(calls, "step"))
	}
	return strings.Join(parts, " · "), failed > 0
}

func workLabel(work []*row) string {
	label, _ := workSummary(work)
	return label
}

// workFailed reports that one of the turn's calls ended in an error or was
// refused.
func workFailed(work []*row) bool {
	_, failed := workSummary(work)
	return failed
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
