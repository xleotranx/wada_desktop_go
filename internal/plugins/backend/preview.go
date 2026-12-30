package backend

import (
	"context"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/browser"
)

func (p *Plugin) PendingPreview(ctx context.Context, workspace string) (*browser.Request, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	r, err := h.PendingPreview(ctx, workspace)
	return (*browser.Request)(r), err
}

func (p *Plugin) ClaimPreview(ctx context.Context, id string, allow bool) (*browser.Request, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	r, err := h.ClaimPreview(ctx, id, allow)
	return (*browser.Request)(r), err
}

func (p *Plugin) ReplyPreview(ctx context.Context, reply browser.Reply) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.ReplyPreview(ctx, dto.PreviewReply(reply))
}
