package host

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/miniapps"
)

// ListMiniApps lists a workspace's active mini-apps.
func (h *Backend) ListMiniApps(ctx context.Context, workspace string) ([]dto.MiniApp, error) {
	if workspace == "" {
		return []dto.MiniApp{}, nil
	}
	return h.store.ListMiniApps(ctx, workspace)
}

// GetMiniApp returns one active mini-app by ID.
func (h *Backend) GetMiniApp(ctx context.Context, id string) (dto.MiniApp, error) {
	app, ok, err := h.store.GetMiniApp(ctx, id)
	if err != nil {
		return dto.MiniApp{}, err
	}
	if !ok || app.Archived {
		return dto.MiniApp{}, errors.New("mini-app not found")
	}
	return app, nil
}

// UpsertMiniApp validates and saves a mini-app source, optionally applying a patch.
func (h *Backend) UpsertMiniApp(ctx context.Context, req dto.AppUpsertRequest) (dto.AppUpsertResponse, error) {
	if strings.TrimSpace(req.Workspace) == "" {
		return dto.AppUpsertResponse{}, errors.New("workspace is required")
	}
	id := strings.TrimSpace(req.ID)
	base := ""
	title := strings.TrimSpace(req.Title)
	if id != "" {
		existing, ok, err := h.store.GetMiniApp(ctx, id)
		if err != nil {
			return dto.AppUpsertResponse{}, err
		}
		if ok {
			if existing.Workspace != req.Workspace {
				return dto.AppUpsertResponse{}, errors.New("mini-app belongs to a different workspace")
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
		return dto.AppUpsertResponse{Problems: problems}, nil
	}
	if title == "" {
		title = "Mini-App"
	}
	saved, err := h.store.UpsertMiniApp(ctx, dto.MiniApp{
		ID:        id,
		Workspace: req.Workspace,
		Session:   req.Session,
		Title:     title,
		Source:    src,
	})
	if err != nil {
		return dto.AppUpsertResponse{}, err
	}
	h.emit(dto.Event{Kind: dto.EventAppUpdated, App: &saved})
	if req.Open {
		h.emit(dto.Event{Kind: dto.EventAppOpen, App: &saved})
	}
	return dto.AppUpsertResponse{App: &saved}, nil
}

// SetMiniAppState replaces an active mini-app's persisted state.
func (h *Backend) SetMiniAppState(ctx context.Context, id string, state json.RawMessage) (dto.MiniApp, error) {
	saved, ok, err := h.store.SetMiniAppState(ctx, id, state)
	if err != nil {
		return dto.MiniApp{}, err
	}
	if !ok {
		return dto.MiniApp{}, errors.New("mini-app not found")
	}
	h.emit(dto.Event{Kind: dto.EventAppUpdated, App: &saved})
	return saved, nil
}

// DeleteMiniApp archives a mini-app and emits its archived update when removed.
func (h *Backend) DeleteMiniApp(ctx context.Context, id string) error {
	app, found, err := h.store.GetMiniApp(ctx, id)
	if err != nil {
		return err
	}
	deleted, err := h.store.DeleteMiniApp(ctx, id)
	if err != nil {
		return err
	}
	if found && deleted {
		app.Archived = true
		h.emit(dto.Event{Kind: dto.EventAppUpdated, App: &app})
	}
	return nil
}

// QueryMiniApp runs a read-only workspace query for a mini-app.
func (h *Backend) QueryMiniApp(ctx context.Context, req dto.AppQueryRequest) (dto.AppQueryResponse, error) {
	res, err := h.runMiniAppQuery(ctx, req)
	if err != nil {
		return dto.AppQueryResponse{}, err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return dto.AppQueryResponse{}, err
	}
	return dto.AppQueryResponse{Result: raw}, nil
}

func (h *Backend) runMiniAppQuery(ctx context.Context, req dto.AppQueryRequest) (any, error) {
	w, ok := h.workspaces.Workspace(req.Workspace)
	if !ok {
		return nil, errors.New("workspace not found")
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
		entries, err := h.orch.FindFiles(ctx, w.Directory, args.Query, limit)
		if err != nil {
			return nil, err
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
		page, err := h.orch.Sessions(ctx, dto.SessionQuery{Workspace: w.ID, Directory: w.Directory})
		if err != nil {
			return nil, err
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
		cfg, err := h.workspaces.LoadConfig(ctx, w.ID)
		if err != nil {
			return nil, err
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
			return nil, err
		}
		dir, name, err := editorParent(w.Directory, args.Path)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		data, _, err := editorRead(dir, name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": args.Path, "text": string(data)}, nil
	default:
		return nil, errors.New("unknown mini-app query tool: " + req.Tool)
	}
}
