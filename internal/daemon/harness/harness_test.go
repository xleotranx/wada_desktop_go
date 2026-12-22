package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"wada-desktop-go/internal/protocol"
)

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("WADA_TEST_HARNESS")
	if mode == "" {
		return
	}
	switch mode {
	case "acp":
		runHelperACP()
	case "claude":
		runHelperClaude()
	case "claude-interrupt":
		runHelperClaudeInterrupt()
	case "claude-stream":
		runHelperClaudeStream()
	case "claude-env":
		// Reports its HOME as the turn's error.
		if bufio.NewScanner(os.Stdin).Scan() {
			fmt.Printf(`{"type":"result","is_error":true,"result":%q}`+"\n", os.Getenv("HOME"))
		}
	case "acp-cancel":
		runHelperACPCancel()
	case "codex":
		runHelperCodex(os.Args)
	case "pi":
		runHelperPi("wada-harness-ready")
	case "pi-managed-extensions":
		// An auto-discovered extension would be able to start an independent run.
		if !slices.Contains(os.Args, "--no-extensions") {
			os.Exit(2)
		}
		runHelperPi("wada-harness-ready")
	case "pi-missing-bridge":
		runHelperPi("unrelated-extension")
	case "hang":
		// Sleep rather than block forever: the runtime would end a process
		// whose goroutines are all blocked.
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

func runHelperACP() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				MCPServers []any `json:"mcpServers"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &env) != nil {
			continue
		}
		switch env.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}`+"\n", string(env.ID))
		case "session/new":
			if env.Params.MCPServers == nil {
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"mcpServers is required"}}`+"\n", string(env.ID))
				continue
			}
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"acp_1"}}`+"\n", string(env.ID))
		case "session/prompt":
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","toolCallId":"tc1","title":"bash","kind":"execute"}}}`)
			fmt.Println(`{"jsonrpc":"2.0","id":99,"method":"session/request_permission","params":{"toolCall":{"toolCallId":"tc1","title":"bash","kind":"execute"},"options":[{"optionId":"allow_once","kind":"allow_once"},{"optionId":"reject_once","kind":"reject_once"}]}}`)
			// Wait for permission response on stdin.
			if sc.Scan() {
				// As OpenCode sends it: content is a list and rawOutput an object.
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"tc1","status":"in_progress","kind":"execute","title":"ls","rawInput":{"command":"ls"}}}}`)
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"tc1","status":"completed","title":"ls","content":[{"type":"content","content":{"type":"text","text":"README.md\n"}}],"rawOutput":{"output":"README.md\n","metadata":{"exit":0,"truncated":false}}}}}`)
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","toolCallId":"tc2","title":"read","kind":"read","status":"pending","rawInput":{"filePath":"/repo/missing.md"}}}}`)
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"tc2","status":"failed","title":"missing.md","rawOutput":"no such file"}}}`)
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ACP done."}}}}`)
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", string(env.ID))
			}
		case "session/cancel":
			return
		}
	}
}

func runHelperClaude() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var frame struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(sc.Bytes(), &frame) != nil {
			continue
		}
		if frame.Type == "user" {
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"foo.go"}}]}}`)
			fmt.Println(`{"type":"control_request","request_id":"cr_1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"foo.go"}}}`)
			if sc.Scan() {
				// Claude Code rejects an allow without the tool's input.
				var reply struct {
					Response struct {
						Response struct {
							Behavior     string         `json:"behavior"`
							UpdatedInput map[string]any `json:"updatedInput"`
						} `json:"response"`
					} `json:"response"`
				}
				_ = json.Unmarshal(sc.Bytes(), &reply)
				r := reply.Response.Response
				if r.Behavior != "allow" || r.UpdatedInput["file_path"] != "foo.go" {
					fmt.Printf(`{"type":"result","is_error":true,"result":%q}`+"\n", "bad permission reply: "+sc.Text())
					continue
				}
				fmt.Println(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"edited foo.go"}]}}`)
				fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"Claude done."}]}}`)
				fmt.Println(`{"type":"result","is_error":false}`)
			}
		}
	}
}

// runHelperClaudeStream streams its reply as partial messages, then sends
// the whole message, and leaves an approval open when the turn ends.
func runHelperClaudeStream() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		fmt.Println(`{"type":"control_request","request_id":"cr_stale","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"a.go"}}}`)
		var cut int
		if _, err := fmt.Sscan(os.Getenv("WADA_TEST_SPLIT"), &cut); err != nil {
			panic(err)
		}
		const answer = "Hello."
		for _, part := range []string{answer[:cut], answer[cut:]} {
			fmt.Printf(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":%q}}}`+"\n", part)
		}
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"Hello."}]}}`)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":" Bye."}]}}`)
		fmt.Println(`{"type":"result","is_error":false}`)
	}
}

// runHelperClaudeInterrupt starts a turn on every prompt and ends it only when
// it is interrupted.
func runHelperClaudeInterrupt() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var frame struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal(sc.Bytes(), &frame) != nil {
			continue
		}
		switch {
		case frame.Type == "user":
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`)
		case frame.Type == "control_request" && frame.Request.Subtype == "interrupt":
			fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`+"\n", frame.RequestID)
			fmt.Println(`{"type":"result","is_error":true,"subtype":"error_during_execution"}`)
		}
	}
}

// runHelperACPCancel answers each prompt only when it is cancelled.
func runHelperACPCancel() {
	sc := bufio.NewScanner(os.Stdin)
	var prompt json.RawMessage
	for sc.Scan() {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &env) != nil {
			continue
		}
		switch env.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}`+"\n", string(env.ID))
		case "session/new":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"acp_1"}}`+"\n", string(env.ID))
		case "session/prompt":
			prompt = env.ID
		case "session/cancel":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}`+"\n", string(prompt))
		}
	}
}

func runHelperCodex(args []string) {
	if len(args) < 2 || args[len(args)-2] != "--" {
		fmt.Println(`{"type":"item.completed","item":{"id":"m0","type":"agent_message","text":"prompt was not passed after --"}}`)
		fmt.Println(`{"type":"turn.completed"}`)
		return
	}
	isResume := false
	for _, a := range args {
		if a == "resume" {
			isResume = true
			break
		}
	}
	if !isResume {
		fmt.Println(`{"type":"thread.started","thread_id":"thr_abc"}`)
	}
	fmt.Println(`{"type":"item.started","item":{"id":"cmd1","type":"command_execution","command":"go test ./..."}}`)
	fmt.Println(`{"type":"item.completed","item":{"id":"cmd1","type":"command_execution","command":"go test ./...","aggregated_output":"PASS","exit_code":0,"status":"completed"}}`)
	if isResume {
		fmt.Println(`{"type":"item.completed","item":{"id":"m2","type":"agent_message","text":"Codex resumed."}}`)
	} else {
		fmt.Println(`{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Codex done."}}`)
	}
	fmt.Println(`{"type":"turn.completed"}`)
}

func helperOpts(t *testing.T, id, harnessKind string) SessionOptions {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return SessionOptions{
		SessionID: id,
		Directory: t.TempDir(),
		Mode:      "ask",
		Command:   exe,
		Args:      []string{"-test.run=TestHelperProcess"},
		Env:       append(os.Environ(), "WADA_TEST_HARNESS="+harnessKind),
	}
}

func TestACPAdapterStreamingAndPermissionReply(t *testing.T) {
	for _, prompt := range []string{"run bash", "two\nlines", "dữ liệu"} {
		t.Run(fmt.Sprint(prompt), func(t *testing.T) { checkACPAdapterStreamingAndPermissionReply(t, prompt) })
	}
}

func checkACPAdapterStreamingAndPermissionReply(t *testing.T, prompt string) {
	p := NewACPProvider(ACPConfig{ID: "acp-test", Name: "ACP Test"})
	sess, err := p.Start(t.Context(), helperOpts(t, "s_acp", "acp"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(t.Context(), prompt); err != nil {
		t.Fatal(err)
	}

	var gotText strings.Builder
	var succeeded bool
	finished := map[string]protocol.Tool{}
	deadline := time.After(5 * time.Second)
	for !succeeded {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case protocol.EventToolFinished:
				finished[ev.Tool.ID] = *ev.Tool
			case protocol.EventApprovalRequested:
				if ev.Approval == nil || ev.Approval.Kind != protocol.ToolShell {
					t.Fatalf("unexpected approval = %+v", ev.Approval)
				}
				if err := sess.Reply(t.Context(), ev.Approval.ID, protocol.DecisionOnce); err != nil {
					t.Fatal(err)
				}
			case protocol.EventTextDelta:
				gotText.WriteString(ev.Text.Delta)
			case protocol.EventTurnSucceeded:
				succeeded = true
			case protocol.EventTurnFailed:
				t.Fatalf("turn failed: %s", ev.Error)
			case protocol.EventTextStarted, protocol.EventTextEnded, protocol.EventToolStarted,
				protocol.EventToolCalled, protocol.EventInteractionRequested,
				protocol.EventTurnStarted, protocol.EventTurnInterrupted, protocol.EventModelChanged,
				protocol.EventSessionRenamed, protocol.EventSessionDeleted, protocol.EventModelsChanged,
				protocol.EventProviderAuth, protocol.EventWorkerUpdated, protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated, protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
			}
		case <-deadline:
			t.Fatal("timed out waiting for ACP turn")
		}
	}
	if gotText.String() != "ACP done." {
		t.Fatalf("text = %q, want %q", gotText.String(), "ACP done.")
	}
	if got := finished["tc1"]; got.Status != "completed" || got.Command != "ls" || !slices.Equal(got.Output, []string{"README.md\n"}) {
		t.Fatalf("tc1 finished = %+v, want completed ls with its content", got)
	}
	if got := finished["tc2"]; got.Status != "failed" || got.Command != "/repo/missing.md" || !slices.Equal(got.Output, []string{"no such file"}) {
		t.Fatalf("tc2 finished = %+v, want failed /repo/missing.md with its raw output", got)
	}
}

func TestClaudeAdapterStreamingAndControlReply(t *testing.T) {
	p := NewClaudeProvider(ClaudeConfig{ID: "claude-test", Name: "Claude Test"})
	sess, err := p.Start(t.Context(), helperOpts(t, "s_claude", "claude"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(t.Context(), "edit foo.go"); err != nil {
		t.Fatal(err)
	}

	var gotText strings.Builder
	var succeeded bool
	deadline := time.After(5 * time.Second)
	for !succeeded {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case protocol.EventApprovalRequested:
				if ev.Approval == nil || ev.Approval.Kind != protocol.ToolEdit {
					t.Fatalf("unexpected approval = %+v", ev.Approval)
				}
				if err := sess.Reply(t.Context(), ev.Approval.ID, protocol.DecisionOnce); err != nil {
					t.Fatal(err)
				}
			case protocol.EventTextDelta:
				gotText.WriteString(ev.Text.Delta)
			case protocol.EventTurnSucceeded:
				succeeded = true
			case protocol.EventTurnFailed:
				t.Fatalf("turn failed: %s", ev.Error)
			case protocol.EventTextStarted, protocol.EventTextEnded, protocol.EventToolStarted,
				protocol.EventToolCalled, protocol.EventToolFinished, protocol.EventInteractionRequested,
				protocol.EventTurnStarted, protocol.EventTurnInterrupted, protocol.EventModelChanged,
				protocol.EventSessionRenamed, protocol.EventSessionDeleted, protocol.EventModelsChanged,
				protocol.EventProviderAuth, protocol.EventWorkerUpdated, protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated, protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
			}
		case <-deadline:
			t.Fatal("timed out waiting for Claude turn")
		}
	}
	if gotText.String() != "Claude done." {
		t.Fatalf("text = %q, want %q", gotText.String(), "Claude done.")
	}
}

func TestClaudeStreamedTextIsNotRepeatedAndApprovalsEndWithTheTurn(t *testing.T) {
	for _, cut := range []int{1, 3, 5} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) { checkClaudeStreamedTextIsNotRepeatedAndApprovalsEndWithTheTurn(t, cut) })
	}
}

func checkClaudeStreamedTextIsNotRepeatedAndApprovalsEndWithTheTurn(t *testing.T, cut int) {
	t.Setenv("WADA_TEST_SPLIT", fmt.Sprint(cut))
	sess, err := NewClaudeProvider(ClaudeConfig{ID: "c"}).Start(t.Context(), helperOpts(t, "s_stream", "claude-stream"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Send(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-sess.Events():
			switch ev.Kind {
			case protocol.EventTextDelta:
				texts[ev.Text.Message] += ev.Text.Delta
			case protocol.EventTurnSucceeded:
				done = true
			case protocol.EventTurnFailed:
				t.Fatalf("turn failed: %s", ev.Error)
			case protocol.EventTextStarted, protocol.EventTextEnded, protocol.EventToolStarted,
				protocol.EventToolCalled, protocol.EventToolFinished, protocol.EventApprovalRequested,
				protocol.EventInteractionRequested, protocol.EventTurnStarted, protocol.EventTurnInterrupted,
				protocol.EventModelChanged, protocol.EventSessionRenamed, protocol.EventSessionDeleted,
				protocol.EventModelsChanged, protocol.EventProviderAuth, protocol.EventWorkerUpdated,
				protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated, protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
			}
		case <-deadline:
			t.Fatal("timed out waiting for the turn")
		}
	}
	if texts["claude_msg_1"] != "Hello." || texts["claude_msg_2"] != " Bye." {
		t.Fatalf("texts = %q", texts)
	}
	if err := sess.Reply(t.Context(), "cr_stale", protocol.DecisionOnce); err == nil {
		t.Fatal("an approval of a finished turn could still be answered")
	}
}

func TestHarnessProcessKeepsTheDaemonEnvironment(t *testing.T) {
	for _, extras := range []int{0, 1, 5} {
		t.Run(fmt.Sprint(extras), func(t *testing.T) { checkHarnessProcessKeepsTheDaemonEnvironment(t, extras) })
	}
}

func checkHarnessProcessKeepsTheDaemonEnvironment(t *testing.T, extras int) {
	opts := helperOpts(t, "s_env", "claude-env")
	// Only the extra variables, as a profile's env arrives.
	opts.Env = []string{"WADA_TEST_HARNESS=claude-env"}
	for i := range extras {
		opts.Env = append(opts.Env, fmt.Sprintf("EXTRA_%d=x", i))
	}
	sess, err := NewClaudeProvider(ClaudeConfig{ID: "c"}).Start(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Send(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sess.Events():
			if ev.Kind == protocol.EventTurnFailed {
				if want := os.Getenv("HOME"); ev.Error != want {
					t.Fatalf("HOME in the harness = %q, want %q", ev.Error, want)
				}
				return
			}
			if ev.Kind == protocol.EventTurnSucceeded {
				t.Fatal("helper did not report its HOME")
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
}

func TestClaudeMCPConfigFileIsPrivate(t *testing.T) {
	for _, token := range []string{"tok", "with spaces", "unicode-é"} {
		t.Run(fmt.Sprint(token), func(t *testing.T) {
			m := MCPServer{Name: "wada", URL: "http://127.0.0.1:1/mcp", Token: token}
			path, err := writeClaudeMCPConfig(m)
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(path)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != claudeMCPConfig(m) {
				t.Fatalf("file = %q, %v", data, err)
			}
		})
	}
}

func TestCodexAdapterTurnAndResume(t *testing.T) {
	p := NewCodexProvider(CodexConfig{ID: "codex-test", Name: "Codex Test"})
	sess, err := p.Start(t.Context(), helperOpts(t, "s_codex", "codex"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	runTurn := func(prompt, want string) {
		if err := sess.Send(t.Context(), prompt); err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-sess.Events():
				switch ev.Kind {
				case protocol.EventTextDelta:
					text.WriteString(ev.Text.Delta)
				case protocol.EventTurnSucceeded:
					if text.String() != want {
						t.Fatalf("got %q, want %q", text.String(), want)
					}
					return
				case protocol.EventTurnFailed:
					t.Fatalf("turn failed: %s", ev.Error)
				case protocol.EventTextStarted, protocol.EventTextEnded, protocol.EventToolStarted,
					protocol.EventToolCalled, protocol.EventToolFinished, protocol.EventApprovalRequested,
					protocol.EventInteractionRequested, protocol.EventTurnStarted, protocol.EventTurnInterrupted,
					protocol.EventModelChanged, protocol.EventSessionRenamed, protocol.EventSessionDeleted,
					protocol.EventModelsChanged, protocol.EventProviderAuth, protocol.EventWorkerUpdated,
					protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated, protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
				}
			case <-deadline:
				t.Fatal("timed out waiting for Codex turn")
			}
		}
	}

	runTurn("first", "Codex done.")
	for _, prompt := range []string{"--second -m o3", "--", "-", "--json", "-x with spaces"} {
		runTurn(prompt, "Codex resumed.")
	}
}

func TestManagedProcessKillCancelsHangingProcessTree(t *testing.T) {
	for _, grace := range []time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond} {
		t.Run(fmt.Sprint(grace), func(t *testing.T) { checkManagedProcessKillCancelsHangingProcessTree(t, grace) })
	}
}

func checkManagedProcessKillCancelsHangingProcessTree(t *testing.T, grace time.Duration) {
	setAbortGrace(t, grace)
	p := NewClaudeProvider(ClaudeConfig{ID: "hang", Name: "Hang"})
	sess, err := p.Start(t.Context(), helperOpts(t, "s_hang", "hang"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(t.Context(), "hang forever"); err != nil {
		t.Fatal(err)
	}
	if err := sess.Abort(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sess.Events():
			if ev.Kind == protocol.EventTurnInterrupted {
				_ = sess.Close()
				return
			}
		case <-deadline:
			_ = sess.Close()
			t.Fatal("expected TurnInterrupted after Abort")
		}
	}
}

func setAbortGrace(t *testing.T, d time.Duration) {
	t.Helper()
	prev := abortGrace
	abortGrace = d
	t.Cleanup(func() { abortGrace = prev })
}

// waitFor returns the first event of kind, failing on a failed turn or timeout.
func waitFor(t *testing.T, sess Session, kind protocol.EventKind) protocol.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-sess.Events():
			if !ok {
				t.Fatalf("events closed waiting for %s", kind)
			}
			if ev.Kind == kind {
				return ev
			}
			if ev.Kind == protocol.EventTurnFailed {
				t.Fatalf("turn failed waiting for %s: %s", kind, ev.Error)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
}

func TestAbortInterruptsTurnAndKeepsSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(*testing.T) (Session, error)
	}{
		{"claude", func(t *testing.T) (Session, error) {
			return NewClaudeProvider(ClaudeConfig{ID: "c"}).Start(t.Context(), helperOpts(t, "s_ci", "claude-interrupt"))
		}},
		{"acp", func(t *testing.T) (Session, error) {
			return NewACPProvider(ACPConfig{ID: "a"}).Start(t.Context(), helperOpts(t, "s_ac", "acp-cancel"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, err := tc.start(t)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			for turn := range 2 {
				if err := sess.Send(t.Context(), "work"); err != nil {
					t.Fatalf("send %d: %v", turn, err)
				}
				waitFor(t, sess, protocol.EventTurnStarted)
				if err := sess.Abort(t.Context()); err != nil {
					t.Fatal(err)
				}
				waitFor(t, sess, protocol.EventTurnInterrupted)
			}
		})
	}
}

func TestSendOnClosedSessionIsNotSent(t *testing.T) {
	sess, err := NewClaudeProvider(ClaudeConfig{ID: "c"}).Start(t.Context(), helperOpts(t, "s_closed", "claude"))
	if err != nil {
		t.Fatal(err)
	}
	_ = sess.Close()
	if err := sess.Send(t.Context(), "hi"); !errors.Is(err, ErrNotSent) {
		t.Fatalf("Send after Close = %v, want ErrNotSent", err)
	}
}

func TestACPHandshakeTimesOut(t *testing.T) {
	for _, timeout := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond} {
		t.Run(fmt.Sprint(timeout), func(t *testing.T) { checkACPHandshakeTimesOut(t, timeout) })
	}
}

func checkACPHandshakeTimesOut(t *testing.T, timeout time.Duration) {
	prev := acpHandshakeTimeout
	acpHandshakeTimeout = timeout
	t.Cleanup(func() { acpHandshakeTimeout = prev })
	start := time.Now()
	_, err := NewACPProvider(ACPConfig{ID: "a"}).Start(t.Context(), helperOpts(t, "s_hs", "hang"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("handshake took %v", time.Since(start))
	}
}

func TestClaudeArgsSkipPermissionsOnlyInFullMode(t *testing.T) {
	full := strings.Join(claudeArgs("full"), " ")
	if !strings.Contains(full, "--permission-mode bypassPermissions") || strings.Contains(full, "--permission-prompt-tool") {
		t.Fatalf("full mode args = %s", full)
	}
	ask := strings.Join(claudeArgs("ask"), " ")
	if !strings.Contains(ask, "--permission-prompt-tool stdio") || strings.Contains(ask, "bypassPermissions") {
		t.Fatalf("ask mode args = %s", ask)
	}
}

func TestACPPermissionOptionUsesOfferedIDs(t *testing.T) {
	w := acpPermissionWait{allowAll: "yes-forever", rejectAll: "never"}
	cases := map[protocol.Decision]string{
		protocol.DecisionOnce:   "yes-forever",
		protocol.DecisionAlways: "yes-forever",
		protocol.DecisionReject: "never",
	}
	for d, want := range cases {
		if got := w.option(d); got != want {
			t.Errorf("option(%s) = %q, want %q", d, got, want)
		}
	}
	if got := (acpPermissionWait{rejectOnce: "no"}).option(protocol.DecisionOnce); got != "" {
		t.Errorf("allow with no allow option = %q, want none", got)
	}
}

func TestClaudeReplyKeepsTheRequestOnAnUnknownDecision(t *testing.T) {
	s := &claudeSession{pending: map[string]claudePermission{"cr_1": {}}}
	if err := s.Reply(t.Context(), "cr_1", protocol.Decision("allow")); err == nil {
		t.Fatal("an unknown decision was accepted")
	}
	if _, ok := s.pending["cr_1"]; !ok {
		t.Fatal("an unknown decision dropped the pending request")
	}
}

func TestMCPServerArguments(t *testing.T) {
	m := MCPServer{Name: "wada", URL: "http://127.0.0.1:1/mcp", Token: "tok"}
	var cfg struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(claudeMCPConfig(m)), &cfg); err != nil {
		t.Fatal(err)
	}
	if s := cfg.MCPServers["wada"]; s.Type != "http" || s.URL != m.URL || s.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("claude --mcp-config = %+v", cfg)
	}
	got := strings.Join(codexMCPArgs(m), " ")
	if got != `-c mcp_servers.wada.url="http://127.0.0.1:1/mcp" -c mcp_servers.wada.bearer_token_env_var="WADA_MCP_TOKEN"` {
		t.Fatalf("codex args = %s", got)
	}
	if n := len(acpMCPServers(json.RawMessage(`{"agentCapabilities":{}}`), &m)); n != 0 {
		t.Fatalf("an agent without HTTP MCP got %d servers", n)
	}
	servers := acpMCPServers(json.RawMessage(`{"agentCapabilities":{"mcpCapabilities":{"http":true}}}`), &m)
	if b, _ := json.Marshal(servers); !strings.Contains(string(b), `"type":"http"`) || !strings.Contains(string(b), `"value":"Bearer tok"`) {
		t.Fatalf("acp mcpServers = %s", b)
	}
}

// 6785bcd: check every subset of offered ACP option kinds.
func TestACPOptionSubsets(t *testing.T) {
	for mask := range 16 {
		w := acpPermissionWait{}
		for i, field := range []*string{&w.allowOnce, &w.allowAll, &w.rejectOnce, &w.rejectAll} {
			if mask&(1<<i) != 0 {
				*field = []string{"once", "always", "no", "never"}[i]
			}
		}
		for decision, priority := range map[protocol.Decision][2]string{
			protocol.DecisionOnce:   {w.allowOnce, w.allowAll},
			protocol.DecisionAlways: {w.allowAll, w.allowOnce},
			protocol.DecisionReject: {w.rejectOnce, w.rejectAll},
			"unknown":               {},
		} {
			want := priority[0]
			if want == "" {
				want = priority[1]
			}
			if got := w.option(decision); got != want {
				t.Fatalf("mask %04b decision %s selected %q, want %q", mask, decision, got, want)
			}
		}
	}
}

// 8af3251, 1ad8438: the actual command and list content survive translation.
func FuzzACPToolResult(f *testing.F) {
	f.Add("ls", "first", "second", true)
	f.Add("", "", "", false)
	f.Fuzz(func(t *testing.T, command, a, b string, failed bool) {
		enc := func(v any) json.RawMessage {
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		if !utf8.ValidString(command) || !utf8.ValidString(a) || !utf8.ValidString(b) {
			return
		}
		if got := acpToolCommand(enc(map[string]string{"command": command})); got != command {
			t.Fatalf("command %q", got)
		}
		var items []any
		var want []string
		for _, part := range []string{a, b} {
			items = append(items, map[string]any{"type": "content", "content": map[string]string{"type": "text", "text": part}})
			if part != "" {
				want = append(want, part)
			}
		}
		if len(want) == 0 {
			want = []string{"fallback"}
		}
		status := "completed"
		if failed {
			status = "failed"
		}
		ev := acpToolFinished("id", "name", "shell", status, enc(items), enc("fallback"))
		if ev.Kind != protocol.EventToolFinished || ev.Tool.ID != "id" || ev.Tool.Status != status || !slices.Equal(ev.Tool.Output, want) {
			t.Fatalf("wrong result %+v", ev.Tool)
		}
	})
}

type replyBuffer struct{ strings.Builder }

func (*replyBuffer) Close() error { return nil }

func TestClaudeDecisionMatrix(t *testing.T) {
	for _, decision := range []protocol.Decision{"", "unexpected", protocol.DecisionOnce, protocol.DecisionAlways, protocol.DecisionReject} {
		for _, suggested := range []bool{false, true} {
			for _, hasInput := range []bool{false, true} {
				var sink replyBuffer
				var req claudePermission
				if suggested {
					req.suggestions = json.RawMessage(`[{"type":"addRules"}]`)
				}
				if hasInput {
					req.input = map[string]any{"command": "example"}
				}
				s := claudeSession{proc: &ManagedProcess{Stdin: &sink}, pending: map[string]claudePermission{"id": req}}
				err := s.Reply(t.Context(), "id", decision)
				valid := decision == protocol.DecisionOnce || decision == protocol.DecisionAlways || decision == protocol.DecisionReject
				_, pending := s.pending["id"]
				if (err == nil) != valid || pending == valid {
					t.Fatalf("%q consumed wrong request", decision)
				}
				if !valid {
					if sink.Len() != 0 {
						t.Fatal("invalid reply sent")
					}
					continue
				}
				var frame struct {
					Response struct {
						Response struct {
							Behavior, Message  string
							UpdatedInput       map[string]any
							UpdatedPermissions json.RawMessage
						}
					}
				}
				if err := json.Unmarshal([]byte(sink.String()), &frame); err != nil {
					t.Fatal(err)
				}
				result := frame.Response.Response
				if decision == protocol.DecisionReject {
					if result.Behavior != "deny" || result.Message == "" || result.UpdatedInput != nil {
						t.Fatal("invalid rejection")
					}
				} else if result.Behavior != "allow" || result.UpdatedInput == nil || len(result.UpdatedInput) != len(req.input) || result.UpdatedInput["command"] != req.input["command"] {
					t.Fatal("input changed")
				}
				if (result.UpdatedPermissions != nil) != (suggested && decision == protocol.DecisionAlways) {
					t.Fatal("wrong permission scope")
				}
				before := sink.Len()
				if s.Reply(t.Context(), "id", decision) == nil || sink.Len() != before {
					t.Fatal("repeated reply")
				}
			}
		}
	}
}
