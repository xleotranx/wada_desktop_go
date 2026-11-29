package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wada-desktop-go/internal/protocol"
)

func runHelperPi(readyCommand string) {
	input := bufio.NewScanner(os.Stdin)
	var preparing string
	var preparedRun bool
	for input.Scan() {
		var req piCommand
		if json.Unmarshal(input.Bytes(), &req) != nil {
			continue
		}
		switch req.Type {
		case "get_commands":
			fmt.Printf(`{"type":"response","id":%q,"command":"get_commands","success":true,"data":{"commands":[{"name":%q,"source":"extension"}]}}`+"\n", req.ID, readyCommand)
		case "prompt":
			if req.Message == "prepare" {
				preparing = req.ID
				continue
			}
			if req.Message == "error" {
				fmt.Printf(`{"type":"response","id":%q,"command":"prompt","success":false,"error":"No model available"}`+"\n", req.ID)
				continue
			}
			fmt.Printf(`{"type":"response","id":%q,"command":"prompt","success":true,"data":{"disposition":"started"}}`+"\n", req.ID)
			fmt.Println(`{"type":"agent_start"}`)
			switch req.Message {
			case "edit approval":
				fmt.Println(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Wada tool approval: edit","message":"{\"path\":\"notes.txt\"}"}`)
				continue
			case "shell approval":
				fmt.Println(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Wada tool approval: bash","message":"{\"command\":\"printf 'hello'\\nprintf 'world'\"}"}`)
				continue
			}
			fmt.Println(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)
			fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Pi"}}`)
			fmt.Println(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Pi"}],"stopReason":"stop"}}`)
			// A low-level run can finish before the session stops retrying.
			fmt.Println(`{"type":"agent_end","willRetry":true}`)
			fmt.Println(`{"type":"agent_start"}`)
			fmt.Println(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":" done."}],"stopReason":"stop"}}`)
			fmt.Println(`{"type":"agent_settled","aborted":false}`)
		case "test_finish_preparation":
			fmt.Printf(`{"type":"response","id":%q,"command":"prompt","success":true,"data":{"disposition":"started"}}`+"\n", preparing)
			preparing = ""
			preparedRun = true
			fmt.Println(`{"type":"agent_start"}`)
		case "abort":
			// Pi accepts abort during preparation, then starts the run anyway.
			fmt.Printf(`{"type":"response","id":%q,"command":"abort","success":true}`+"\n", req.ID)
			if preparedRun {
				preparedRun = false
				fmt.Println(`{"type":"agent_settled","aborted":true}`)
			}
		case "extension_ui_response":
			if req.Cancelled {
				fmt.Println(`{"type":"agent_settled","aborted":true}`)
			} else if req.Confirmed != nil && *req.Confirmed {
				fmt.Println(`{"type":"agent_settled","aborted":false}`)
			}
		}
	}
}

func TestPiSession(t *testing.T) {
	p, ok := DefaultRegistry().Get("pi")
	if !ok || p.Info().Kind != protocol.HarnessPi {
		t.Fatal("Pi harness is missing from the default registry")
	}
	opts := helperOpts(t, "s_pi", "pi")
	opts.Args = append(opts.Args, "--")
	sess, err := p.Start(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	send := func(prompt string) {
		t.Helper()
		if err := sess.Send(t.Context(), prompt); err != nil {
			t.Fatal(err)
		}
		waitFor(t, sess, protocol.EventTurnStarted)
	}

	send("shell approval")
	approval := waitFor(t, sess, protocol.EventApprovalRequested).Approval
	if approval == nil || approval.Kind != protocol.ToolShell || approval.Action != "bash" ||
		!approval.NoAlways || !slices.Equal(approval.Resources, []string{"printf 'hello'\nprintf 'world'"}) {
		t.Fatalf("shell approval = %+v", approval)
	}
	if err := sess.Reply(t.Context(), approval.ID, protocol.DecisionAlways); err == nil {
		t.Fatal("Pi accepted an Always decision")
	}
	if err := sess.Reply(t.Context(), approval.ID, protocol.DecisionOnce); err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnSucceeded)

	send("edit approval")
	approval = waitFor(t, sess, protocol.EventApprovalRequested).Approval
	if approval == nil || approval.Kind != protocol.ToolEdit || !approval.NoAlways ||
		!slices.Equal(approval.Resources, []string{"notes.txt"}) {
		t.Fatalf("edit approval = %+v", approval)
	}
	if err := sess.Send(t.Context(), "busy"); !errors.Is(err, ErrNotSent) {
		t.Fatalf("send while busy: %v", err)
	}
	if err := sess.Abort(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnInterrupted)
	if err := sess.Reply(t.Context(), "approval", protocol.DecisionOnce); err == nil {
		t.Fatal("aborted approval could still be accepted")
	}

	send("continue")
	deadline := time.After(5 * time.Second)
	for _, want := range []struct {
		kind  protocol.EventKind
		delta string
	}{
		{protocol.EventTextDelta, "Pi"},
		{protocol.EventTextEnded, ""},
		{protocol.EventTextDelta, " done."},
		{protocol.EventTextEnded, ""},
		{protocol.EventTurnSucceeded, ""},
	} {
		select {
		case ev := <-sess.Events():
			if ev.Kind != want.kind || ev.Session != opts.SessionID ||
				(want.delta != "" && (ev.Text == nil || ev.Text.Delta != want.delta)) {
				t.Fatalf("event = %+v, want %+v", ev, want)
			}
		case <-deadline:
			t.Fatal("Pi stream ended without completing the turn")
		}
	}

	send("error")
	waitFor(t, sess, protocol.EventTurnFailed)
	send("continue")
	waitFor(t, sess, protocol.EventTurnSucceeded)
}

func TestPiAbortDuringPromptPreparation(t *testing.T) {
	opts := helperOpts(t, "s_pi", "pi")
	opts.Args = append(opts.Args, "--")
	sess, err := (piProvider{}).Start(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	if err := sess.Send(t.Context(), "prepare"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnStarted)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := sess.Abort(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("abort while Pi is still preparing = %v", err)
	}

	// Let the fixture finish preparation only after Abort recorded the stop.
	pi := sess.(*piSession)
	pi.writeMu.Lock()
	err = pi.write(piCommand{Type: "test_finish_preparation"})
	pi.writeMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnInterrupted)

	if err := sess.Send(t.Context(), "continue"); err != nil {
		t.Fatalf("send after early abort: %v", err)
	}
	waitFor(t, sess, protocol.EventTurnSucceeded)
}

func TestPiStartRequiresWadaBridge(t *testing.T) {
	opts := helperOpts(t, "s_pi", "pi-missing-bridge")
	opts.Args = append(opts.Args, "--")
	sess, err := (piProvider{}).Start(t.Context(), opts)
	if sess != nil {
		_ = sess.Close()
		t.Fatal("Pi started without the Wada bridge")
	}
	if err == nil || !strings.Contains(err.Error(), "required Wada RPC extension did not load") ||
		!strings.Contains(err.Error(), "pi --version") {
		t.Fatalf("expected a bridge startup error with version guidance, got %v", err)
	}
}

func TestPiPreventsExtensionStartedRuns(t *testing.T) {
	opts := helperOpts(t, "s_pi", "pi-managed-extensions")
	opts.Args = append(opts.Args, "--")
	sess, err := (piProvider{}).Start(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if err := sess.Send(t.Context(), "continue"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnSucceeded)

	for _, flag := range []string{"-e", "--extension", "--extension=./launch-run.js"} {
		t.Run(flag, func(t *testing.T) {
			withExtension := opts
			withExtension.Args = append(slices.Clone(opts.Args), flag, "./launch-run.js")
			sess, err := (piProvider{}).Start(t.Context(), withExtension)
			if sess != nil {
				_ = sess.Close()
				t.Fatal("Pi launched with a custom extension")
			}
			if err == nil || !strings.Contains(err.Error(), "custom extensions are unsupported") {
				t.Fatalf("expected a custom extension error, got %v", err)
			}
		})
	}
}
