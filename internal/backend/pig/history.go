package pig

import (
	"context"
	"slices"
	"strconv"
	"sync"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/dto"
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
		h = &history{c: c, projection: projection{epoch: uuid.NewString()}}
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
	messages []dto.Message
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
		page, err := c.conv.Entries(ctx, query, 512, cursor)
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
	partCount := 0
	for _, entry := range entries {
		for _, raw := range entry.Model {
			if msg, ok := raw.(ai.AssistantMessage); ok {
				partCount += len(msg.Content)
			}
		}
	}
	var parts []dto.Part
	if partCount > 0 {
		parts = make([]dto.Part, 0, partCount)
	}
	for _, entry := range entries {
		h.started = true
		h.last = entry.Id
		entryID := ""
		for _, raw := range entry.Model {
			switch msg := raw.(type) {
			case ai.UserMessage:
				if entryID == "" {
					entryID = strconv.FormatInt(int64(entry.Id), 10)
				}
				m := dto.Message{ID: entryID, Role: dto.RoleUser}
				attached := false
				if len(attachments) > 0 {
					if meta, ok := attachments[strconv.Itoa(h.users)]; ok {
						m.Text = meta.Text
						m.Files = slices.Clone(meta.Files)
						attached = true
					}
				}
				if !attached {
					switch content := msg.Content.(type) {
					case ai.UserText:
						m.Text = string(content)
					case ai.UserContentBlocks:
						for _, block := range content {
							switch b := block.(type) {
							case ai.TextContent:
								m.Text += b.Text
							case ai.ImageContent:
								m.Files = append(m.Files, dto.File{Name: "image", MIME: b.MimeType})
							}
						}
					}
				}
				h.users++
				if len(h.messages) == cap(h.messages) {
					grow := len(h.messages) + len(entries)
					if half := len(h.messages) + len(h.messages)/2; half > grow {
						grow = half
					}
					grown := make([]dto.Message, len(h.messages), grow)
					copy(grown, h.messages)
					h.messages = grown
				}
				h.messages = append(h.messages, m)
			case ai.AssistantMessage:
				if entryID == "" {
					entryID = strconv.FormatInt(int64(entry.Id), 10)
				}
				m := dto.Message{
					ID:    entryID,
					Role:  dto.RoleAssistant,
					Model: dto.ModelRef{Provider: msg.Provider, ID: msg.Model, Variant: msg.ProviderThinkingLevel},
				}
				u := msg.Usage
				m.Cost = u.Cost.Total
				h.cost += m.Cost
				m.Tokens = dto.Tokens{
					Input:      u.Input,
					Output:     u.Output,
					CacheRead:  u.CacheRead,
					CacheWrite: u.CacheWrite,
				}
				start := len(parts)
				for _, block := range msg.Content {
					switch b := block.(type) {
					case ai.TextContent:
						parts = append(parts, dto.Part{Kind: dto.PartText, Text: b.Text})
					case ai.ThinkingContent:
						parts = append(parts, dto.Part{Kind: dto.PartReasoning, Text: b.Thinking})
					case ai.ToolCall:
						t := &dto.Tool{
							ID:      b.ID,
							Name:    b.Name,
							Kind:    displayKind(b.Name),
							Command: toolCommand(b.Arguments),
							Status:  "running",
						}
						if h.tools == nil {
							h.tools = make(map[string]toolPosition)
						}
						h.tools[b.ID] = toolPosition{len(h.messages), len(parts) - start}
						parts = append(parts, dto.Part{Kind: dto.PartTool, Tool: t})
					}
				}
				if len(parts) > start {
					m.Parts = parts[start:len(parts):len(parts)]
				}
				if len(h.messages) == cap(h.messages) {
					grow := len(h.messages) + len(entries)
					if half := len(h.messages) + len(h.messages)/2; half > grow {
						grow = half
					}
					grown := make([]dto.Message, len(h.messages), grow)
					copy(grown, h.messages)
					h.messages = grown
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
