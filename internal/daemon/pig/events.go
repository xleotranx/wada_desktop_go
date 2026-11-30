package pig

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableharness "github.com/MichaelKinsy/PiG/durable/harness"
	"wada-desktop-go/internal/protocol"
)

type translator struct {
	mu          sync.Mutex
	session     string
	message     string
	serial      int
	running     bool
	genAttempt  int
	emittedText map[int]string
	toolStatus  map[string]durableharness.ToolSlotStatus
	toolOutput  map[string]string
	toolCmd     map[string]string
}

type convObserver struct {
	engine *engine
	conv   *conversation
}

func (o *convObserver) Advance(_ context.Context, call durable.WatchCall[durableharness.ConversationView]) {
	if call.Error != nil {
		return
	}
	o.engine.onViewUpdate(o.conv, call.Value)
}

func (o *convObserver) End(_ durable.WatchEnd) {}

func (e *engine) attachObserver(ctx context.Context, c *conversation) error {
	obs, err := e.harness.ObserveConversation(ctx, c.convID, &convObserver{engine: e, conv: c}, nil)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.obs = obs
	c.mu.Unlock()
	return nil
}

func (e *engine) onViewUpdate(c *conversation, view durableharness.ConversationView) {
	liveObj, ok := view.Docs.Get("pi.live")
	if !ok {
		return
	}
	live, err := durable.DecodeDoc[durableharness.LiveState](liveObj)
	if err != nil || live == nil {
		return
	}

	t := &c.translator
	t.mu.Lock()
	defer t.mu.Unlock()
	events, ended := t.translate(live, view.Entries)
	for _, ev := range events {
		e.emit(ev)
	}
	if ended {
		// Update cached session timestamp/cost off the observer callback.
		e.spawn(func(ctx context.Context) {
			e.refreshConversationMeta(ctx, c)
		})
	}
}

// translate turns one live state of the conversation, and the entries of the
// view it came in, into the events it adds to those already sent; ended
// reports that it ends the turn. The caller holds t.mu.
func (t *translator) translate(live *durableharness.LiveState, entries []durable.EntryRecord) (events []protocol.Event, ended bool) {
	if t.emittedText == nil {
		t.emittedText = map[int]string{}
	}
	if t.toolStatus == nil {
		t.toolStatus = map[string]durableharness.ToolSlotStatus{}
	}
	if t.toolOutput == nil {
		t.toolOutput = map[string]string{}
	}
	if t.toolCmd == nil {
		t.toolCmd = map[string]string{}
	}

	emit := func(ev protocol.Event) { ev.Session = t.session; events = append(events, ev) }
	emitText := func(kind protocol.EventKind, index int, delta, full string) {
		emit(protocol.Event{
			Kind: kind,
			Text: &protocol.TextEvent{Message: t.message, Ordinal: index, Delta: delta, Text: full},
		})
	}
	// flushText ends the streamed text blocks. When the generation was
	// committed, final is its message: the live message is a throttled
	// partial, so the text it never showed is sent before the block ends.
	flushText := func(final []ai.AssistantContentBlock) {
		for idx, full := range t.emittedText {
			if idx < len(final) {
				if b, ok := final[idx].(ai.TextContent); ok && full != "" && len(b.Text) > len(full) && strings.HasPrefix(b.Text, full) {
					emitText(protocol.EventTextDelta, idx, b.Text[len(full):], "")
					full = b.Text
				}
			}
			emitText(protocol.EventTextEnded, idx, "", full)
		}
		clear(t.emittedText)
	}

	// Turn start.
	if !t.running && live.Run != nil {
		t.running = true
		t.genAttempt = 0
		clear(t.emittedText)
		clear(t.toolStatus)
		clear(t.toolOutput)
		clear(t.toolCmd)
		emit(protocol.Event{Kind: protocol.EventTurnStarted})
	}

	// Live generation streaming.
	if live.Generation != nil && live.Generation.Message != nil {
		if t.genAttempt != live.Generation.Attempt || t.message == "" {
			if len(t.emittedText) > 0 {
				flushText(nil)
			}
			t.genAttempt = live.Generation.Attempt
			t.serial++
			t.message = fmt.Sprintf("%s/live-%d", t.session, t.serial)
		}
		for idx, block := range live.Generation.Message.Content {
			switch b := block.(type) {
			case ai.TextContent:
				prev, started := t.emittedText[idx]
				if !started {
					emitText(protocol.EventTextStarted, idx, "", "")
					if b.Text != "" {
						emitText(protocol.EventTextDelta, idx, b.Text, "")
					}
					t.emittedText[idx] = b.Text
				} else if len(b.Text) > len(prev) && strings.HasPrefix(b.Text, prev) {
					emitText(protocol.EventTextDelta, idx, b.Text[len(prev):], "")
					t.emittedText[idx] = b.Text
				} else if b.Text != prev {
					emitText(protocol.EventTextDelta, idx, b.Text, "")
					t.emittedText[idx] = b.Text
				}
			}
		}
	} else if len(t.emittedText) > 0 {
		flushText(lastAssistant(entries))
	}

	// Tool round slots.
	for _, slot := range live.Tools {
		prevStatus, seen := t.toolStatus[slot.CallId]
		if !seen {
			// The slot has no arguments; the committed call that started
			// the round has them.
			cmd := callCommand(lastAssistant(entries), slot.CallId)
			t.toolCmd[slot.CallId] = cmd
			emit(protocol.Event{
				Kind: protocol.EventToolStarted,
				Tool: &protocol.Tool{ID: slot.CallId, Name: slot.Name, Kind: displayKind(slot.Name), Command: cmd},
			})
			emit(protocol.Event{
				Kind: protocol.EventToolCalled,
				Tool: &protocol.Tool{ID: slot.CallId, Name: slot.Name, Kind: displayKind(slot.Name), Command: cmd},
			})
		}
		if slot.Output != nil {
			t.toolOutput[slot.CallId] = *slot.Output
		}
		if slot.Status == durableharness.ToolSlotDone && prevStatus != durableharness.ToolSlotDone {
			// The live output is throttled and bounded, so it can miss the
			// call's last lines: the committed result is the whole of it.
			var output []string
			status := "completed"
			if slot.Entry != nil {
				for _, entry := range entries {
					if entry.Id == *slot.Entry {
						for _, m := range entry.Model {
							if tr, ok := m.(ai.ToolResultMessage); ok {
								if tr.IsError {
									status = "error"
								}
								for _, blk := range tr.Content {
									if txt, ok := blk.(ai.TextContent); ok {
										output = append(output, shownOutput(txt.Text))
									}
								}
							}
						}
						break
					}
				}
			}
			if out := t.toolOutput[slot.CallId]; len(output) == 0 && out != "" {
				output = []string{out}
			}
			emit(protocol.Event{
				Kind: protocol.EventToolFinished,
				Tool: &protocol.Tool{ID: slot.CallId, Name: slot.Name, Kind: displayKind(slot.Name), Command: t.toolCmd[slot.CallId], Status: status, Output: output},
			})
		}
		t.toolStatus[slot.CallId] = slot.Status
	}

	// Turn end.
	if t.running && live.Run == nil {
		if len(t.emittedText) > 0 {
			flushText(lastAssistant(entries))
		}
		t.running = false
		t.genAttempt = 0
		clear(t.toolStatus)
		clear(t.toolOutput)
		clear(t.toolCmd)

		kind := protocol.EventTurnSucceeded
		errMsg := ""
		if live.RunFailure != nil {
			// Aborted is a stop the user asked for; interrupted is PiG's
			// word for a run the host's crashes cut off, a failure.
			if live.RunFailure.Reason == durableharness.RunAborted {
				kind = protocol.EventTurnInterrupted
			} else {
				kind = protocol.EventTurnFailed
				if live.RunFailure.Detail != nil && *live.RunFailure.Detail != "" {
					errMsg = *live.RunFailure.Detail
				} else {
					errMsg = string(live.RunFailure.Reason)
				}
			}
		}
		emit(protocol.Event{Kind: kind, Error: errMsg})
		ended = true
	}
	return events, ended
}

// lastAssistant is the content of the newest assistant message in entries.
func lastAssistant(entries []durable.EntryRecord) []ai.AssistantContentBlock {
	for i := len(entries) - 1; i >= 0; i-- {
		model := entries[i].Model
		for j := len(model) - 1; j >= 0; j-- {
			if m, ok := model[j].(ai.AssistantMessage); ok {
				return m.Content
			}
		}
	}
	return nil
}

// callCommand is the command of the call id among an assistant message's
// content, or "" when it isn't there.
func callCommand(content []ai.AssistantContentBlock, id string) string {
	for _, block := range content {
		if c, ok := block.(ai.ToolCall); ok && c.ID == id {
			return toolCommand(c.Arguments)
		}
	}
	return ""
}

func (e *engine) refreshConversationMeta(ctx context.Context, c *conversation) {
	entries, err := e.allEntries(ctx, c)
	if err != nil {
		return
	}
	var cost float64
	hasMessages := false
	for _, entry := range entries {
		for _, m := range entry.Model {
			switch msg := m.(type) {
			case ai.UserMessage:
				hasMessages = true
			case ai.AssistantMessage:
				cost += msg.Usage.Cost.Total
			}
		}
	}
	c.mu.Lock()
	c.rec.Session.Updated = time.Now().UnixMilli()
	c.rec.Session.Cost = cost
	c.rec.HasMessages = hasMessages
	rec := cloneRecord(c.rec)
	c.mu.Unlock()
	_ = e.saveMeta(ctx, c, rec)
}

func (e *engine) allEntries(ctx context.Context, c *conversation) ([]durable.EntryRecord, error) {
	var all []durable.EntryRecord
	var cursor durable.Cursor
	order := durable.ScanAscending
	for {
		page, err := c.conv.Entries(ctx, durable.EntryQuery{Order: &order}, 256, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	return all, nil
}

func (e *engine) storedMessages(ctx context.Context, c *conversation) ([]protocol.Message, error) {
	entries, err := e.allEntries(ctx, c)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	attachments := cloneRecord(c.rec).Attachments
	c.mu.Unlock()

	var out []protocol.Message
	user := 0
	tools := map[string]*protocol.Tool{}
	for _, entry := range entries {
		entryID := strconv.FormatInt(int64(entry.Id), 10)
		for _, raw := range entry.Model {
			switch msg := raw.(type) {
			case ai.UserMessage:
				m := protocol.Message{ID: entryID, Role: protocol.RoleUser}
				data, _ := json.Marshal(msg.Content)
				var plain string
				if json.Unmarshal(data, &plain) == nil {
					m.Text = plain
				} else {
					var blocks []struct{ Type, Text, MimeType string }
					_ = json.Unmarshal(data, &blocks)
					for _, b := range blocks {
						switch b.Type {
						case "text":
							m.Text += b.Text
						case "image":
							m.Files = append(m.Files, protocol.File{Name: "image", MIME: b.MimeType})
						}
					}
				}
				if meta, ok := attachments[strconv.Itoa(user)]; ok {
					m.Text = meta.Text
					m.Files = append([]protocol.File(nil), meta.Files...)
				}
				user++
				out = append(out, m)
			case ai.AssistantMessage:
				m := protocol.Message{
					ID:    entryID,
					Role:  protocol.RoleAssistant,
					Model: protocol.ModelRef{Provider: msg.Provider, ID: msg.Model, Variant: msg.ProviderThinkingLevel},
				}
				u := msg.Usage
				m.Cost = u.Cost.Total
				m.Tokens = protocol.Tokens{
					Input:      u.Input,
					Output:     u.Output,
					CacheRead:  u.CacheRead,
					CacheWrite: u.CacheWrite,
				}
				for _, block := range msg.Content {
					switch b := block.(type) {
					case ai.TextContent:
						m.Parts = append(m.Parts, protocol.Part{Kind: protocol.PartText, Text: b.Text})
					case ai.ThinkingContent:
						m.Parts = append(m.Parts, protocol.Part{Kind: protocol.PartReasoning, Text: b.Thinking})
					case ai.ToolCall:
						t := &protocol.Tool{
							ID:      b.ID,
							Name:    b.Name,
							Kind:    displayKind(b.Name),
							Command: toolCommand(b.Arguments),
							Status:  "running",
						}
						tools[b.ID] = t
						m.Parts = append(m.Parts, protocol.Part{Kind: protocol.PartTool, Tool: t})
					}
				}
				out = append(out, m)
			case ai.ToolResultMessage:
				if t := tools[msg.ToolCallID]; t != nil {
					t.Status = "completed"
					if msg.IsError {
						t.Status = "error"
					}
					for _, block := range msg.Content {
						if b, ok := block.(ai.TextContent); ok {
							t.Output = append(t.Output, shownOutput(b.Text))
						}
					}
				}
			}
		}
	}
	return out, nil
}

func commandOf(args json.RawMessage) string {
	var v struct {
		Command string `json:"command"`
		Action  string `json:"action"`
		Input   struct {
			Path string `json:"path"`
		} `json:"input"`
	}
	_ = json.Unmarshal(args, &v)
	if v.Command != "" {
		return v.Command
	}
	if v.Input.Path != "" {
		return v.Action + " " + v.Input.Path
	}
	return v.Action
}

func modelRef(m *ai.Model) protocol.ModelRef {
	if m == nil {
		return protocol.ModelRef{}
	}
	return protocol.ModelRef{Provider: m.ProviderMeta.ProviderID, ID: m.ID}
}

func normalizeModel(m *ai.Model) protocol.Model {
	out := protocol.Model{
		Ref:     modelRef(m),
		Name:    m.DisplayName,
		Context: m.Capabilities.ContextWindow,
		Free:    m.Capabilities.InputCostPer1M == 0 && m.Capabilities.OutputCostPer1M == 0,
	}
	for _, level := range ai.GetSupportedThinkingLevels(m) {
		out.Variants = append(out.Variants, string(level))
	}
	return out
}

func actionKey(name string, args json.RawMessage) string {
	return name + " " + strings.TrimSpace(string(args))
}

func toolCommand(args ai.JsonObject) string { data, _ := json.Marshal(args); return commandOf(data) }

// shownOutput unwraps the diagnostics PiG appends to a tool result for the
// model, "<harness>\n[severity] message…\n</harness>", to their lines.
func shownOutput(text string) string {
	body, found := strings.CutSuffix(text, "\n</harness>")
	if !found {
		return text
	}
	i := strings.LastIndex(body, "<harness>\n")
	if i < 0 || i > 0 && body[i-1] != '\n' {
		return text
	}
	return body[:i] + body[i+len("<harness>\n"):]
}
