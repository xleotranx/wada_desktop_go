package harness

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"wada-desktop-go/internal/protocol"
)

//go:embed pi_bridge.js
var piBridge string

const (
	piReadyCommand = "wada-harness-ready"
	piStartupHint  = "install Pi Coding Agent 1.1.0 or later on the daemon host and check pi --version"
)

type piProvider struct{}

func (piProvider) Info() protocol.HarnessInfo {
	return protocol.HarnessInfo{
		ID:          "pi",
		Name:        "Pi Coding Agent",
		Kind:        protocol.HarnessPi,
		Binary:      "pi",
		Description: "Pi CLI in RPC mode, using Pi's configured models and credentials.",
	}
}

func (p piProvider) Start(ctx context.Context, opts SessionOptions) (Session, error) {
	for _, arg := range opts.Args {
		flag, _, _ := strings.Cut(arg, "=")
		if flag == "-e" || flag == "--extension" {
			return nil, errors.New("custom extensions are unsupported in Wada Pi sessions")
		}
	}
	startup, cancelStartup := context.WithTimeout(ctx, 30*time.Second)
	defer cancelStartup()
	if err := startup.Err(); err != nil {
		return nil, err
	}
	bridgeDir, err := writePiBridge(opts)
	if err != nil {
		return nil, err
	}
	bin := p.Info().Binary
	if opts.Command != "" {
		bin = opts.Command
	}
	// Resolve PATH shims before handing the command to the process launcher.
	if filepath.Base(bin) == bin {
		if resolved, err := exec.LookPath(bin); err == nil {
			bin = resolved
		}
	}
	// Pi's RPC protocol cannot associate extension-started runs with the
	// prompt that launched them. Load only the bridge and its MCP support.
	args := []string{
		"--mode", "rpc", "--no-session", "--no-approve", "--no-extensions",
		"--extension", "builtin:mcp", "--extension", filepath.Join(bridgeDir, "bridge.js"),
	}
	args = append(slices.Clone(opts.Args), args...)
	proc, err := StartProcess(context.Background(), opts.Directory, bin, args, opts.Env)
	if err != nil {
		_ = os.RemoveAll(bridgeDir)
		return nil, fmt.Errorf("start Pi: %w (%s)", err, piStartupHint)
	}
	sctx, cancel := context.WithCancel(context.Background())
	s := &piSession{
		id: opts.SessionID, proc: proc, ctx: sctx, cancel: cancel,
		events: make(chan protocol.Event, 128),
		ready:  make(chan error, 1), done: make(chan struct{}),
	}
	go func() { _, _ = io.Copy(io.Discard, proc.Stderr) }()
	go s.readLoop(bridgeDir)
	if err := s.write(piCommand{Type: "get_commands", ID: "wada-ready"}); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("check Pi RPC startup: %w (%s)", err, piStartupHint)
	}
	select {
	case err = <-s.ready:
	case <-proc.Done():
		err = errors.New("process exited during startup")
	case <-startup.Done():
		err = startup.Err()
	}
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("initialize Pi RPC: %w (%s)", err, piStartupHint)
	}
	return s, nil
}

// Keep MCP tokens in a private config file. Pi may cache the compiled
// extension, and commands it runs may inherit its environment.
func writePiBridge(opts SessionOptions) (string, error) {
	cfg := struct {
		Ask      bool                `json:"ask"`
		MCP      map[string]string   `json:"mcp,omitempty"`
		ExtraMCP []map[string]string `json:"extraMcp,omitempty"`
	}{Ask: opts.Mode != "full"}
	if opts.MCP != nil {
		cfg.MCP = map[string]string{"name": opts.MCP.Name, "url": opts.MCP.URL, "token": opts.MCP.Token}
	}
	for _, m := range opts.ExtraMCP {
		if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.URL) == "" {
			continue
		}
		entry := map[string]string{"name": m.Name, "url": m.URL}
		if m.Token != "" {
			entry["token"] = m.Token
		}
		cfg.ExtraMCP = append(cfg.ExtraMCP, entry)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "wada-pi-*")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "bridge.js"), []byte(piBridge), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

type piSession struct {
	id     string
	proc   *ManagedProcess
	ctx    context.Context
	cancel context.CancelFunc
	events chan protocol.Event
	ready  chan error
	done   chan struct{}

	// Serialize commands (including the decision to send one) independently of
	// the reader, which can finish a turn while a write is in progress.
	writeMu   sync.Mutex
	mu        sync.Mutex
	closed    bool
	nextTurn  uint64
	turn      *piTurn
	closeOnce sync.Once
}

type piTurn struct {
	id        string
	done      chan struct{}
	started   bool
	stopping  bool
	approvals map[string]struct{}
}

type piCommand struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	Message   string `json:"message,omitempty"`
	Confirmed *bool  `json:"confirmed,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

func (s *piSession) write(cmd piCommand) error {
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	_, err = s.proc.Stdin.Write(append(data, '\n'))
	return err
}

func (s *piSession) Send(ctx context.Context, text string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("%w: Pi session is closed", ErrNotSent)
	}
	if s.turn != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: Pi session is already busy", ErrNotSent)
	}
	s.nextTurn++
	turn := &piTurn{id: fmt.Sprintf("prompt-%d", s.nextTurn), done: make(chan struct{}), approvals: map[string]struct{}{}}
	s.turn = turn
	s.emit(protocol.Event{Kind: protocol.EventTurnStarted})
	s.mu.Unlock()
	if err := s.write(piCommand{Type: "prompt", ID: turn.id, Message: text}); err != nil {
		_ = s.proc.Kill()
		return fmt.Errorf("send Pi prompt: %w", err)
	}
	return nil
}

func (s *piSession) Abort(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.writeMu.Lock()
	s.mu.Lock()
	turn := s.turn
	if turn == nil || s.closed {
		s.mu.Unlock()
		s.writeMu.Unlock()
		return nil
	}
	abortStartedTurn := turn.started && !turn.stopping
	turn.stopping = true
	approvals := turn.approvals
	turn.approvals = nil
	s.mu.Unlock()

	if abortStartedTurn {
		s.sendAbort(turn)
	}
	for id := range approvals {
		if err := s.write(piCommand{Type: "extension_ui_response", ID: id, Cancelled: true}); err != nil {
			_ = s.proc.Kill()
			break
		}
	}
	s.writeMu.Unlock()

	timer := time.NewTimer(abortGrace)
	defer timer.Stop()
	select {
	case <-turn.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.turn == turn {
			s.closed = true
			return s.proc.Kill()
		}
		return nil
	}
}

// Pi acknowledges abort during prompt preparation without cancelling the
// upcoming run. Defer the command until Pi emits the first agent_start.
func (s *piSession) markStarted(turn *piTurn) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if s.turn != turn || turn.started || s.closed {
		s.mu.Unlock()
		return
	}
	turn.started = true
	stopping := turn.stopping
	s.mu.Unlock()
	if stopping {
		s.sendAbort(turn)
	}
}

// sendAbort requires writeMu.
func (s *piSession) sendAbort(turn *piTurn) {
	if err := s.write(piCommand{Type: "abort", ID: turn.id + "-abort"}); err != nil {
		_ = s.proc.Kill()
	}
}

func (s *piSession) Reply(ctx context.Context, id string, decision protocol.Decision) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var confirmed bool
	switch decision {
	case protocol.DecisionOnce:
		confirmed = true
	case protocol.DecisionAlways:
		return errors.New("approval decision \"always\" is unsupported by Pi")
	case protocol.DecisionReject:
	default:
		return fmt.Errorf("unknown approval decision %q", decision)
	}
	s.mu.Lock()
	found := false
	if turn := s.turn; turn != nil {
		_, found = turn.approvals[id]
		delete(turn.approvals, id)
	}
	s.mu.Unlock()
	if !found {
		return errors.New("approval request not found in the Pi session")
	}
	if err := s.write(piCommand{Type: "extension_ui_response", ID: id, Confirmed: &confirmed}); err != nil {
		_ = s.proc.Kill()
		return err
	}
	return nil
}

func (s *piSession) Events() <-chan protocol.Event { return s.events }

func (s *piSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		_ = s.proc.Stdin.Close()
		_ = s.proc.Kill()
		<-s.done
	})
	return nil
}

func (s *piSession) emit(ev protocol.Event) {
	ev.Session = s.id
	select {
	case s.events <- ev:
	case <-s.ctx.Done():
	}
}

func (s *piSession) finish(turn *piTurn, ev protocol.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if turn == nil || s.turn != turn {
		return
	}
	if turn.stopping && s.closed {
		ev = protocol.Event{Kind: protocol.EventTurnInterrupted}
	}
	s.emit(ev)
	close(turn.done)
	s.turn = nil
}

type piContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type piRecord struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Data    struct {
		Disposition string `json:"disposition"`
		Commands    []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"commands"`
	} `json:"data"`
	Message json.RawMessage `json:"message"`
	Update  struct {
		Type         string `json:"type"`
		ContentIndex int    `json:"contentIndex"`
		Delta        string `json:"delta"`
	} `json:"assistantMessageEvent"`
	ToolCallID string                     `json:"toolCallId"`
	ToolName   string                     `json:"toolName"`
	Args       map[string]json.RawMessage `json:"args"`
	Result     struct {
		Content []piContent `json:"content"`
	} `json:"result"`
	IsError bool   `json:"isError"`
	Aborted bool   `json:"aborted"`
	Method  string `json:"method"`
	Title   string `json:"title"`
}

type piMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
}

func (s *piSession) readLoop(bridgeDir string) {
	defer close(s.done)
	defer close(s.events)
	defer os.RemoveAll(bridgeDir)
	scanner := bufio.NewScanner(s.proc.Stdout)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	stream := piStream{session: s}
	for scanner.Scan() {
		var rec piRecord
		if json.Unmarshal(scanner.Bytes(), &rec) == nil {
			stream.handle(rec)
		}
	}
	s.mu.Lock()
	s.closed = true
	turn := s.turn
	s.mu.Unlock()
	_ = s.proc.Kill()
	_ = s.proc.Wait()
	s.finish(turn, protocol.Event{Kind: protocol.EventTurnFailed, Error: "Pi RPC stream closed unexpectedly"})
}

type piStream struct {
	session    *piSession
	msgSeq     uint64
	messageID  string
	streamed   map[int]bool
	turnResult piMessage
}

func (p *piStream) handle(rec piRecord) {
	s := p.session
	if rec.Type == "response" && rec.ID == "wada-ready" && rec.Command == "get_commands" {
		err := errors.New("required Wada RPC extension did not load")
		if rec.Success {
			for _, command := range rec.Data.Commands {
				if command.Name == piReadyCommand && command.Source == "extension" {
					err = nil
					break
				}
			}
		}
		select {
		case s.ready <- err:
		default:
		}
		return
	}
	s.mu.Lock()
	turn := s.turn
	s.mu.Unlock()
	if rec.Type == "extension_ui_request" {
		s.handleDialog(turn, rec)
		return
	}
	if turn == nil {
		return
	}
	switch rec.Type {
	case "response":
		if rec.Command != "prompt" || rec.ID != turn.id {
			return
		}
		switch {
		case !rec.Success:
			msg := rec.Error
			if msg == "" {
				msg = "Pi rejected the prompt"
			}
			s.finish(turn, protocol.Event{Kind: protocol.EventTurnFailed, Error: msg})
		case rec.Data.Disposition == "handled":
			s.finish(turn, protocol.Event{Kind: protocol.EventTurnSucceeded})
		}
	case "agent_start":
		p.turnResult = piMessage{}
		s.markStarted(turn)
	case "message_start":
		var msg piMessage
		if json.Unmarshal(rec.Message, &msg) == nil && msg.Role == "assistant" {
			p.msgSeq++
			p.messageID = fmt.Sprintf("pi_msg_%d", p.msgSeq)
			p.streamed = make(map[int]bool)
		}
	case "message_update":
		if rec.Update.Type == "text_delta" && p.messageID != "" && rec.Update.Delta != "" {
			p.streamed[rec.Update.ContentIndex] = true
			s.emit(protocol.Event{Kind: protocol.EventTextDelta, Text: &protocol.TextEvent{
				Message: p.messageID, Ordinal: rec.Update.ContentIndex, Delta: rec.Update.Delta,
			}})
		}
	case "message_end":
		p.endMessage(rec.Message)
	case "tool_execution_start", "tool_execution_end":
		s.emit(piToolEvent(rec))
	case "agent_settled":
		switch {
		case rec.Aborted || p.turnResult.StopReason == "aborted":
			s.finish(turn, protocol.Event{Kind: protocol.EventTurnInterrupted})
		case p.turnResult.StopReason == "error":
			msg := p.turnResult.ErrorMessage
			if msg == "" {
				msg = "Pi turn failed"
			}
			s.finish(turn, protocol.Event{Kind: protocol.EventTurnFailed, Error: msg})
		default:
			s.finish(turn, protocol.Event{Kind: protocol.EventTurnSucceeded})
		}
	}
}

func (p *piStream) endMessage(raw json.RawMessage) {
	var msg piMessage
	if json.Unmarshal(raw, &msg) != nil || msg.Role != "assistant" {
		return
	}
	p.turnResult = msg
	if p.messageID == "" {
		p.msgSeq++
		p.messageID = fmt.Sprintf("pi_msg_%d", p.msgSeq)
	}
	var content []piContent
	_ = json.Unmarshal(msg.Content, &content)
	for i, block := range content {
		if block.Type != "text" || block.Text == "" {
			continue
		}
		if !p.streamed[i] {
			p.session.emit(protocol.Event{Kind: protocol.EventTextDelta, Text: &protocol.TextEvent{
				Message: p.messageID, Ordinal: i, Delta: block.Text,
			}})
		}
		p.session.emit(protocol.Event{Kind: protocol.EventTextEnded, Text: &protocol.TextEvent{
			Message: p.messageID, Ordinal: i, Text: block.Text,
		}})
	}
	p.messageID = ""
	p.streamed = nil
}

func piToolEvent(rec piRecord) protocol.Event {
	tool := &protocol.Tool{
		ID: rec.ToolCallID, Name: rec.ToolName, Kind: normalizeToolKind(rec.ToolName),
	}
	if rec.Type == "tool_execution_start" {
		tool.Status = "running"
		_ = json.Unmarshal(rec.Args["command"], &tool.Command)
		if tool.Command == "" {
			_ = json.Unmarshal(rec.Args["path"], &tool.Command)
		}
		return protocol.Event{Kind: protocol.EventToolCalled, Tool: tool}
	}
	tool.Status = "completed"
	if rec.IsError {
		tool.Status = "failed"
	}
	for _, block := range rec.Result.Content {
		if block.Type == "text" {
			tool.Output = append(tool.Output, block.Text)
		}
	}
	return protocol.Event{Kind: protocol.EventToolFinished, Tool: tool}
}

func (s *piSession) handleDialog(turn *piTurn, rec piRecord) {
	if rec.ID == "" {
		return
	}
	switch rec.Method {
	case "confirm", "select", "input", "editor":
	default:
		return
	}
	name, approval := strings.CutPrefix(rec.Title, "Wada tool approval: ")
	s.mu.Lock()
	if approval && rec.Method == "confirm" && turn != nil && s.turn == turn && !turn.stopping {
		turn.approvals[rec.ID] = struct{}{}
		s.mu.Unlock()
		var input string
		_ = json.Unmarshal(rec.Message, &input)
		s.emit(protocol.Event{Kind: protocol.EventApprovalRequested, Approval: &protocol.Approval{
			Session: s.id, ID: rec.ID, Kind: normalizeToolKind(name), Action: name,
			Resources: piApprovalResources(name, input), NoAlways: true,
		}})
		return
	}
	s.mu.Unlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.write(piCommand{Type: "extension_ui_response", ID: rec.ID, Cancelled: true}); err != nil {
		_ = s.proc.Kill()
	}
}

func piApprovalResources(name, input string) []string {
	var args struct {
		Command string `json:"command"`
		Path    string `json:"path"`
	}
	if json.Unmarshal([]byte(input), &args) == nil {
		switch name {
		case "bash":
			if args.Command != "" {
				return []string{args.Command}
			}
		case "edit", "write":
			if args.Path != "" {
				return []string{args.Path}
			}
		}
	}
	if input == "" {
		return nil
	}
	return []string{input}
}
