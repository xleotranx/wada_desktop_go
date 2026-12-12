package terminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"wada-desktop-go/internal/protocol"
)

// TestAttachDropsOutputItsSnapshotHolds has a fake worker send output that
// was read before the attach was handled, then the attach response whose
// snapshot already holds it, then later output: only the later output may
// reach the new stream.
func TestAttachDropsOutputItsSnapshotHolds(t *testing.T) {
	for _, n := range []int{1, 2, 8} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s, worker := connectedSupervisor(t)
			fake := &workerConn{conn: worker}
			served := make(chan error, 1)
			go func() {
				req, err := readIPCFrame(worker)
				if err != nil || req.Method != "attach" {
					served <- err
					return
				}
				for range n {
					_ = fake.send(ipcFrame{Type: "output", TermID: "t1", Data: []byte("before")})
				}
				payload, _ := json.Marshal(map[string]any{
					"info":     protocol.TerminalInfo{ID: "t1", Running: true},
					"snapshot": bytes.Repeat([]byte("before"), n),
				})
				_ = fake.send(ipcFrame{Type: "resp", ID: req.ID, Payload: payload})
				served <- fake.send(ipcFrame{Type: "output", TermID: "t1", Data: []byte("after")})
			}()

			_, snap, out, _, err := s.Attach(t.Context(), "client", protocol.TerminalAttachRequest{ID: "t1"})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(snap, bytes.Repeat([]byte("before"), n)) {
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
		})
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

// 85e2c6c, bcf55c6: pending readers ignore pre-attach bytes. Overflow
// produces one loss signal without interrupting a reader that keeps up.
func TestOutputIsolationProperty(t *testing.T) {
	for capacity := 1; capacity <= 32; capacity++ {
		slow := &supSub{ch: make(chan []byte, capacity), waiting: true}
		fast := &supSub{ch: make(chan []byte, 1)}
		s := Supervisor{subs: map[string]map[string]*supSub{"t": {"slow": slow, "fast": fast}}}
		for i := range 3*capacity + 1 {
			if i == capacity {
				slow.waiting = false
			}
			s.deliverOutput("t", []byte{byte(i)})
			if len(fast.ch) != 1 || !bytes.Equal(<-fast.ch, []byte{byte(i)}) {
				t.Fatalf("fast reader lost byte %d", i)
			}
			if slow.lost != (i >= 2*capacity) {
				t.Fatalf("loss state at %d capacity %d", i, capacity)
			}
		}
		if len(slow.ch) != 1 || <-slow.ch != nil {
			t.Fatal("missing loss signal")
		}
	}
}

func connectedSupervisor(t *testing.T) (*Supervisor, net.Conn) {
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

	return s, worker
}

func TestLostMutationOutcome(t *testing.T) {
	for _, method := range []string{"create", "kill", "resize", "input"} {
		t.Run(method, func(t *testing.T) {
			s, worker := connectedSupervisor(t)
			seen := make(chan ipcFrame, 1)
			go func() {
				req, _ := readIPCFrame(worker)
				seen <- req
				_ = worker.Close()
			}()
			if err := s.call(t.Context(), method, struct{}{}, nil); !errors.Is(err, errOutcomeUnknown) {
				t.Fatalf("lost %s: %v", method, err)
			}
			if got := (<-seen).Method; got != method {
				t.Fatalf("worker received %q", got)
			}
		})
	}
}

// Removing a reader races with the terminal pump. Its bytes must be an
// ordered prefix, while a reader that stays attached receives the full stream.
func TestDetachDuringOutput(t *testing.T) {
	for _, length := range []int{1, 8, 64, 255} {
		for _, split := range []int{0, length / 2, length} {
			removed := &supSub{ch: make(chan []byte, length)}
			kept := &supSub{ch: make(chan []byte, length)}
			s := Supervisor{subs: map[string]map[string]*supSub{"term": {"a": removed, "b": kept}}}
			for i := range split {
				s.deliverOutput("term", []byte{byte(i)})
			}
			var wg sync.WaitGroup
			wg.Go(func() {
				for i := split; i < length; i++ {
					s.deliverOutput("term", []byte{byte(i)})
				}
			})
			if s.removeSub("term", "a") {
				t.Fatal("detached the surviving reader")
			}
			wg.Wait()
			if s.removeSub("term", "a") || !s.removeSub("term", "b") {
				t.Fatal("incorrect last reader")
			}
			for _, sub := range []*supSub{removed, kept} {
				n := 0
				for chunk := range sub.ch {
					if len(chunk) != 1 || int(chunk[0]) != n {
						t.Fatalf("at byte %d got %v", n, chunk)
					}
					n++
				}
				if n < split || n > length || sub == kept && n != length {
					t.Fatalf("received %d bytes for split %d of %d", n, split, length)
				}
			}
		}
	}
}
