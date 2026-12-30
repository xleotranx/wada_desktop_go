package backend

import (
	"slices"
	"time"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/terminal"
)

func toProtoModelRef(m agent.ModelRef) dto.ModelRef {
	return dto.ModelRef{Provider: m.Provider, ID: m.ID, Variant: m.Variant}
}

func fromProtoModelRef(m dto.ModelRef) agent.ModelRef {
	return agent.ModelRef{Provider: m.Provider, ID: m.ID, Variant: m.Variant}
}

func fromProtoModel(m dto.Model) agent.Model {
	return agent.Model{
		Ref:      fromProtoModelRef(m.Ref),
		Name:     m.Name,
		Variants: slices.Clone(m.Variants),
		Free:     m.Free,
		Context:  m.Context,
	}
}

func fromProtoSession(s dto.Session) agent.Session {
	return agent.Session{
		ID:        agent.SessionID(s.ID),
		Title:     s.Title,
		Directory: s.Directory,
		Workspace: agent.WorkspaceID(s.Workspace),
		Updated:   s.Updated,
		Model:     fromProtoModelRef(s.Model),
		Cost:      s.Cost,
	}
}

func fromProtoProject(p dto.ProjectInfo) agent.Project {
	return agent.Project{ID: agent.ProjectID(p.ID), Root: p.Root, Name: p.Name, Inbox: p.Inbox,
		Created: p.Created, Archived: p.Archived}
}

func fromProtoWorkspace(w dto.WorkspaceInfo) agent.Workspace {
	return agent.Workspace{ID: agent.WorkspaceID(w.ID), Project: agent.ProjectID(w.Project),
		Isolation: fromProtoIsolation(w.Isolation), Directory: w.Directory, WorktreeRoot: w.WorktreeRoot,
		Branch: w.Branch, BaseRef: w.BaseRef, PR: w.PR, Title: w.Title, Created: w.Created, Archived: w.Archived}
}

func fromProtoIsolation(i dto.Isolation) agent.Isolation {
	switch i {
	case dto.IsolationWorktree:
		return agent.IsolateWorktree
	case dto.IsolationExisting:
		return agent.IsolateExisting
	case dto.IsolationProject:
	}
	return agent.IsolateProject
}

func toProtoIsolation(i agent.Isolation) dto.Isolation {
	switch i {
	case agent.IsolateWorktree:
		return dto.IsolationWorktree
	case agent.IsolateExisting:
		return dto.IsolationExisting
	case agent.IsolateProject:
	}
	return dto.IsolationProject
}

func toProtoStartMode(m agent.StartMode) dto.StartMode {
	switch m {
	case agent.CheckoutBranch:
		return dto.StartCheckoutBranch
	case agent.CheckoutPR:
		return dto.StartCheckoutPR
	case agent.BranchOff:
	}
	return dto.StartBranchOff
}

func fromProtoWorkerStatus(st dto.WorkerStatus) agent.WorkerStatus {
	switch st {
	case dto.WorkerIdle:
		return agent.WorkerIdle
	case dto.WorkerRunning:
		return agent.WorkerRunning
	case dto.WorkerWaitingApproval:
		return agent.WorkerWaitingApproval
	case dto.WorkerCompleted:
		return agent.WorkerCompleted
	case dto.WorkerFailed:
		return agent.WorkerFailed
	case dto.WorkerStopped:
		return agent.WorkerStopped
	}
	return agent.WorkerIdle
}

func fromProtoWorker(w dto.WorkerInfo) agent.Worker {
	return agent.Worker{
		ID:            agent.SessionID(w.ID),
		ParentSession: agent.SessionID(w.ParentSession),
		Name:          w.Name,
		Directory:     w.Directory,
		Branch:        w.Branch,
		WorktreePath:  w.WorktreePath,
		Mode:          w.Mode,
		Status:        fromProtoWorkerStatus(w.Status),
		LastError:     w.LastError,
		Updated:       w.Updated,
	}
}

func fromProtoWorktree(wt dto.WorktreeInfo) agent.Worktree {
	return agent.Worktree{
		RepoRoot:   wt.RepoRoot,
		Path:       wt.Path,
		Branch:     wt.Branch,
		HeadCommit: wt.HeadCommit,
		IsMain:     wt.IsMain,
		Dirty:      wt.Dirty,
		PR:         fromProtoPRStatus(wt.PR),
	}
}

func fromProtoPRStatus(pr *dto.PRStatus) *agent.PRStatus {
	if pr == nil {
		return nil
	}
	return &agent.PRStatus{
		Number:         pr.Number,
		Title:          pr.Title,
		State:          pr.State,
		Draft:          pr.Draft,
		URL:            pr.URL,
		Checks:         pr.Checks,
		ReviewDecision: pr.ReviewDecision,
	}
}

func toProtoToolKind(k agent.ToolKind) dto.ToolKind {
	switch k {
	case agent.ToolShell:
		return dto.ToolShell
	case agent.ToolRead:
		return dto.ToolRead
	case agent.ToolSearch:
		return dto.ToolSearch
	case agent.ToolEdit:
		return dto.ToolEdit
	case agent.ToolFetch:
		return dto.ToolFetch
	case agent.ToolOther:
		return dto.ToolOther
	}
	return dto.ToolOther
}

func fromProtoToolKind(k dto.ToolKind) agent.ToolKind {
	switch k {
	case dto.ToolShell:
		return agent.ToolShell
	case dto.ToolRead:
		return agent.ToolRead
	case dto.ToolSearch:
		return agent.ToolSearch
	case dto.ToolEdit:
		return agent.ToolEdit
	case dto.ToolFetch:
		return agent.ToolFetch
	case dto.ToolOther:
		return agent.ToolOther
	}
	return agent.ToolOther
}

func toProtoToolPolicy(p *agent.ToolPolicy) *dto.ToolPolicy {
	if p == nil {
		return nil
	}
	out := &dto.ToolPolicy{
		Allow: make([]dto.ToolKind, len(p.Allow)),
		Deny:  make([]dto.ToolKind, len(p.Deny)),
	}
	for i, k := range p.Allow {
		out.Allow[i] = toProtoToolKind(k)
	}
	for i, k := range p.Deny {
		out.Deny[i] = toProtoToolKind(k)
	}
	return out
}

func toProtoFile(f agent.File) dto.File {
	return dto.File{
		Name: f.Name,
		MIME: f.MIME,
		Data: f.Data,
	}
}

func fromProtoFile(f dto.File) agent.File {
	return agent.File{
		Name: f.Name,
		MIME: f.MIME,
		Data: f.Data,
	}
}

func toProtoDecision(d agent.Decision) dto.Decision {
	switch d {
	case agent.Once:
		return dto.DecisionOnce
	case agent.Always:
		return dto.DecisionAlways
	case agent.Reject:
		return dto.DecisionReject
	}
	return dto.DecisionReject
}

func fromProtoDisposition(d dto.SendDisposition) agent.SendDisposition {
	switch d {
	case dto.SendAccepted:
		return agent.SendAccepted
	case dto.SendQueued:
		return agent.SendQueued
	case dto.SendHandled:
		return agent.SendHandled
	}
	return agent.SendAccepted
}

func fromProtoRole(r dto.Role) agent.Role {
	switch r {
	case dto.RoleUser:
		return agent.RoleUser
	case dto.RoleAssistant:
		return agent.RoleAssistant
	case dto.RoleOther:
		return agent.RoleOther
	}
	return agent.RoleOther
}

func fromProtoPartKind(k dto.PartKind) agent.PartKind {
	switch k {
	case dto.PartText:
		return agent.PartText
	case dto.PartReasoning:
		return agent.PartReasoning
	case dto.PartTool:
		return agent.PartTool
	case dto.PartOther:
		return agent.PartOther
	}
	return agent.PartOther
}

func fromProtoTool(t *dto.Tool) *agent.Tool {
	if t == nil {
		return nil
	}
	return &agent.Tool{
		ID:        t.ID,
		Name:      t.Name,
		Kind:      fromProtoToolKind(t.Kind),
		Command:   t.Command,
		Output:    slices.Clone(t.Output),
		Status:    t.Status,
		Exit:      t.Exit,
		Truncated: t.Truncated,
	}
}

func fromProtoMessage(m dto.Message) agent.Message {
	files := make([]agent.File, len(m.Files))
	for i, f := range m.Files {
		files[i] = fromProtoFile(f)
	}
	parts := make([]agent.Part, len(m.Parts))
	for i, p := range m.Parts {
		parts[i] = agent.Part{
			Kind: fromProtoPartKind(p.Kind),
			Text: p.Text,
			Tool: fromProtoTool(p.Tool),
		}
	}
	return agent.Message{
		ID:    agent.MessageID(m.ID),
		Role:  fromProtoRole(m.Role),
		Text:  m.Text,
		Files: files,
		Parts: parts,
		Model: fromProtoModelRef(m.Model),
		Cost:  m.Cost,
		Tokens: agent.Tokens{
			Input:      m.Tokens.Input,
			Output:     m.Tokens.Output,
			Reasoning:  m.Tokens.Reasoning,
			CacheRead:  m.Tokens.CacheRead,
			CacheWrite: m.Tokens.CacheWrite,
		},
	}
}

func fromProtoFileStatus(s dto.FileStatus) agent.FileStatus {
	switch s {
	case dto.FileAdded:
		return agent.FileAdded
	case dto.FileDeleted:
		return agent.FileDeleted
	case dto.FileModified:
		return agent.FileModified
	}
	return agent.FileModified
}

func fromProtoChanges(in []dto.FileChange) []agent.FileChange {
	out := make([]agent.FileChange, len(in))
	for i, c := range in {
		out[i] = agent.FileChange{
			Path:    c.Path,
			Status:  fromProtoFileStatus(c.Status),
			Added:   c.Added,
			Removed: c.Removed,
			Patch:   c.Patch,
		}
	}
	return out
}

func fromProtoInteractionKind(k dto.InteractionKind) agent.InteractionKind {
	switch k {
	case dto.InteractionConfirm:
		return agent.Confirm
	case dto.InteractionSelect:
		return agent.Select
	case dto.InteractionInput:
		return agent.Input
	case dto.InteractionEditor:
		return agent.Editor
	}
	return agent.Confirm
}

func fromProtoInteraction(in *dto.Interaction) *agent.Interaction {
	if in == nil {
		return nil
	}
	questions := make([]agent.Question, len(in.Questions))
	for i, q := range in.Questions {
		opts := make([]agent.QuestionOption, len(q.Options))
		for j, o := range q.Options {
			opts[j] = agent.QuestionOption{
				Value:       o.Value,
				Label:       o.Label,
				Description: o.Description,
			}
		}
		questions[i] = agent.Question{
			Key:         q.Key,
			Title:       q.Title,
			Description: q.Description,
			Options:     opts,
			Multiple:    q.Multiple,
			Custom:      q.Custom,
		}
	}
	return &agent.Interaction{
		Session:     agent.SessionID(in.Session),
		Questions:   questions,
		Settled:     in.Settled,
		ID:          agent.InteractionID(in.ID),
		Kind:        fromProtoInteractionKind(in.Kind),
		Title:       in.Title,
		Message:     in.Message,
		Options:     slices.Clone(in.Options),
		Placeholder: in.Placeholder,
		Prefill:     in.Prefill,
	}
}

func fromProtoApproval(a *dto.Approval) *agent.Approval {
	if a == nil {
		return nil
	}
	return &agent.Approval{
		Session:   agent.SessionID(a.Session),
		ID:        agent.ApprovalID(a.ID),
		Kind:      fromProtoToolKind(a.Kind),
		Action:    a.Action,
		Resources: slices.Clone(a.Resources),
		Save:      slices.Clone(a.Save),
		NoAlways:  a.NoAlways,
		Settled:   a.Settled,
	}
}

func fromProtoEvent(ev dto.Event) agent.Event {
	out := agent.Event{
		Session: agent.SessionID(ev.Session),
		Model:   fromProtoModelRef(ev.Model),
		Title:   ev.Title,
		Error:   ev.Error,
		Bytes:   128 + len(ev.Error) + len(ev.Title),
	}
	if ev.Text != nil {
		out.Text = &agent.TextEvent{
			Message: agent.MessageID(ev.Text.Message),
			Ordinal: ev.Text.Ordinal,
			Delta:   ev.Text.Delta,
			Text:    ev.Text.Text,
		}
		out.Bytes += len(ev.Text.Delta) + len(ev.Text.Text)
	}
	if ev.Tool != nil {
		out.Tool = fromProtoTool(ev.Tool)
		out.Bytes += len(ev.Tool.Command)
		for _, line := range ev.Tool.Output {
			out.Bytes += len(line)
		}
	}
	if ev.Approval != nil {
		out.Approval = fromProtoApproval(ev.Approval)
	}
	if ev.Interaction != nil {
		out.Interaction = fromProtoInteraction(ev.Interaction)
	}

	switch ev.Kind {
	case dto.EventTextStarted:
		out.Kind = agent.TextStarted
	case dto.EventTextDelta:
		out.Kind = agent.TextDelta
	case dto.EventTextEnded:
		out.Kind = agent.TextEnded
	case dto.EventToolStarted:
		out.Kind = agent.ToolStarted
	case dto.EventToolCalled:
		out.Kind = agent.ToolCalled
	case dto.EventToolFinished:
		out.Kind = agent.ToolFinished
	case dto.EventApprovalRequested:
		out.Kind = agent.ApprovalRequested
	case dto.EventInteractionRequested:
		out.Kind = agent.InteractionRequested
	case dto.EventTurnStarted:
		out.Kind = agent.TurnStarted
	case dto.EventTurnSucceeded:
		out.Kind = agent.TurnSucceeded
	case dto.EventTurnFailed:
		out.Kind = agent.TurnFailed
	case dto.EventTurnInterrupted:
		out.Kind = agent.TurnInterrupted
	case dto.EventModelChanged:
		out.Kind = agent.ModelChanged
	case dto.EventSessionRenamed:
		out.Kind = agent.SessionRenamed
	case dto.EventSessionDeleted, dto.EventModelsChanged, dto.EventProviderAuth,
		dto.EventWorkerUpdated, dto.EventTerminalUpdated, dto.EventWorkspaceUpdated,
		dto.EventScheduleUpdated, dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
	}
	return out
}

func fromProtoTerminal(t dto.TerminalInfo) terminal.Info {
	var created time.Time
	if t.CreatedAt > 0 {
		created = time.UnixMilli(t.CreatedAt)
	}
	return terminal.Info{
		ID:        t.ID,
		Name:      t.Name,
		Directory: t.Directory,
		Shell:     t.Shell,
		Cols:      t.Cols,
		Rows:      t.Rows,
		PID:       t.PID,
		Running:   t.Running,
		ExitCode:  t.ExitCode,
		CreatedAt: created,
	}
}

func toProtoDelivery(d agent.Delivery) dto.Delivery {
	switch d {
	case agent.DeliverSteer:
		return dto.DeliverSteer
	case agent.DeliverQueue:
		return dto.DeliverQueue
	case agent.DeliverInterrupt:
		return dto.DeliverInterrupt
	case agent.DeliverAlone:
	}
	return ""
}
