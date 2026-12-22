package ports

import (
	"errors"
	"testing"

	"wada-desktop-go/internal/protocol"
)

func TestManagerGuardsDaemonPortAndSupportsOpenClose(t *testing.T) {
	m := NewManager("127.0.0.1:6767")
	if _, err := m.Open(protocol.PortOpenRequest{Port: 6767}, "owner"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for daemon port, got %v", err)
	}
	if _, err := m.Open(protocol.PortOpenRequest{Port: 0}, "owner"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for port 0, got %v", err)
	}

	f1, err := m.Open(protocol.PortOpenRequest{Port: 5173, Workspace: "w1", Service: "web", TrustedService: true}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	// Reopening same port returns same ID with updated name.
	f2, err := m.Open(protocol.PortOpenRequest{Port: 5173, Name: "Frontend"}, "agent")
	if err != nil || f2.ID != f1.ID || f2.Name != "Frontend" {
		t.Fatalf("reopen = %+v, want ID %s Name Frontend, err=%v", f2, f1.ID, err)
	}

	if got := m.List(); len(got) != 1 || got[0].ID != f1.ID {
		t.Fatalf("list = %+v", got)
	}

	if _, err := m.Close(f1.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("expected empty list after close, got %+v", got)
	}
}
