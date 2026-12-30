package host

import (
	"context"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/ports"
)

func (h *Backend) ListPorts(ctx context.Context) ([]dto.PortForward, error) {
	return h.ports.List(), nil
}

func (h *Backend) OpenPort(ctx context.Context, req dto.PortOpenRequest) (dto.PortForward, error) {
	req.TrustedService = h.isTrustedWorkspaceService(ctx, req.Workspace, req.Service, req.Port)
	return h.ports.Open(req, desktopOwner)
}

func (h *Backend) ClosePort(ctx context.Context, req dto.PortCloseRequest) (dto.PortForward, error) {
	return h.ports.Close(req.ID, req.Port)
}

func (h *Backend) isTrustedWorkspaceService(ctx context.Context, workspaceID, serviceName string, port int) bool {
	if workspaceID == "" || serviceName == "" || port <= 0 || h.workspaces == nil {
		return false
	}
	cfg, err := h.workspaces.LoadConfig(ctx, workspaceID)
	if err != nil || cfg.Runnable() != nil || cfg.PortBase <= 0 {
		return false
	}
	for i, svc := range cfg.Config.Services {
		if svc.Name == serviceName && cfg.PortBase+i == port {
			return true
		}
	}
	return false
}

func (h *Backend) StartLocalForward(ctx context.Context, forwardID string, localPort int) (string, func(), error) {
	f, ok := h.ports.Get(forwardID)
	if !ok {
		return "", nil, ports.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	bind := "127.0.0.1:0"
	if localPort > 0 {
		bind = "127.0.0.1:" + strconv.Itoa(localPort)
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return "", nil, err
	}
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(f.Port))

	var (
		once   sync.Once
		done   = make(chan struct{})
		mu     sync.Mutex
		closed bool
		conns  = map[net.Conn]struct{}{}
	)
	stop := func() {
		once.Do(func() {
			close(done)
			_ = ln.Close()
			mu.Lock()
			closed = true
			active := make([]net.Conn, 0, len(conns))
			for c := range conns {
				active = append(active, c)
			}
			clear(conns)
			mu.Unlock()
			for _, c := range active {
				_ = c.Close()
			}
		})
	}
	track := func(c net.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			_ = c.Close()
			return false
		}
		conns[c] = struct{}{}
		return true
	}
	release := func(c net.Conn) {
		mu.Lock()
		delete(conns, c)
		mu.Unlock()
		_ = c.Close()
	}
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-done:
		}
	}()
	go func() {
		for {
			local, err := ln.Accept()
			if err != nil {
				return
			}
			if !track(local) {
				continue
			}
			go func() {
				d := net.Dialer{Timeout: 5 * time.Second}
				remote, err := d.DialContext(ctx, "tcp", target)
				if err != nil {
					release(local)
					return
				}
				if !track(remote) {
					release(local)
					return
				}
				defer release(local)
				defer release(remote)
				var wg sync.WaitGroup
				wg.Add(2)
				copyConn := func(dst, src net.Conn) {
					defer wg.Done()
					if _, err := io.Copy(dst, src); err != nil {
						_ = dst.Close()
						_ = src.Close()
						return
					}
					if cw, ok := dst.(interface{ CloseWrite() error }); ok {
						_ = cw.CloseWrite()
					} else {
						_ = dst.Close()
					}
				}
				go copyConn(remote, local)
				go copyConn(local, remote)
				wg.Wait()
			}()
		}
	}()
	return ln.Addr().String(), stop, nil
}
