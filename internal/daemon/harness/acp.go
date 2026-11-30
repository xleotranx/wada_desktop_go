package harness

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wada-desktop-go/internal/protocol"
)

// ACPConfig configures a generic Agent Client Protocol (ACP) stdio JSON-RPC provider.
type ACPConfig struct {
	ID          string
	Name        string
	Binary      string
	Args        []string
	Env         []string
	Description string
}

// acpHandshakeTimeout bounds initialize and session/new, so an agent that never
// answers fails the spawn instead of hanging it.
var acpHandshakeTimeout = 30 * time.Second

type ACPProvider struct {
	cfg ACPConfig
}

// NewACPProvider returns a Provider communicating over ACP stdio JSON-RPC 2.0.
func NewACPProvider(cfg ACPConfig) *ACPProvider {
	return &ACPProvider{cfg: cfg}
}

func (p *ACPProvider) Info() protocol.HarnessInfo {
	return protocol.HarnessInfo{
		ID:          p.cfg.ID,
		Name:        p.cfg.Name,
		Kind:        protocol.HarnessACP,
		Binary:      p.cfg.Binary,
		Description: p.cfg.Description,
	}
}

type acpPermissionWait struct {
	rawID      json.RawMessage
	allowOnce  string
	allowAll   string
	rejectOnce string
	rejectAll  string
}

// option is the optionId the agent offered for decision, preferring the
// narrowest kind, or "" when it offered none that fits.
func (w acpPermissionWait) option(decision protocol.Decision) string {
	var choices []string
	switch decision {
	case protocol.DecisionOnce:
		choices = []string{w.allowOnce, w.allowAll}
	case protocol.DecisionAlways:
		choices = []string{w.allowAll, w.allowOnce}
	case protocol.DecisionReject:
		choices = []string{w.rejectOnce, w.rejectAll}
	}
	for _, c := range choices {
		if c != "" {
			return c
		}
	}
	return ""
}

type acpSession struct {
	id           string
	acpSessionID string
	proc         *ManagedProcess
	events       chan protocol.Event

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	writeMu   sync.Mutex
	mu        sync.Mutex
	nextID    atomic.Int64
	activeReq string
	pending   map[string]acpPermissionWait
	closed    bool
	closeOnce sync.Once
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorObj    `json:"error,omitempty"`
}

type rpcErrorObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *ACPProvider) Start(ctx context.Context, opts SessionOptions) (Session, error) {
	bin := p.cfg.Binary
	if opts.Command != "" {
		bin = opts.Command
	}
	args := slices.Clone(p.cfg.Args)
	if len(opts.Args) > 0 {
		args = slices.Clone(opts.Args)
	}
	env := append(slices.Clone(p.cfg.Env), opts.Env...)
	sctx, cancel := context.WithCancel(context.Background())
	proc, err := StartProcess(sctx, opts.Directory, bin, args, env)
	if err != nil {
		cancel()
		return nil, err
	}

	s := &acpSession{
		id:      opts.SessionID,
		proc:    proc,
		events:  make(chan protocol.Event, 128),
		ctx:     sctx,
		cancel:  cancel,
		pending: map[string]acpPermissionWait{},
	}
	s.nextID.Store(2)

	reader := bufio.NewReaderSize(proc.Stdout, 64<<10)
	hctx, hcancel := context.WithTimeout(ctx, acpHandshakeTimeout)
	err = s.handshake(hctx, reader, opts.Directory, opts.MCP)
	hcancel()
	if err != nil {
		_ = proc.Kill()
		_ = proc.Wait()
		cancel()
		return nil, err
	}

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.readLoop(reader)
	}()
	go func() {
		defer s.wg.Done()
		_, _ = io.Copy(io.Discard, proc.Stderr)
	}()

	return s, nil
}

func (s *acpSession) handshake(ctx context.Context, reader *bufio.Reader, cwd string, mcp *MCPServer) error {
	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": 1,
		},
	}
	if err := s.writeFrame(initReq); err != nil {
		return err
	}
	initRes, err := readRPCResponseForID(ctx, reader, "1")
	if err != nil {
		return fmt.Errorf("acp initialize: %w", err)
	}

	newReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "session/new",
		"params": map[string]any{
			"cwd":        cwd,
			"mcpServers": acpMCPServers(initRes, mcp),
		},
	}
	if err := s.writeFrame(newReq); err != nil {
		return err
	}
	res, err := readRPCResponseForID(ctx, reader, "2")
	if err != nil {
		return fmt.Errorf("acp session/new: %w", err)
	}
	var newOut struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res, &newOut)
	if newOut.SessionID == "" {
		newOut.SessionID = s.id
	}
	s.acpSessionID = newOut.SessionID
	return nil
}

func readRPCResponseForID(ctx context.Context, reader *bufio.Reader, wantID string) (json.RawMessage, error) {
	type resErr struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan resErr, 1)
	go func() {
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				ch <- resErr{err: err}
				return
			}
			line = []byte(strings.TrimSpace(string(line)))
			if len(line) == 0 {
				continue
			}
			var env rpcEnvelope
			if json.Unmarshal(line, &env) != nil {
				continue
			}
			if string(env.ID) == wantID {
				if env.Error != nil {
					ch <- resErr{err: errors.New(env.Error.Message)}
					return
				}
				ch <- resErr{raw: env.Result}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-ch:
		return out.raw, out.err
	}
}

func (s *acpSession) writeFrame(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.proc.Stdin.Write(data)
	return err
}

func (s *acpSession) emit(ev protocol.Event) {
	ev.Session = s.id
	select {
	case s.events <- ev:
	case <-s.ctx.Done():
	}
}

func (s *acpSession) Send(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("%w: acp session is closed", ErrNotSent)
	}
	if s.activeReq != "" {
		s.mu.Unlock()
		return fmt.Errorf("%w: acp session is already busy", ErrNotSent)
	}
	idNum := s.nextID.Add(1)
	reqID := fmt.Sprintf("%d", idNum)
	s.activeReq = reqID
	s.mu.Unlock()

	s.emit(protocol.Event{Kind: protocol.EventTurnStarted})
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      idNum,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": s.acpSessionID,
			"prompt":    []map[string]any{{"type": "text", "text": text}},
		},
	}
	if err := s.writeFrame(req); err != nil {
		s.mu.Lock()
		s.activeReq = ""
		s.mu.Unlock()
		s.emit(protocol.Event{Kind: protocol.EventTurnFailed, Error: err.Error()})
		return err
	}
	return nil
}

// Abort cancels the current turn and keeps the session for the next prompt.
// Only an agent that ignores session/cancel is killed, which ends the session.
func (s *acpSession) Abort(ctx context.Context) error {
	s.mu.Lock()
	if s.activeReq == "" || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	err := s.writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": s.acpSessionID},
	})
	if err == nil {
		ended, werr := waitTurnEnd(ctx, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.activeReq != ""
		})
		if werr != nil || ended {
			return werr
		}
	}
	s.mu.Lock()
	was := s.activeReq
	s.activeReq = ""
	s.closed = true
	s.mu.Unlock()
	_ = s.proc.Kill()
	if was != "" {
		s.emit(protocol.Event{Kind: protocol.EventTurnInterrupted})
	}
	return nil
}

func (s *acpSession) Reply(ctx context.Context, approvalID string, decision protocol.Decision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	wait, ok := s.pending[approvalID]
	opt := wait.option(decision)
	// Only the agent's own options are valid answers; without an allow option
	// the request stays open so the user can still reject it.
	if ok && (opt != "" || decision == protocol.DecisionReject) {
		delete(s.pending, approvalID)
	}
	s.mu.Unlock()
	if !ok {
		return errors.New("acp permission request was not found")
	}

	var outcome map[string]any
	switch {
	case opt != "":
		outcome = map[string]any{"outcome": "selected", "optionId": opt}
	case decision == protocol.DecisionReject:
		// The agent offered no reject option; cancelling is the only refusal left.
		outcome = map[string]any{"outcome": "cancelled"}
	default:
		return errors.New("the agent offered no option to allow this action")
	}

	return s.writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      wait.rawID,
		"result":  map[string]any{"outcome": outcome},
	})
}

func (s *acpSession) Events() <-chan protocol.Event { return s.events }

func (s *acpSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.cancel()
		_ = s.proc.Stdin.Close()
		_ = s.proc.Kill()
		_ = s.proc.Wait()
		s.wg.Wait()
		close(s.events)
	})
	return nil
}

func (s *acpSession) readLoop(reader *bufio.Reader) {
	defer func() {
		_ = s.proc.Wait()
		s.mu.Lock()
		wasActive := s.activeReq != ""
		s.activeReq = ""
		closed := s.closed
		s.mu.Unlock()
		if wasActive && !closed {
			s.emit(protocol.Event{Kind: protocol.EventTurnFailed, Error: "acp process exited unexpectedly"})
		}
	}()

	var textBuf strings.Builder
	msgCounter := 0
	// commands is each open tool call's command or path, from the raw
	// input its updates carry; an agent may send it only after the call.
	commands := map[string]string{}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}
		var env rpcEnvelope
		if json.Unmarshal([]byte(trimmed), &env) != nil {
			continue
		}

		if env.Method == "" && len(env.ID) > 0 {
			s.mu.Lock()
			isActive := strings.Trim(string(env.ID), `"`) == s.activeReq
			if isActive {
				s.activeReq = ""
			}
			s.mu.Unlock()
			if isActive {
				if textBuf.Len() > 0 {
					msgCounter++
					s.emit(protocol.Event{
						Kind: protocol.EventTextEnded,
						Text: &protocol.TextEvent{
							Message: fmt.Sprintf("acp_msg_%d", msgCounter),
							Text:    textBuf.String(),
						},
					})
					textBuf.Reset()
				}
				if env.Error != nil {
					s.emit(protocol.Event{Kind: protocol.EventTurnFailed, Error: env.Error.Message})
					continue
				}
				var promptRes struct {
					StopReason string `json:"stopReason"`
				}
				_ = json.Unmarshal(env.Result, &promptRes)
				if promptRes.StopReason == "cancelled" {
					s.emit(protocol.Event{Kind: protocol.EventTurnInterrupted})
				} else {
					s.emit(protocol.Event{Kind: protocol.EventTurnSucceeded})
				}
			}
			continue
		}

		switch env.Method {
		case "session/update":
			var p struct {
				Update struct {
					SessionUpdate string `json:"sessionUpdate"`
					ToolCallID    string `json:"toolCallId"`
					Title         string `json:"title"`
					Kind          string `json:"kind"`
					Status        string `json:"status"`
					// Content is one content block on a message chunk and
					// a list of tool call content on a tool call.
					Content   json.RawMessage `json:"content"`
					RawInput  json.RawMessage `json:"rawInput"`
					RawOutput json.RawMessage `json:"rawOutput"`
				} `json:"update"`
			}
			if json.Unmarshal(env.Params, &p) != nil {
				continue
			}
			u := p.Update
			if cmd := acpToolCommand(u.RawInput); cmd != "" {
				commands[u.ToolCallID] = cmd
			}
			switch u.SessionUpdate {
			case "agent_message_chunk":
				var chunk struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(u.Content, &chunk)
				if chunk.Text != "" {
					if textBuf.Len() == 0 {
						s.emit(protocol.Event{
							Kind: protocol.EventTextStarted,
							Text: &protocol.TextEvent{Message: fmt.Sprintf("acp_msg_%d", msgCounter+1)},
						})
					}
					textBuf.WriteString(chunk.Text)
					s.emit(protocol.Event{
						Kind: protocol.EventTextDelta,
						Text: &protocol.TextEvent{
							Message: fmt.Sprintf("acp_msg_%d", msgCounter+1),
							Delta:   chunk.Text,
						},
					})
				}
			case "tool_call":
				name := u.Kind
				if name == "" {
					name = u.Title
				}
				s.emit(protocol.Event{
					Kind: protocol.EventToolCalled,
					Tool: &protocol.Tool{
						ID:      u.ToolCallID,
						Name:    u.Title,
						Kind:    normalizeToolKind(name),
						Command: commands[u.ToolCallID],
						Status:  "running",
					},
				})
				fallthrough
			case "tool_call_update":
				if u.Status == "completed" || u.Status == "failed" {
					ev := acpToolFinished(u.ToolCallID, u.Title, u.Kind, u.Status, u.Content, u.RawOutput)
					ev.Tool.Command = commands[u.ToolCallID]
					delete(commands, u.ToolCallID)
					s.emit(ev)
				}
			}
		case "session/request_permission":
			var p struct {
				ToolCall struct {
					ToolCallID string `json:"toolCallId"`
					Title      string `json:"title"`
					Kind       string `json:"kind"`
				} `json:"toolCall"`
				Options []struct {
					OptionID string `json:"optionId"`
					Kind     string `json:"kind"`
				} `json:"options"`
			}
			if json.Unmarshal(env.Params, &p) != nil {
				continue
			}
			wait := acpPermissionWait{rawID: env.ID}
			for _, o := range p.Options {
				switch o.Kind {
				case "allow_once":
					wait.allowOnce = o.OptionID
				case "allow_always":
					wait.allowAll = o.OptionID
				case "reject_once":
					wait.rejectOnce = o.OptionID
				case "reject_always":
					wait.rejectAll = o.OptionID
				}
			}
			approvalID := "acp_perm_" + strings.Trim(string(env.ID), `"`)
			s.mu.Lock()
			s.pending[approvalID] = wait
			s.mu.Unlock()
			s.emit(protocol.Event{
				Kind: protocol.EventApprovalRequested,
				Approval: &protocol.Approval{
					Session:   s.id,
					ID:        approvalID,
					Kind:      normalizeToolKind(p.ToolCall.Kind),
					Action:    p.ToolCall.Title,
					Resources: []string{p.ToolCall.Title},
				},
			})
		}
	}
}

// acpToolCommand is what a tool call's raw input says it runs or touches: its
// command, else its file path or path.
func acpToolCommand(rawInput json.RawMessage) string {
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"filePath"`
		Path     string `json:"path"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return ""
	}
	return cmp.Or(in.Command, in.FilePath, in.Path)
}

// acpToolFinished is the event for a tool call the agent reports completed or
// failed. Its output is the text of the call's content, or else its raw
// output: a string, or an object's "output" string.
func acpToolFinished(id, title, kind, status string, content, rawOutput json.RawMessage) protocol.Event {
	t := &protocol.Tool{ID: id, Name: title, Kind: normalizeToolKind(kind), Status: status}
	var items []struct {
		Type    string `json:"type"`
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(content, &items) == nil {
		for _, it := range items {
			if it.Type == "content" && it.Content.Type == "text" && it.Content.Text != "" {
				t.Output = append(t.Output, it.Content.Text)
			}
		}
	}
	var raw struct {
		Output   string `json:"output"`
		Metadata struct {
			Exit      int  `json:"exit"`
			Truncated bool `json:"truncated"`
		} `json:"metadata"`
	}
	var rawText string
	if json.Unmarshal(rawOutput, &rawText) != nil && json.Unmarshal(rawOutput, &raw) == nil {
		rawText = raw.Output
		t.Exit = raw.Metadata.Exit
		t.Truncated = raw.Metadata.Truncated
	}
	if len(t.Output) == 0 && rawText != "" {
		t.Output = []string{rawText}
	}
	return protocol.Event{Kind: protocol.EventToolFinished, Tool: t}
}

// acpMCPServers is session/new's mcpServers: the server over HTTP when the
// agent said in initialize that it takes HTTP servers, else none.
func acpMCPServers(initRes json.RawMessage, mcp *MCPServer) []any {
	if mcp == nil {
		return []any{}
	}
	var caps struct {
		AgentCapabilities struct {
			MCP struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(initRes, &caps) != nil || !caps.AgentCapabilities.MCP.HTTP {
		return []any{}
	}
	return []any{map[string]any{"type": "http", "name": mcp.Name, "url": mcp.URL,
		"headers": []map[string]string{{"name": "Authorization", "value": "Bearer " + mcp.Token}}}}
}
