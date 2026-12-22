package daemon

import (
	"context"

	"wada-desktop-go/internal/contract/sessiondebug"
	"wada-desktop-go/internal/protocol"
)

func (p *Plugin) SearchMessages(ctx context.Context, query, workspace, session string, limit int) ([]sessiondebug.SearchHit, error) {
	cli, err := p.current()
	if err != nil {
		return nil, err
	}
	raw, err := cli.SearchMessages(ctx, protocol.SearchMessagesRequest{
		Query: query, Workspace: workspace, Session: session, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]sessiondebug.SearchHit, len(raw))
	for i, h := range raw {
		out[i] = sessiondebug.SearchHit(h)
	}
	return out, nil
}

func (p *Plugin) InspectSession(ctx context.Context, sessionID string) (sessiondebug.Inspection, error) {
	cli, err := p.current()
	if err != nil {
		return sessiondebug.Inspection{}, err
	}
	raw, err := cli.InspectSession(ctx, sessionID)
	if err != nil {
		return sessiondebug.Inspection{}, err
	}
	model := raw.Model.ID
	if raw.Model.Provider != "" {
		model = raw.Model.Provider + "/" + raw.Model.ID
	}
	out := sessiondebug.Inspection{
		Session:            raw.Session,
		Title:              raw.Title,
		Directory:          raw.Directory,
		Model:              model,
		Mode:               raw.Mode,
		Cost:               raw.Cost,
		SystemPrompt:       raw.SystemPrompt,
		SystemPromptTokens: raw.SystemPromptTokens,
		EstimatedTokens:    raw.EstimatedTokens,
		EntryCount:         raw.EntryCount,
		MessageCount:       raw.MessageCount,
		DirectTools:        raw.DirectTools,
		CallableTools:      raw.CallableTools,
		Scheduling:         raw.Scheduling,
		PendingApprovals:   len(raw.PendingApprovals),
		MetaJSON:           raw.MetaJSON,
	}
	for _, m := range raw.Messages {
		out.Messages = append(out.Messages, sessiondebug.InspectedMessage(m))
	}
	for _, t := range raw.Tasks {
		out.Tasks = append(out.Tasks, sessiondebug.InspectedTask(t))
	}
	for _, c := range raw.Config {
		out.Config = append(out.Config, sessiondebug.ConfigProvenance(c))
	}
	return out, nil
}
