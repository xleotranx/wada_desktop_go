package backend

import (
	"context"
	"fmt"
	"time"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/ports"
)

type localForward struct {
	forwardID string
	localURL  string
	stop      func()
}

func (p *Plugin) ListForwards(ctx context.Context) ([]ports.Forward, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	raw, err := h.ListPorts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ports.Forward, len(raw))
	for i, f := range raw {
		out[i] = ports.Forward(f)
	}
	return out, nil
}

func (p *Plugin) ForwardService(ctx context.Context, workspace, service string, port int) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("%s:%s:%d", workspace, service, port)
	p.mu.Lock()
	if existing, ok := p.forwards[key]; ok {
		url := existing.localURL
		p.mu.Unlock()
		return url, nil
	}
	p.mu.Unlock()

	fwd, err := h.OpenPort(ctx, dto.PortOpenRequest{
		Port:      port,
		Name:      service,
		Workspace: workspace,
		Service:   service,
	})
	if err != nil {
		return "", err
	}
	closePort := func() {
		cc, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = h.ClosePort(cc, dto.PortCloseRequest{ID: fwd.ID})
	}
	// Tie the listener lifetime to the backend plugin's context, not the short call context.
	addr, stop, err := h.StartLocalForward(p.ctx.Lifetime(), fwd.ID, 0)
	if err != nil {
		closePort()
		return "", err
	}
	localURL := "http://" + addr

	p.mu.Lock()
	if p.host != h {
		p.mu.Unlock()
		stop()
		closePort()
		return "", fmt.Errorf("backend disconnected while starting forward")
	}
	if p.forwards == nil {
		p.forwards = map[string]localForward{}
	}
	if prev, ok := p.forwards[key]; ok {
		p.mu.Unlock()
		stop()
		return prev.localURL, nil
	}
	p.forwards[key] = localForward{forwardID: fwd.ID, localURL: localURL, stop: stop}
	p.mu.Unlock()
	return localURL, nil
}

func (p *Plugin) closeForwards() {
	p.mu.Lock()
	stops := make([]func(), 0, len(p.forwards))
	for k, f := range p.forwards {
		if f.stop != nil {
			stops = append(stops, f.stop)
		}
		delete(p.forwards, k)
	}
	p.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

func (p *Plugin) reconcileForwards(active []dto.PortForward) {
	live := make(map[string]bool, len(active))
	for _, f := range active {
		live[f.ID] = true
	}
	p.mu.Lock()
	var stops []func()
	for k, f := range p.forwards {
		if !live[f.forwardID] {
			if f.stop != nil {
				stops = append(stops, f.stop)
			}
			delete(p.forwards, k)
		}
	}
	p.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}
