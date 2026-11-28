package pig

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableharness "github.com/MichaelKinsy/PiG/durable/harness"
	sqlitenode "github.com/MichaelKinsy/PiG/durable/storage/sqlite/node"
	"wada-desktop-go/internal/protocol"
)

// SeedToolCall describes a synthetic assistant tool call for scripts/seed.py.
type SeedToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// SeedMessage describes one transcript message for scripts/seed.py.
type SeedMessage struct {
	Role        string         `json:"role"` // "user", "assistant", "toolResult"
	Text        string         `json:"text,omitempty"`
	Thinking    string         `json:"thinking,omitempty"`
	ImageMIME   string         `json:"imageMime,omitempty"`
	ImageData   string         `json:"imageData,omitempty"` // base64
	ToolCalls   []SeedToolCall `json:"toolCalls,omitempty"`
	ToolCallID  string         `json:"toolCallId,omitempty"`
	ToolName    string         `json:"toolName,omitempty"`
	ToolOutput  string         `json:"toolOutput,omitempty"`
	IsError     bool           `json:"isError,omitempty"`
	Provider    string         `json:"provider,omitempty"`
	Model       string         `json:"model,omitempty"`
	Input       int            `json:"input,omitempty"`
	Output      int            `json:"output,omitempty"`
	CacheRead   int            `json:"cacheRead,omitempty"`
	CacheWrite  int            `json:"cacheWrite,omitempty"`
	Cost        float64        `json:"cost,omitempty"`
	TimestampMs int64          `json:"timestampMs,omitempty"`
}

// SeedAttachment stores user-prompt attachment metadata for scripts/seed.py.
type SeedAttachment struct {
	Text  string          `json:"text"`
	Files []protocol.File `json:"files,omitempty"`
}

// SeedConversation describes a synthetic conversation to write into pig/durable.sqlite.
type SeedConversation struct {
	ID          string                    `json:"id"`
	Title       string                    `json:"title"`
	Directory   string                    `json:"directory"`
	UpdatedMs   int64                     `json:"updatedMs"`
	Provider    string                    `json:"provider"`
	Model       string                    `json:"model"`
	Mode        string                    `json:"mode"`
	Attachments map[string]SeedAttachment `json:"attachments,omitempty"`
	Messages    []SeedMessage             `json:"messages"`
}

// Seed populates root/durable.sqlite with synthetic conversations for demos and benchmarks.
func Seed(ctx context.Context, root string, convs []SeedConversation) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absRoot, 0o700); err != nil {
		return err
	}
	store, err := sqlitenode.OpenNodeSqliteStorage(filepath.Join(absRoot, "durable.sqlite"), sqlitenode.NodeSqliteStorageOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close(context.Background()) }()

	h, err := durableharness.OpenHarness(ctx, store, durableharness.HarnessOptions{
		Models:   ai.CreateModels(),
		Registry: durableharness.CreateRegistry(),
	})
	if err != nil {
		return err
	}
	defer func() { _ = h.Close(context.Background()) }()

	rootConv, err := h.Root(ctx, nil)
	if err != nil {
		return err
	}

	idx := indexState{Sessions: make(map[string]durable.ConversationId, len(convs))}
	for _, sc := range convs {
		mode := sc.Mode
		if mode == "" {
			mode = modeAsk
		}
		var totalCost float64
		for _, m := range sc.Messages {
			totalCost += m.Cost
		}
		atts := make(map[string]attachment, len(sc.Attachments))
		for k, v := range sc.Attachments {
			atts[k] = attachment(v)
		}
		rec := record{
			Session: protocol.Session{
				ID:        sc.ID,
				Title:     sc.Title,
				Directory: sc.Directory,
				Model:     protocol.ModelRef{Provider: sc.Provider, ID: sc.Model},
				Cost:      totalCost,
				Updated:   sc.UpdatedMs,
			},
			HasMessages: len(sc.Messages) > 0,
			Mode:        mode,
			Attachments: atts,
			Allowed:     map[string]bool{},
		}
		agentChange := &durableharness.AgentChange{
			Cwd: durableharness.SetTo(sc.Directory),
		}
		if sc.Provider != "" && sc.Model != "" {
			agentChange.Model = durableharness.SetTo(durable.ModelRef{Provider: sc.Provider, ModelId: sc.Model})
		}

		conv, err := h.CreateConversation(ctx, durableharness.ConversationCreateOptions{
			Agent: agentChange,
			Init: func(tx durable.Tx, cid durable.ConversationId) error {
				if err := writeBlob(tx, metaDoc, rec, cid); err != nil {
					return err
				}
				for _, m := range sc.Messages {
					msg := toAIMessage(m)
					if msg == nil {
						continue
					}
					if _, err := tx.AppendEntry(cid, durable.EntryDraft{
						Kind:  "message",
						Model: []ai.Message{msg},
					}); err != nil {
						return err
					}
				}
				return nil
			},
		})
		if err != nil {
			return err
		}
		idx.Sessions[sc.ID] = conv.Id()
	}

	_, err = rootConv.Commit(ctx, func(tx durable.Tx) (any, error) {
		draft, err := durable.TxDoc[blobState](tx, indexDoc)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(idx)
		if err != nil {
			return nil, err
		}
		return nil, draft.Set("json", string(data))
	})
	return err
}

func toAIMessage(m SeedMessage) ai.Message {
	switch m.Role {
	case "user":
		if m.ImageData != "" {
			return ai.UserMessage{
				Content: ai.UserContentBlocks{
					ai.TextContent{Text: m.Text},
					ai.ImageContent{Data: m.ImageData, MimeType: m.ImageMIME},
				},
				Timestamp: m.TimestampMs,
			}
		}
		return ai.UserMessage{Content: ai.UserText(m.Text), Timestamp: m.TimestampMs}
	case "assistant":
		var blocks []ai.AssistantContentBlock
		if m.Thinking != "" {
			blocks = append(blocks, ai.ThinkingContent{Thinking: m.Thinking})
		}
		for _, tc := range m.ToolCalls {
			blocks = append(blocks, ai.ToolCall{
				ID:        tc.ID,
				Name:      tc.Name,
				Arguments: tc.Arguments,
			})
		}
		if m.Text != "" {
			blocks = append(blocks, ai.TextContent{Text: m.Text})
		}
		return ai.AssistantMessage{
			Content:   blocks,
			Provider:  m.Provider,
			Model:     m.Model,
			Timestamp: m.TimestampMs,
			Usage: ai.Usage{
				Input:      m.Input,
				Output:     m.Output,
				CacheRead:  m.CacheRead,
				CacheWrite: m.CacheWrite,
				Cost:       ai.UsageCost{Total: m.Cost},
			},
		}
	case "toolResult":
		return ai.ToolResultMessage{
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: m.ToolOutput}},
			IsError:    m.IsError,
			Timestamp:  m.TimestampMs,
		}
	default:
		return nil
	}
}
