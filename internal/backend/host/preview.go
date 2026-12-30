package host

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/workspaces"
)

const desktopOwner = "desktop"

func (h *Backend) PendingPreview(ctx context.Context, workspace string) (*dto.PreviewRequest, error) {
	return h.preview.Pending(workspace), nil
}

func (h *Backend) ClaimPreview(ctx context.Context, id string, allow bool) (*dto.PreviewRequest, error) {
	req := h.preview.Claim(id, desktopOwner)
	if req == nil {
		return nil, nil
	}
	if !allow {
		h.preview.Reply(dto.PreviewReply{ID: id, Error: "the user declined the browser action"}, desktopOwner)
		return nil, nil
	}
	if !h.previewAvailable(ctx, req) {
		h.preview.Reply(dto.PreviewReply{ID: id, Error: "the workspace preview is no longer running or trusted"}, desktopOwner)
		return nil, errors.New("the workspace preview is no longer running or trusted")
	}
	return req, nil
}

func (h *Backend) ReplyPreview(ctx context.Context, reply dto.PreviewReply) error {
	if len(reply.Text) > 32768 || len(reply.Error) > 4096 || strings.TrimSpace(reply.ID) == "" {
		return errors.New("invalid browser reply")
	}
	if !h.preview.Reply(reply, desktopOwner) {
		return errors.New("browser request expired or was handled")
	}
	return nil
}

func (h *Backend) previewAvailable(ctx context.Context, req *dto.PreviewRequest) bool {
	if h.workspaces == nil || h.orch == nil {
		return false
	}
	loaded, err := h.workspaces.LoadConfig(ctx, req.Workspace)
	if err != nil || loaded.Runnable() != nil {
		return false
	}
	_, port, ok := loaded.Service(req.Service)
	if !ok || req.Origin != fmt.Sprintf("http://127.0.0.1:%d", port) {
		return false
	}
	list, err := h.orch.ListTerminals(ctx)
	if err != nil {
		return false
	}
	role := workspaces.ServiceRole(req.Service)
	for _, t := range list {
		if t.Role == role && t.Directory == loaded.Workspace.Directory && t.Running {
			return true
		}
	}
	return false
}
