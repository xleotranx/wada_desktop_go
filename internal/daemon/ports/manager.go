// Package ports tracks authorized localhost port forwards for tunneled
// zero-knowledge E2EE previews of running workspace services and owner-opened
// development servers.
package ports

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"wada-desktop-go/internal/protocol"
)

const MaxForwards = 50

var (
	ErrNotFound  = errors.New("port forward not found")
	ErrLimit     = errors.New("maximum number of port forwards reached (50)")
	ErrForbidden = errors.New("port is not allowed to be forwarded")
)

// Manager tracks active localhost port forwards in memory.
type Manager struct {
	mu           sync.Mutex
	daemonPort   int
	forwards     map[string]protocol.PortForward
	byPort       map[int]string
	onChanged    func([]protocol.PortForward)
}

// NewManager creates a forward manager that refuses to forward listenAddr's port.
func NewManager(listenAddr string) *Manager {
	port := 0
	if _, pstr, err := net.SplitHostPort(listenAddr); err == nil {
		port, _ = strconv.Atoi(pstr)
	}
	return &Manager{
		daemonPort: port,
		forwards:   map[string]protocol.PortForward{},
		byPort:     map[int]string{},
	}
}

// SetListenAddr updates the daemon's bound port once net.Listen picks one (e.g. :0).
func (m *Manager) SetListenAddr(addr string) {
	if _, pstr, err := net.SplitHostPort(addr); err == nil {
		if p, perr := strconv.Atoi(pstr); perr == nil && p > 0 {
			m.mu.Lock()
			m.daemonPort = p
			m.mu.Unlock()
		}
	}
}

// SetOnChanged registers a callback invoked after forwards change.
func (m *Manager) SetOnChanged(fn func([]protocol.PortForward)) {
	m.mu.Lock()
	m.onChanged = fn
	m.mu.Unlock()
}

// List returns all active port forwards sorted by port.
func (m *Manager) List() []protocol.PortForward {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked()
}

func (m *Manager) listLocked() []protocol.PortForward {
	out := make([]protocol.PortForward, 0, len(m.forwards))
	for _, f := range m.forwards {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b protocol.PortForward) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Get returns a forward by ID.
func (m *Manager) Get(id string) (protocol.PortForward, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.forwards[id]
	return f, ok
}

// Open registers (or updates) a forward for a localhost port.
func (m *Manager) Open(req protocol.PortOpenRequest, openedBy string) (protocol.PortForward, error) {
	if req.Port < 1 || req.Port > 65535 {
		return protocol.PortForward{}, fmt.Errorf("%w: port must be between 1 and 65535", ErrForbidden)
	}
	m.mu.Lock()
	if m.daemonPort > 0 && req.Port == m.daemonPort {
		m.mu.Unlock()
		return protocol.PortForward{}, fmt.Errorf("%w: cannot forward wadad's own port %d", ErrForbidden, req.Port)
	}
	if existingID, ok := m.byPort[req.Port]; ok {
		f := m.forwards[existingID]
		if req.Name != "" {
			f.Name = clampName(req.Name)
		}
		if req.Workspace != "" {
			f.Workspace = req.Workspace
			f.TrustedService = req.TrustedService
		}
		if req.Service != "" {
			f.Service = req.Service
		}
		m.forwards[existingID] = f
		cb := m.onChanged
		snapshot := m.listLocked()
		m.mu.Unlock()
		if cb != nil {
			cb(snapshot)
		}
		return f, nil
	}
	if len(m.forwards) >= MaxForwards {
		m.mu.Unlock()
		return protocol.PortForward{}, ErrLimit
	}
	id := newForwardID()
	name := clampName(req.Name)
	if name == "" {
		if req.Service != "" {
			name = req.Service
		} else {
			name = fmt.Sprintf("Port %d", req.Port)
		}
	}
	f := protocol.PortForward{
		ID:             id,
		Workspace:      req.Workspace,
		Service:        req.Service,
		Port:           req.Port,
		Name:           name,
		OpenedBy:       openedBy,
		TrustedService: req.TrustedService,
		CreatedAt:      time.Now().UnixMilli(),
	}
	m.forwards[id] = f
	m.byPort[req.Port] = id
	cb := m.onChanged
	snapshot := m.listLocked()
	m.mu.Unlock()
	if cb != nil {
		cb(snapshot)
	}
	return f, nil
}

// Close removes a forward by ID or port.
func (m *Manager) Close(id string, port int) (protocol.PortForward, error) {
	m.mu.Lock()
	if id == "" && port > 0 {
		id = m.byPort[port]
	}
	f, ok := m.forwards[id]
	if !ok {
		m.mu.Unlock()
		return protocol.PortForward{}, ErrNotFound
	}
	delete(m.forwards, id)
	delete(m.byPort, f.Port)
	cb := m.onChanged
	snapshot := m.listLocked()
	m.mu.Unlock()
	if cb != nil {
		cb(snapshot)
	}
	return f, nil
}

func clampName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func newForwardID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "pf" + hex.EncodeToString(b[:])
}
