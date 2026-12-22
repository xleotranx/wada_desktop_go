package pig

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"wada-desktop-go/internal/protocol"
)

// InspectSession returns a read-only diagnostic snapshot of a PiG session:
// assembled context messages, per-message token estimates, active tools,
// access mode/policy, provider usage, live durable tasks, and pending approvals.
func (r *Runtime) InspectSession(ctx context.Context, id string) (protocol.SessionInspection, error) {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return protocol.SessionInspection{}, err
	}

	c.mu.Lock()
	rec := cloneRecord(c.rec)
	c.mu.Unlock()

	agentSnap, _ := c.conv.Agent(ctx)
	ctxView, err := c.conv.Context(ctx, nil)
	if err != nil {
		return protocol.SessionInspection{}, err
	}
	insp, err := e.harness.Inspect(ctx)
	if err != nil {
		return protocol.SessionInspection{}, err
	}
	pending, _, _ := readBlob[approvalsState](ctx, e.harness, approvalsDoc)

	out := protocol.SessionInspection{
		Session:      rec.Session.ID,
		Title:        rec.Session.Title,
		Directory:    rec.Session.Directory,
		Model:        rec.Session.Model,
		Mode:         rec.Mode,
		Policy:       rec.Policy,
		Cost:         rec.Session.Cost,
		EntryCount:   len(ctxView.Entries),
		MessageCount: len(ctxView.Messages),
		Scheduling:   insp.Scheduling,
	}

	var promptParts []string
	var totalEst int
	for i, msg := range ctxView.Messages {
		role, text := inspectMessageText(msg)
		est := estimateTokens(text)
		totalEst += est
		if i == 0 && role == "system" && text != "" {
			promptParts = append(promptParts, text)
		}
		preview := text
		if len(preview) > 200 {
			preview = preview[:200] + "…"
		}
		out.Messages = append(out.Messages, protocol.InspectedMessage{
			Index:           i,
			Role:            role,
			EstimatedTokens: est,
			Chars:           len(text),
			Preview:         preview,
		})
	}
	if len(promptParts) > 0 {
		out.SystemPrompt = strings.Join(promptParts, "\n\n")
	} else {
		out.SystemPrompt = e.instructionsFor(ctx, rec.Session.ID, rec.Session.Directory)
	}
	out.SystemPromptTokens = estimateTokens(out.SystemPrompt)
	out.EstimatedTokens = totalEst

	for _, t := range agentSnap.Tools {
		out.DirectTools = append(out.DirectTools, t.Name)
	}
	for _, t := range agentSnap.Callable {
		out.CallableTools = append(out.CallableTools, t.Name)
	}
	for _, task := range insp.Tasks {
		out.Tasks = append(out.Tasks, protocol.InspectedTask{
			ID:     fmt.Sprint(task.Record.Id),
			Kind:   task.Record.Kind,
			Status: string(task.State.Kind),
		})
	}
	for _, pa := range pending.Pending {
		if pa.Session == rec.Session.ID {
			out.PendingApprovals = append(out.PendingApprovals, pa.Approval)
		}
	}
	for k, att := range rec.Attachments {
		files := make([]protocol.File, len(att.Files))
		for i, f := range att.Files {
			f.Data = nil
			files[i] = f
		}
		att.Files = files
		rec.Attachments[k] = att
	}
	if rawMeta, err := json.MarshalIndent(rec, "", "  "); err == nil {
		out.MetaJSON = string(rawMeta)
	}
	return out, nil
}

func (e *engine) instructionsFor(ctx context.Context, sid, dir string) string {
	base := e.instructions
	if base == "" {
		base = "You are Wada, a focused software engineering assistant. Read the codebase before editing and verify your changes."
	}
	if e.configResolver != nil {
		if eff, err := e.configResolver(ctx, sid, dir); err == nil && eff.Instructions != "" {
			return base + "\n\n" + eff.Instructions
		}
	}
	return base
}

func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 3) / 4
}

func inspectMessageText(m ai.Message) (role, text string) {
	switch msg := m.(type) {
	case ai.UserMessage:
		var b strings.Builder
		switch content := msg.Content.(type) {
		case ai.UserText:
			b.WriteString(string(content))
		case ai.UserContentBlocks:
			for _, block := range content {
				if t, ok := block.(ai.TextContent); ok {
					b.WriteString(t.Text)
				}
			}
		}
		return "user", b.String()
	case ai.AssistantMessage:
		var b strings.Builder
		for _, c := range msg.Content {
			switch blk := c.(type) {
			case ai.TextContent:
				b.WriteString(blk.Text)
			case ai.ToolCall:
				fmt.Fprintf(&b, "[tool_call:%s] ", blk.Name)
			}
		}
		return "assistant", b.String()
	case ai.ToolResultMessage:
		var b strings.Builder
		for _, c := range msg.Content {
			if t, ok := c.(ai.TextContent); ok {
				b.WriteString(t.Text)
			}
		}
		return "tool:" + msg.ToolName, b.String()
	default:
		return "other", ""
	}
}

// SearchableEntries extracts plain text entries from a PiG conversation for
// indexing into search.sqlite.
func (r *Runtime) SearchableEntries(ctx context.Context, id string) ([]protocol.SearchEntry, error) {
	_, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	title := c.rec.Session.Title
	dir := c.rec.Session.Directory
	c.mu.Unlock()

	var out []protocol.SearchEntry
	var cursor durable.Cursor
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		page, err := c.conv.Entries(ctx, durable.EntryQuery{}, 100, cursor)
		if err != nil {
			return nil, err
		}
		for _, entry := range page.Items {
			for _, m := range entry.Model {
				role, body := inspectMessageText(m)
				if (role == "user" || role == "assistant") && strings.TrimSpace(body) != "" {
					out = append(out, protocol.SearchEntry{
						SessionID: id,
						Directory: dir,
						Title:     title,
						EntryID:   fmt.Sprint(entry.Id),
						Role:      role,
						Body:      body,
					})
				}
			}
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	return out, nil
}
