package pig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Pi-in-Go/PiG/durable"
	durableharness "github.com/Pi-in-Go/PiG/durable/harness"
	"github.com/Pi-in-Go/PiG/schema"
	"wada-desktop-go/internal/protocol"
)

type approvalDecision struct {
	Decision string `json:"decision"`
}

var approvalSignal = durable.DefineSignal(durable.SignalDefinition[approvalDecision]{
	Name:    "wada.approval",
	Version: 1,
	Schema:  schema.Obj(schema.Properties{schema.Prop("decision", schema.Str())}),
})

type pendingApprovalRecord struct {
	TaskID   durable.TaskId    `json:"taskId"`
	Key      string            `json:"key"`
	Session  string            `json:"session"`
	Approval protocol.Approval `json:"approval"`
}

type approvalsState struct {
	Pending map[string]pendingApprovalRecord `json:"pending"`
}

type interactionWait struct {
	session string
	request protocol.Interaction
	done    chan protocol.InteractionAnswer
}

func (e *engine) approvalsExtension() *durable.Extension {
	return &durable.Extension{
		Name: "wada.approvals",
		Hooks: []durable.HookRegistration{
			durableharness.Hook(durableharness.ToolTask, &durableharness.ToolHooks{
				BeforeTool: e.beforeTool,
				AfterTool:  e.afterTool,
			}),
		},
	}
}

func (e *engine) beforeTool(ctx context.Context, call durableharness.ToolHookCall, api durableharness.HookApi) (*durableharness.BeforeToolResult, error) {
	e.mu.Lock()
	c := e.byConvID[api.ConversationId()]
	e.mu.Unlock()
	if c == nil {
		return nil, nil
	}

	argsJSON, _ := json.Marshal(call.Arguments)
	kind := toolKind(call.Name)
	key := actionKey(call.Name, argsJSON)

	c.mu.Lock()
	mode := c.rec.Mode
	policy := c.rec.Policy
	allowed := c.rec.Allowed[key]
	sid := c.rec.Session.ID
	dir := c.rec.Session.Directory
	c.mu.Unlock()

	if e.configResolver != nil {
		eff, err := e.configResolver(ctx, sid, dir)
		if err != nil {
			msg := "Configuration could not be loaded; tool execution is blocked."
			return &durableharness.BeforeToolResult{Block: &msg}, nil
		}
		if slices.Contains(eff.DisabledTools, call.Name) {
			msg := "This tool is disabled by configuration."
			return &durableharness.BeforeToolResult{Block: &msg}, nil
		}
		if call.Name == "codemode" && eff.Codemode != nil && !*eff.Codemode {
			msg := "Code Mode is disabled by configuration."
			return &durableharness.BeforeToolResult{Block: &msg}, nil
		}
		if policy == nil && eff.ToolPolicy != nil {
			policy = eff.ToolPolicy
		}
	}
	choice := permissionFor(mode, policy, kind)

	if choice == deny {
		msg := "This tool is denied by the conversation policy."
		return &durableharness.BeforeToolResult{Block: &msg}, nil
	}

	if choice == ask && !allowed {
		sigKey := call.ID
		state, err := durable.ReadSignal(ctx, api, approvalSignal, sigKey)
		if err != nil {
			return nil, err
		}
		if state == nil {
			aid := fmt.Sprintf("approval-%d-%s", api.TaskId(), call.ID)
			approval := protocol.Approval{
				Session:   sid,
				ID:        aid,
				Kind:      displayKind(call.Name),
				Action:    call.Name,
				Resources: []string{approvalResource(argsJSON)},
				Save:      []string{call.Name + " " + approvalResource(argsJSON)},
			}
			added, err := e.addPendingApproval(ctx, pendingApprovalRecord{
				TaskID:   api.TaskId(),
				Key:      sigKey,
				Session:  sid,
				Approval: approval,
			})
			if err != nil {
				return nil, err
			}
			if added {
				e.emit(protocol.Event{
					Kind:     protocol.EventApprovalRequested,
					Session:  sid,
					Approval: &approval,
				})
			}
			return &durableharness.BeforeToolResult{
				Sleep: &durableharness.GateSleep{
					Signals: []durable.SignalKey{approvalSignal.Key(sigKey)},
				},
			}, nil
		}

		// Woke up with a decision.
		decision := protocol.Decision(state.Value.Decision)
		if decision == protocol.DecisionReject {
			msg := "The user rejected this action."
			return &durableharness.BeforeToolResult{Block: &msg}, nil
		}
		if decision == protocol.DecisionAlways {
			c.mu.Lock()
			if c.rec.Allowed == nil {
				c.rec.Allowed = map[string]bool{}
			}
			c.rec.Allowed[key] = true
			rec := cloneRecord(c.rec)
			c.mu.Unlock()
			_ = e.saveMeta(ctx, c, rec)
		}
	}

	if err := ctx.Err(); err != nil {
		msg := "The turn was stopped."
		return &durableharness.BeforeToolResult{Block: &msg}, nil
	}

	if kind == protocol.ToolEdit || kind == protocol.ToolShell {
		if err := e.beginMutation(ctx, c, call.ID, call.Name, argsJSON); err != nil {
			if ctx.Err() != nil || e.ctx.Err() != nil {
				msg := "The turn was stopped."
				return &durableharness.BeforeToolResult{Block: &msg}, nil
			}
			c.mu.Lock()
			c.rec.ChangesError = "Session changes are unavailable: " + err.Error()
			rec := cloneRecord(c.rec)
			c.mu.Unlock()
			_ = e.saveMeta(ctx, c, rec)
		}
	}
	return nil, nil
}

func (e *engine) afterTool(_ context.Context, call durableharness.ToolHookCall, _ durable.ToolExecutionResult, api durableharness.HookApi) (*durable.ToolExecutionResult, error) {
	e.mu.Lock()
	c := e.byConvID[api.ConversationId()]
	e.mu.Unlock()
	if c != nil {
		e.finishMutation(c, call.ID)
	}
	return nil, nil
}

func (e *engine) updateApprovals(ctx context.Context, mutate func(st *approvalsState)) error {
	_, err := e.rootConv.Commit(ctx, func(tx durable.Tx) (any, error) {
		st := approvalsState{Pending: map[string]pendingApprovalRecord{}}
		draft, err := durable.TxDoc[blobState](tx, approvalsDoc)
		if err != nil {
			return nil, err
		}
		if s, ok := draft.Get("json").(string); ok && s != "" && s != "{}" {
			_ = json.Unmarshal([]byte(s), &st)
		}
		if st.Pending == nil {
			st.Pending = map[string]pendingApprovalRecord{}
		}
		mutate(&st)
		data, err := json.Marshal(st)
		if err != nil {
			return nil, err
		}
		return nil, draft.Set("json", string(data))
	})
	return err
}

func (e *engine) addPendingApproval(ctx context.Context, rec pendingApprovalRecord) (bool, error) {
	added := false
	err := e.updateApprovals(ctx, func(st *approvalsState) {
		if _, exists := st.Pending[rec.Approval.ID]; !exists {
			st.Pending[rec.Approval.ID] = rec
			added = true
		}
	})
	return added, err
}

func (e *engine) clearSessionApprovals(ctx context.Context, sid string) {
	_ = e.updateApprovals(ctx, func(st *approvalsState) {
		for id, rec := range st.Pending {
			if rec.Session == sid {
				delete(st.Pending, id)
			}
		}
	})
}

func (r *Runtime) Reply(ctx context.Context, req protocol.ReplyRequest) error {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	switch req.Decision {
	case protocol.DecisionOnce, protocol.DecisionAlways, protocol.DecisionReject:
	default:
		return errors.New("invalid approval decision")
	}

	// The record stays until the signal is sent, so a failed reply leaves the
	// request pending for the user to answer again.
	e.replyMu.Lock()
	defer e.replyMu.Unlock()
	st, ok, err := readBlob[approvalsState](ctx, e.harness, approvalsDoc)
	if err != nil {
		return err
	}
	target, found := st.Pending[req.Approval]
	if !ok || !found || target.Session != req.Session {
		return errors.New("this permission request is no longer pending")
	}
	result, err := durableharness.Signal(ctx, e.harness, target.TaskID, approvalSignal, target.Key, approvalDecision{
		Decision: string(req.Decision),
	})
	if err != nil {
		return err
	}
	if result != durable.SignalDelivered {
		return fmt.Errorf("approval decision was not delivered: %s", result)
	}
	return e.updateApprovals(context.WithoutCancel(ctx), func(st *approvalsState) {
		delete(st.Pending, req.Approval)
	})
}

func (r *Runtime) PendingApprovals(ctx context.Context) ([]protocol.PendingApproval, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	st, ok, err := readBlob[approvalsState](ctx, e.harness, approvalsDoc)
	if err != nil {
		return nil, err
	}
	out := []protocol.PendingApproval{}
	if !ok {
		return out, nil
	}
	var stale []string
	for id, rec := range st.Pending {
		task, err := e.harness.GetTask(ctx, rec.TaskID)
		if err == nil && (task == nil || task.State.Status == durable.TaskTerminal) {
			stale = append(stale, id)
			continue
		}
		ap := rec.Approval
		ap.Resources = slices.Clone(ap.Resources)
		ap.Save = slices.Clone(ap.Save)
		out = append(out, protocol.PendingApproval{ShownIn: rec.Session, Approval: ap})
	}
	if len(stale) > 0 {
		_ = e.updateApprovals(ctx, func(s *approvalsState) {
			for _, id := range stale {
				delete(s.Pending, id)
			}
		})
	}
	slices.SortFunc(out, func(a, b protocol.PendingApproval) int {
		return strings.Compare(a.Approval.ID, b.Approval.ID)
	})
	return out, nil
}

func (r *Runtime) PendingInteractions(ctx context.Context, id string) ([]protocol.Interaction, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []protocol.Interaction{}
	for _, w := range e.dialogs {
		if w.session == id {
			in := w.request
			in.Options = slices.Clone(in.Options)
			out = append(out, in)
		}
	}
	return out, nil
}

func (r *Runtime) AnswerInteraction(ctx context.Context, req protocol.InteractionAnswer) error {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	w := e.dialogs[req.ID]
	if w == nil || w.session != req.Session {
		return errors.New("this question is no longer pending")
	}
	if w.request.Kind == protocol.InteractionSelect && !req.Cancelled && !slices.Contains(w.request.Options, req.Value) {
		return errors.New("choose one of the offered answers")
	}
	select {
	case w.done <- req:
		delete(e.dialogs, req.ID)
		return nil
	default:
		return errors.New("this question was already answered")
	}
}

// approvalResource is what an approval shows of a call's arguments: its
// command or path, or else the arguments as plain JSON.
func approvalResource(args json.RawMessage) string {
	var v map[string]any
	if json.Unmarshal(args, &v) == nil {
		for _, k := range []string{"command", "path", "file_path", "url", "query", "pattern"} {
			if s, ok := v[k].(string); ok && s != "" {
				return s
			}
		}
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if v == nil || enc.Encode(v) != nil {
		return string(args)
	}
	return strings.TrimSpace(b.String())
}
