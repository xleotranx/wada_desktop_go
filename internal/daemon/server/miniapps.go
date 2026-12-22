package server

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"wada-desktop-go/internal/daemon/miniapps"
	"wada-desktop-go/internal/protocol"
)

func (s *Server) handleMiniApps(ctx context.Context, method string, payload json.RawMessage) (any, *protocol.RPCError, bool) {
	switch method {
	case protocol.MethodAppsList:
		var req protocol.AppListRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		if req.Workspace == "" {
			return []protocol.MiniApp{}, nil, true
		}
		apps, err := s.store.ListMiniApps(ctx, req.Workspace)
		if err != nil {
			return nil, backendErr(err), true
		}
		return apps, nil, true

	case protocol.MethodAppGet:
		var req protocol.AppIDRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		app, ok, err := s.store.GetMiniApp(ctx, req.ID)
		if err != nil {
			return nil, backendErr(err), true
		}
		if !ok || app.Archived {
			return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: "mini-app not found"}, true
		}
		return app, nil, true

	case protocol.MethodAppUpsert:
		var req protocol.AppUpsertRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		if strings.TrimSpace(req.Workspace) == "" {
			return nil, invalidErr(errors.New("workspace is required")), true
		}
		id := strings.TrimSpace(req.ID)
		base := ""
		title := strings.TrimSpace(req.Title)
		if id != "" {
			if existing, ok, err := s.store.GetMiniApp(ctx, id); err != nil {
				return nil, backendErr(err), true
			} else if ok {
				if existing.Workspace != req.Workspace {
					return nil, invalidErr(errors.New("mini-app belongs to a different workspace")), true
				}
				base = existing.Source
				if title == "" {
					title = existing.Title
				}
			}
		} else {
			id = uuid.NewString()
		}
		src := req.Source
		if req.Patch != "" {
			src = miniapps.Merge(base, req.Patch)
		}
		problems, ok := miniapps.Check(src)
		if !ok || len(problems) > 0 {
			return protocol.AppUpsertResponse{Problems: problems}, nil, true
		}
		if title == "" {
			title = "Mini-App"
		}
		saved, err := s.store.UpsertMiniApp(ctx, protocol.MiniApp{
			ID:        id,
			Workspace: req.Workspace,
			Session:   req.Session,
			Title:     title,
			Source:    src,
		})
		if err != nil {
			return nil, backendErr(err), true
		}
		s.emitSystemEvent(protocol.Event{Kind: protocol.EventAppUpdated, App: &saved})
		if req.Open {
			s.emitSystemEvent(protocol.Event{Kind: protocol.EventAppOpen, App: &saved})
		}
		return protocol.AppUpsertResponse{App: &saved}, nil, true

	case protocol.MethodAppSetState:
		var req protocol.AppSetStateRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		saved, ok, err := s.store.SetMiniAppState(ctx, req.ID, req.State)
		if err != nil {
			return nil, backendErr(err), true
		}
		if !ok {
			return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: "mini-app not found"}, true
		}
		s.emitSystemEvent(protocol.Event{Kind: protocol.EventAppUpdated, App: &saved})
		return saved, nil, true

	case protocol.MethodAppDelete:
		var req protocol.AppIDRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		app, found, err := s.store.GetMiniApp(ctx, req.ID)
		if err != nil {
			return nil, backendErr(err), true
		}
		deleted, err := s.store.DeleteMiniApp(ctx, req.ID)
		if err != nil {
			return nil, backendErr(err), true
		}
		if found && deleted {
			app.Archived = true
			s.emitSystemEvent(protocol.Event{Kind: protocol.EventAppUpdated, App: &app})
		}
		return map[string]bool{"ok": deleted}, nil, true

	case protocol.MethodAppQuery:
		var req protocol.AppQueryRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		res, rpcErr := s.runMiniAppQuery(ctx, req)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		raw, err := json.Marshal(res)
		if err != nil {
			return nil, backendErr(err), true
		}
		return protocol.AppQueryResponse{Result: raw}, nil, true
	}
	return nil, nil, false
}

func (s *Server) emitSystemEvent(ev protocol.Event) {
	ev.Epoch = s.epoch
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.broadcastEvent("", payload)
}

func (s *Server) runMiniAppQuery(ctx context.Context, req protocol.AppQueryRequest) (any, *protocol.RPCError) {
	w, ok := s.workspaces.Workspace(req.Workspace)
	if !ok {
		return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: "workspace not found"}
	}
	switch req.Tool {
	case "workspace.info":
		return map[string]any{
			"id":        w.ID,
			"project":   w.Project,
			"title":     w.Title,
			"directory": w.Directory,
			"branch":    w.Branch,
			"baseRef":   w.BaseRef,
		}, nil
	case "workspace.files":
		var args struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal(req.Args, &args)
		limit := args.Limit
		if limit <= 0 || limit > 200 {
			limit = 80
		}
		entries, err := s.cfg.Backend.FindFiles(ctx, w.Directory, args.Query, limit)
		if err != nil {
			return nil, backendErr(err)
		}
		rows := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, map[string]any{
				"path":  e.Path,
				"name":  filepath.Base(e.Path),
				"isDir": e.IsDir,
			})
		}
		return map[string]any{"rows": rows}, nil
	case "workspace.sessions":
		page, err := s.cfg.Backend.Sessions(ctx, protocol.SessionQuery{Workspace: w.ID, Directory: w.Directory})
		if err != nil {
			return nil, backendErr(err)
		}
		rows := []map[string]any{}
		for _, sess := range page.Sessions {
			rows = append(rows, map[string]any{
				"id":      sess.ID,
				"title":   sess.Title,
				"updated": sess.Updated,
				"cost":    sess.Cost,
			})
		}
		return map[string]any{"rows": rows}, nil
	case "workspace.services":
		cfg, err := s.workspaces.LoadConfig(ctx, w.ID)
		if err != nil {
			return nil, backendErr(err)
		}
		rows := []map[string]any{}
		for i, svc := range cfg.Config.Services {
			port := 0
			if cfg.PortBase > 0 {
				port = cfg.PortBase + i
			}
			rows = append(rows, map[string]any{
				"name":    svc.Name,
				"command": svc.Command,
				"port":    port,
			})
		}
		return map[string]any{"rows": rows, "trusted": cfg.Trusted}, nil
	case "workspace.read_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return nil, invalidErr(err)
		}
		dir, name, err := editorParent(w.Directory, args.Path)
		if err != nil {
			return nil, invalidErr(err)
		}
		defer dir.Close()
		data, _, err := editorRead(dir, name)
		if err != nil {
			return nil, invalidErr(err)
		}
		return map[string]any{"path": args.Path, "text": string(data)}, nil
	default:
		return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: "unknown mini-app query tool: " + req.Tool}
	}
}
