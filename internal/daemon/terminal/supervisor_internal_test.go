package terminal

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"wada-desktop-go/internal/protocol"
)

// TestAttachDropsOutputItsSnapshotHolds has a fake worker send output that
// was read before the attach was handled, then the attach response whose
// snapshot already holds it, then later output: only the later output may
// reach the new stream.
func TestAttachDropsOutputItsSnapshotHolds(t *testing.T) {
	s := NewSupervisor(SupervisorOptions{DataDir: t.TempDir(), KeepOnClose: true})
	sup, worker := net.Pipe()
	ic := &ipcClient{
		wc:      &workerConn{conn: sup},
		pending: map[string]chan ipcFrame{},
		onResp:  map[string]func(ipcFrame){},
		done:    make(chan struct{}),
	}
	s.conn = ic
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.readClientLoop(ic)
	}()
	t.Cleanup(func() {
		_ = worker.Close()
		_ = s.Close()
	})

	fake := &workerConn{conn: worker}
	served := make(chan error, 1)
	go func() {
		req, err := readIPCFrame(worker)
		if err != nil || req.Method != "attach" {
			served <- err
			return
		}
		_ = fake.send(ipcFrame{Type: "output", TermID: "t1", Data: []byte("before")})
		payload, _ := json.Marshal(map[string]any{
			"info":     protocol.TerminalInfo{ID: "t1", Running: true},
			"snapshot": []byte("before"),
		})
		_ = fake.send(ipcFrame{Type: "resp", ID: req.ID, Payload: payload})
		served <- fake.send(ipcFrame{Type: "output", TermID: "t1", Data: []byte("after")})
	}()

	_, snap, out, _, err := s.Attach(t.Context(), "client", protocol.TerminalAttachRequest{ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(snap) != "before" {
		t.Fatalf("snapshot = %q", snap)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	select {
	case chunk := <-out:
		if string(chunk) != "after" {
			t.Fatalf("first output = %q, want only the output after the snapshot", chunk)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no output after the snapshot")
	}
}

func TestAReaderThatFallsBehindIsToldItLostOutput(t *testing.T) {
	s := NewSupervisor(SupervisorOptions{DataDir: t.TempDir(), KeepOnClose: true})
	t.Cleanup(func() { _ = s.Close() })
	slow := &supSub{ch: make(chan []byte, 2)}
	fast := &supSub{ch: make(chan []byte, 8)}
	s.subs["t1"] = map[string]*supSub{"slow": slow, "fast": fast}

	for _, chunk := range []string{"a", "b", "c", "d"} {
		s.deliverOutput("t1", []byte(chunk))
	}
	if got := <-slow.ch; got != nil {
		t.Fatalf("slow reader got %q, want the nil lost-output chunk", got)
	}
	select {
	case got := <-slow.ch:
		t.Fatalf("slow reader got %q after losing output", got)
	default:
	}
	if !slow.lost || fast.lost || len(fast.ch) != 4 {
		t.Fatalf("slow lost = %v, fast lost = %v with %d chunks", slow.lost, fast.lost, len(fast.ch))
	}
}
