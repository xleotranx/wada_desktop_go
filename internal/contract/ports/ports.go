// Package ports declares the desktop contract for zero-knowledge E2EE
// localhost port forwarding over the connected daemon tunnel.
package ports

import (
	"context"

	"github.com/xleotranx/wada-kit/kernel"
)

var ServiceKey = kernel.NewKey[Service]("ports.service")

// Forward describes one active port forward on the connected daemon.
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

// Service manages tunneled previews of services running on the daemon host.
type Service interface {
	ListForwards(ctx context.Context) ([]Forward, error)
	// ForwardService opens (or reuses) an E2EE port forward and local loopback
	// listener for a service port on the connected daemon and returns its
	// http://127.0.0.1:<localPort> URL.
	ForwardService(ctx context.Context, workspace, service string, port int) (localURL string, err error)
}
