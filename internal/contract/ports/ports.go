// Package ports declares the desktop contract for localhost port forwarding
// to workspace services.
package ports

import (
	"context"

	"github.com/xleotranx/wada-kit/kernel"
)

var ServiceKey = kernel.NewKey[Service]("ports.service")

// Forward describes one active port forward.
type Forward struct {
	ID             string
	Workspace      string
	Service        string
	Port           int
	Name           string
	OpenedBy       string
	TrustedService bool
	CreatedAt      int64
}

// Service manages local preview forwards for workspace services.
type Service interface {
	ListForwards(ctx context.Context) ([]Forward, error)
	// ForwardService opens (or reuses) a local loopback listener for a
	// workspace service port and returns its http://127.0.0.1:<localPort> URL.
	ForwardService(ctx context.Context, workspace, service string, port int) (localURL string, err error)
}
