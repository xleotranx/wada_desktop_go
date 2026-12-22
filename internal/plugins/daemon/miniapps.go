package daemon

import (
	"context"
	"encoding/json"

	"github.com/xleotranx/wada-kit/kernel"
	"wada-desktop-go/internal/contract/miniapps"
	"wada-desktop-go/internal/protocol"
)

func fromProtoMiniApp(a protocol.MiniApp) miniapps.App {
	return miniapps.App{
		ID:        a.ID,
		Workspace: a.Workspace,
		Session:   a.Session,
		Title:     a.Title,
		Source:    a.Source,
		State:     a.State,
		Revision:  a.Revision,
		UpdatedAt: a.UpdatedAt,
		Archived:  a.Archived,
	}
}

func (p *Plugin) emitAppUpdated(a protocol.MiniApp) {
	kernel.Emit(p.ctx, miniapps.Updated, fromProtoMiniApp(a))
}

func (p *Plugin) emitAppOpen(a protocol.MiniApp) {
	kernel.Emit(p.ctx, miniapps.OpenRequested, fromProtoMiniApp(a))
}

func (p *Plugin) ListMiniApps(ctx context.Context, workspace string) ([]miniapps.App, error) {
	cli, err := p.current()
	if err != nil {
		return nil, err
	}
	raw, err := cli.ListMiniApps(ctx, workspace)
	if err != nil {
		return nil, err
	}
	out := make([]miniapps.App, len(raw))
	for i, a := range raw {
		out[i] = fromProtoMiniApp(a)
	}
	return out, nil
}

func (p *Plugin) GetMiniApp(ctx context.Context, id string) (miniapps.App, error) {
	cli, err := p.current()
	if err != nil {
		return miniapps.App{}, err
	}
	a, err := cli.GetMiniApp(ctx, id)
	if err != nil {
		return miniapps.App{}, err
	}
	return fromProtoMiniApp(a), nil
}

func (p *Plugin) UpsertMiniApp(ctx context.Context, id, workspace, session, title, source, patch string, open bool) (miniapps.UpsertResult, error) {
	cli, err := p.current()
	if err != nil {
		return miniapps.UpsertResult{}, err
	}
	resp, err := cli.UpsertMiniApp(ctx, protocol.AppUpsertRequest{
		ID: id, Workspace: workspace, Session: session, Title: title, Source: source, Patch: patch, Open: open,
	})
	if err != nil {
		return miniapps.UpsertResult{}, err
	}
	out := miniapps.UpsertResult{Problems: resp.Problems}
	if resp.App != nil {
		app := fromProtoMiniApp(*resp.App)
		out.App = &app
	}
	return out, nil
}

func (p *Plugin) SetMiniAppState(ctx context.Context, id string, state json.RawMessage) (miniapps.App, error) {
	cli, err := p.current()
	if err != nil {
		return miniapps.App{}, err
	}
	a, err := cli.SetMiniAppState(ctx, id, state)
	if err != nil {
		return miniapps.App{}, err
	}
	return fromProtoMiniApp(a), nil
}

func (p *Plugin) DeleteMiniApp(ctx context.Context, id string) error {
	cli, err := p.current()
	if err != nil {
		return err
	}
	return cli.DeleteMiniApp(ctx, id)
}

func (p *Plugin) QueryMiniApp(ctx context.Context, workspace, tool string, args json.RawMessage) (json.RawMessage, error) {
	cli, err := p.current()
	if err != nil {
		return nil, err
	}
	resp, err := cli.QueryMiniApp(ctx, protocol.AppQueryRequest{Workspace: workspace, Tool: tool, Args: args})
	if err != nil {
		return nil, err
	}
	return resp.Result, nil
}
