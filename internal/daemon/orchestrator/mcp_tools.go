package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"wada-desktop-go/internal/daemon/mcp"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/protocol"
)

const chiefApprovalPrefix = "chief-mcp-"

type chiefApproval struct {
	id       string
	decision chan protocol.Decision
	cancel   context.CancelFunc
}

func (o *Orchestrator) mcpTools(cc pig.ChiefContext) []mcp.Tool {
	tools := o.ChiefTools(func() pig.ChiefContext { return cc })
	out := make([]mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		out = append(out, mcp.Tool{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.Parameters,
			Call: func(ctx context.Context, args json.RawMessage) (any, error) {
				return o.callChiefTool(ctx, cc, tool, args)
			},
		})
	}
	return out
}

func (o *Orchestrator) callChiefTool(ctx context.Context, cc pig.ChiefContext, tool pig.Tool, args json.RawMessage) (any, error) {
	o.mu.Lock()
	worker := o.workers[cc.SessionID]
	if o.closed || worker == nil {
		o.mu.Unlock()
		return nil, errors.New("the worker is unavailable")
	}
	o.wg.Add(1)
	o.mu.Unlock()
	defer o.wg.Done()

	worker.mu.Lock()
	if worker.stopped {
		worker.mu.Unlock()
		return nil, errors.New("the worker has stopped")
	}
	if cc.FullAccess || !tool.RequiresApproval() {
		worker.mu.Unlock()
		return tool.Execute(ctx, args)
	}
	if !worker.turnOpen && worker.info.Status != protocol.WorkerRunning {
		worker.mu.Unlock()
		return nil, errors.New("an active worker turn is required to request approval")
	}
	if worker.mcpApproval != nil {
		worker.mu.Unlock()
		return nil, errors.New("another Chief tool call is awaiting approval or execution")
	}

	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(o.ctx, cancel)
	defer stop()
	defer cancel()
	pending := &chiefApproval{
		id: chiefApprovalPrefix + uuid.NewString(), decision: make(chan protocol.Decision, 1), cancel: cancel,
	}
	approval := protocol.Approval{
		ID: pending.id, Session: cc.SessionID, Kind: protocol.ToolOther,
		Action: tool.Name, Resources: []string{string(args)}, NoAlways: true,
	}
	worker.mcpApproval = pending
	if worker.approvals == nil {
		worker.approvals = make(map[string]protocol.Approval)
	}
	worker.approvals[approval.ID] = approval
	worker.info.Status = protocol.WorkerWaitingApproval
	worker.info.Updated = time.Now().UnixMilli()
	info := worker.info
	worker.mu.Unlock()
	defer o.finishChiefCall(worker, pending)

	event := protocol.Event{
		Kind: protocol.EventApprovalRequested, Session: cmp.Or(info.ParentSession, info.ID), Approval: &approval,
	}
	o.emit(event)
	o.emitWorker(info)
	o.notifyWaiters(info.ID)

	var decision protocol.Decision
	select {
	case <-callCtx.Done():
	case decision = <-pending.decision:
	}
	err := callCtx.Err()
	if err != nil {
		o.finishChiefCall(worker, pending)
	}
	event.Approval = &protocol.Approval{ID: approval.ID, Session: approval.Session, Kind: approval.Kind, Settled: true}
	o.emit(event)
	if err != nil {
		return nil, err
	}
	if decision != protocol.DecisionOnce {
		return nil, errors.New("the user declined the Chief tool call")
	}
	return tool.Execute(callCtx, args)
}

func (o *Orchestrator) replyChiefApproval(req protocol.ReplyRequest) error {
	worker := o.getWorker(req.Session)
	if worker == nil {
		return errors.New("the Chief tool approval is no longer pending")
	}
	worker.mu.Lock()
	pending := worker.mcpApproval
	_, waiting := worker.approvals[req.Approval]
	if worker.stopped || pending == nil || pending.id != req.Approval || !waiting {
		worker.mu.Unlock()
		return errors.New("the Chief tool approval is no longer pending")
	}
	if req.Decision != protocol.DecisionOnce && req.Decision != protocol.DecisionReject {
		worker.mu.Unlock()
		return errors.New("a Chief tool approval requires Allow once or Deny")
	}
	delete(worker.approvals, req.Approval)
	info := worker.afterChiefApprovalLocked()
	pending.decision <- req.Decision
	worker.mu.Unlock()
	o.emitWorker(info)
	return nil
}

func (o *Orchestrator) finishChiefCall(worker *managedWorker, pending *chiefApproval) {
	worker.mu.Lock()
	if worker.mcpApproval != pending {
		worker.mu.Unlock()
		return
	}
	worker.mcpApproval = nil
	if _, waiting := worker.approvals[pending.id]; !waiting {
		worker.mu.Unlock()
		return
	}
	delete(worker.approvals, pending.id)
	info := worker.afterChiefApprovalLocked()
	worker.mu.Unlock()
	o.emitWorker(info)
}

func (w *managedWorker) afterChiefApprovalLocked() protocol.WorkerInfo {
	if !w.stopped && w.info.Status == protocol.WorkerWaitingApproval && len(w.approvals) == 0 {
		w.info.Status = protocol.WorkerRunning
	}
	w.info.Updated = time.Now().UnixMilli()
	return w.info
}
