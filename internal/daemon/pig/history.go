package pig

import (
	"context"
	"slices"
	"strconv"
	"sync"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"github.com/google/uuid"
	"wada-desktop-go/internal/protocol"
)

// The durable log is authoritative. Keep only recent projections and never
// hold the cache lock during I/O. An evicted reader may finish independently.
type historyCache struct {
	mu     sync.Mutex
	recent []*history
}

func (cache *historyCache) get(c *conversation) *history {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	var h *history
	if i := slices.IndexFunc(cache.recent, func(h *history) bool { return h.c == c }); i >= 0 {
		h = cache.recent[i]
		if i == 0 {
			return h
		}
		cache.recent = slices.Delete(cache.recent, i, i+1)
	} else {
		h = &history{c: c, projection: projection{epoch: uuid.NewString()}, tools: make(map[string]toolPosition)}
		if len(cache.recent) == 8 {
			cache.recent = slices.Delete(cache.recent, 7, 8)
		}
	}
	cache.recent = slices.Insert(cache.recent, 0, h)
	return h
}

func (cache *historyCache) forget(c *conversation) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.recent = slices.DeleteFunc(cache.recent, func(h *history) bool { return h.c == c })
}

type history struct {
	mu sync.Mutex
	c  *conversation
	projection
	last    durable.EntryId
	started bool
	tools   map[string]toolPosition
}

type projection struct {
	epoch    string
	messages []protocol.Message
	users    int
	cost     float64
}

type toolPosition struct{ message, part int }

func (e *engine) snapshot(ctx context.Context, c *conversation) (projection, error) {
	h := e.history.get(c)
	h.mu.Lock()
	defer h.mu.Unlock()
	query := durable.EntryQuery{Order: new(durable.ScanAscending)}
	if h.started {
		query.MinEntryId = new(h.last + 1)
	}
	var cursor durable.Cursor
	for {
		if err := ctx.Err(); err != nil {
			return projection{}, err
		}
		page, err := c.conv.Entries(ctx, query, 256, cursor)
		if err != nil {
			return projection{}, err
		}
		if len(page.Items) > 0 {
			c.mu.Lock()
			h.extend(page.Items, c.rec.Attachments)
			c.mu.Unlock()
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	result := h.projection
	result.messages = slices.Clip(result.messages)
	return result, nil
}

// An epoch identifies an immutable prefix. Only appends keep the epoch.
func (h *history) extend(entries []durable.EntryRecord, attachments map[string]attachment) {
	published := len(h.messages)
	copied := false
	for _, entry := range entries {
		h.started = true
		h.last = entry.Id
		entryID := strconv.FormatInt(int64(entry.Id), 10)
		for _, raw := range entry.Model {
			switch msg := raw.(type) {
			case ai.UserMessage:
				m := protocol.Message{ID: entryID, Role: protocol.RoleUser}
				if meta, ok := attachments[strconv.Itoa(h.users)]; ok {
					m.Text = meta.Text
					m.Files = slices.Clone(meta.Files)
				} else {
					switch content := msg.Content.(type) {
					case ai.UserText:
						m.Text = string(content)
					case ai.UserContentBlocks:
						for _, block := range content {
							switch b := block.(type) {
							case ai.TextContent:
								m.Text += b.Text
							case ai.ImageContent:
								m.Files = append(m.Files, protocol.File{Name: "image", MIME: b.MimeType})
							}
						}
					}
				}
				h.users++
				h.messages = append(h.messages, m)
			case ai.AssistantMessage:
				m := protocol.Message{
					ID:    entryID,
					Role:  protocol.RoleAssistant,
					Model: protocol.ModelRef{Provider: msg.Provider, ID: msg.Model, Variant: msg.ProviderThinkingLevel},
				}
				u := msg.Usage
				m.Cost = u.Cost.Total
				h.cost += m.Cost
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
						h.tools[b.ID] = toolPosition{len(h.messages), len(m.Parts)}
						m.Parts = append(m.Parts, protocol.Part{Kind: protocol.PartTool, Tool: t})
					}
				}
				h.messages = append(h.messages, m)
			case ai.ToolResultMessage:
				if pos, ok := h.tools[msg.ToolCallID]; ok {
					if pos.message < published {
						// Replace the old tool without touching outstanding readers.
						if !copied {
							h.messages = slices.Clone(h.messages)
							h.epoch = uuid.NewString()
							copied = true
						}
						m := &h.messages[pos.message]
						m.Parts = slices.Clone(m.Parts)
						tool := *m.Parts[pos.part].Tool
						tool.Output = slices.Clone(tool.Output)
						m.Parts[pos.part].Tool = &tool
					}
					t := h.messages[pos.message].Parts[pos.part].Tool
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
}
