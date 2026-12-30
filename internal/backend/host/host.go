// Package host runs Wada's embedded PiG backend inside the desktop process.
package host

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/config"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/orchestrator"
	"wada-desktop-go/internal/backend/pig"
	"wada-desktop-go/internal/backend/ports"
	"wada-desktop-go/internal/backend/preview"
	"wada-desktop-go/internal/backend/schedules"
	"wada-desktop-go/internal/backend/search"
	"wada-desktop-go/internal/backend/store"
	"wada-desktop-go/internal/backend/terminal"
	"wada-desktop-go/internal/backend/workspaces"
	"wada-desktop-go/internal/backend/worktree"
)

const Version = "0.1.0-dev"

// ErrNotSent reports that a send was refused before anything reached the agent.
var ErrNotSent = errors.New("the prompt was not sent")

// ErrWorkUnsaved reports that a workspace has uncommitted work.
var ErrWorkUnsaved = errors.New("the workspace has unsaved work")

// ErrUntrusted reports that a workspace's wada.json is not trusted.
var ErrUntrusted = errors.New("the workspace config is not trusted")

// Options configures the in-process backend.
type Options struct {
	DataDir      string
	WorktreeDir  string
	BranchPrefix string
}

// Backend owns the embedded PiG runtime and all local services.
type Backend struct {
	dataDir    string
	store      *store.Store
	workspaces *workspaces.Service
	worktrees  *worktree.Manager
	config     *config.Service
	search     *search.Index
	ports      *ports.Manager
	preview    *preview.Broker
	schedules  *schedules.Service
	terminals  *terminal.Supervisor
	pig        *pig.Runtime
	orch       *orchestrator.Orchestrator

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	events chan dto.Event

	turnsMu sync.Mutex
	turns   map[string]bool

	editorMu sync.Mutex

	indexMu      sync.Mutex
	indexActive  map[string]bool
	indexPending map[string]bool
}

// Open starts the embedded PiG runtime and local services over dataDir.
func Open(ctx context.Context, opts Options) (*Backend, error) {
	if opts.DataDir == "" {
		return nil, errors.New("backend: DataDir is required")
	}
	if opts.WorktreeDir == "" {
		opts.WorktreeDir = filepath.Join(opts.DataDir, "worktrees")
	}
	if opts.BranchPrefix == "" {
		if v, ok := os.LookupEnv("WADA_BRANCH_PREFIX"); ok {
			opts.BranchPrefix = v
		} else {
			opts.BranchPrefix = worktree.DefaultBranchPrefix
		}
	}
	bctx, cancel := context.WithCancel(ctx)
	h := &Backend{
		dataDir:      opts.DataDir,
		ctx:          bctx,
		cancel:       cancel,
		events:       make(chan dto.Event, 512),
		turns:        map[string]bool{},
		indexActive:  map[string]bool{},
		indexPending: map[string]bool{},
	}
	fail := func(err error) (*Backend, error) {
		cancel()
		if h.orch != nil {
			_ = h.orch.Close()
		} else {
			if h.pig != nil {
				_ = h.pig.Close()
			}
			if h.terminals != nil {
				_ = h.terminals.Close()
			}
		}
		if h.search != nil {
			_ = h.search.Close()
		}
		if h.store != nil {
			_ = h.store.Close()
		}
		return nil, err
	}

	wt, err := worktree.NewAt(bctx, opts.WorktreeDir, opts.BranchPrefix)
	if err != nil {
		return fail(err)
	}
	h.worktrees = wt
	st, err := store.Open(bctx, opts.DataDir)
	if err != nil {
		return fail(err)
	}
	h.store = st
	reg, err := workspaces.Open(bctx, st, workspaces.Options{Inbox: filepath.Join(opts.DataDir, "workspaces", "inbox")})
	if err != nil {
		return fail(err)
	}
	h.workspaces = workspaces.NewService(reg, wt)
	h.config = config.NewService(st)
	h.ports = ports.NewManager("")
	if idx, err := search.Open(bctx, opts.DataDir); err == nil {
		h.search = idx
	} else {
		log.Printf("wada: search index unavailable: %v", err)
	}
	h.terminals = terminal.NewSupervisor(terminal.SupervisorOptions{DataDir: opts.DataDir, KeepOnClose: true})
	h.preview = &preview.Broker{}

	rt, err := pig.New(bctx, pig.Options{
		Root: filepath.Join(opts.DataDir, "pig"),
		ConfigResolver: func(rctx context.Context, sessionID, dir string) (dto.EffectiveConfig, error) {
			chain := config.Scopes{Session: sessionID}
			if dir != "" {
				if w, ok := h.workspaces.At(dir); ok {
					chain.Workspace = w.ID
					chain.Project = w.Project
				}
			}
			eff, err := h.config.Effective(rctx, chain)
			if err != nil {
				return dto.EffectiveConfig{}, err
			}
			return dto.EffectiveConfig{
				Instructions:  eff.Instructions,
				ModelDefault:  eff.ModelDefault,
				ModeDefault:   eff.ModeDefault,
				ToolPolicy:    eff.ToolPolicy,
				DisabledTools: eff.DisabledTools,
				Codemode:      eff.Codemode,
				Provenance:    eff.Provenance,
			}, nil
		},
		ChiefTools: func(getCtx func() pig.ChiefContext) []pig.Tool {
			if h.orch == nil {
				return nil
			}
			return h.orch.ChiefTools(getCtx)
		},
	})
	if err != nil {
		return fail(err)
	}
	h.pig = rt

	orch, err := orchestrator.New(bctx, orchestrator.Options{
		DataDir:    opts.DataDir,
		Store:      st,
		Config:     h.config,
		Search:     h.search,
		Ports:      h.ports,
		PiG:        rt,
		Worktrees:  wt,
		Workspaces: h.workspaces,
		Preview:    h.preview,
		Terminals:  h.terminals,
	})
	if err != nil {
		return fail(err)
	}
	h.orch = orch

	h.workspaces.SetEmit(h.emit)
	h.workspaces.SetStopWork(h.stopWorkIn)
	h.workspaces.SetForgetWork(h.forgetWorkIn)
	h.ports.SetOnChanged(func(list []dto.PortForward) {
		if list == nil {
			list = []dto.PortForward{}
		}
		h.emit(dto.Event{Kind: dto.EventPortsChanged, Ports: &list})
	})
	sched, err := schedules.Open(bctx, st, scheduleRunner{h}, h.emit)
	if err != nil {
		return fail(err)
	}
	h.schedules = sched

	h.wg.Add(2)
	go func() {
		defer h.wg.Done()
		h.pumpEvents()
	}()
	go func() {
		defer h.wg.Done()
		h.schedules.Run(bctx)
	}()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.indexAll()
	}()
	return h, nil
}

func (h *Backend) Origin() string { return h.orch.Origin() }
func (h *Backend) Events() <-chan dto.Event {
	return h.events
}

// Close stops all background work and closes storage.
func (h *Backend) Close() error {
	h.cancel()
	h.wg.Wait()
	var err error
	if h.orch != nil {
		err = h.orch.Close()
	}
	if h.search != nil {
		if serr := h.search.Close(); err == nil {
			err = serr
		}
	}
	if h.store != nil {
		if serr := h.store.Close(); err == nil {
			err = serr
		}
	}
	return err
}

func (h *Backend) emit(ev dto.Event) {
	select {
	case h.events <- ev:
	case <-h.ctx.Done():
	}
}

func (h *Backend) pumpEvents() {
	ch := h.orch.Events()
	for {
		select {
		case <-h.ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Terminal != nil {
				t := h.placeTerminal(*ev.Terminal)
				ev.Terminal = &t
			}
			h.trackTurn(ev)
			switch ev.Kind {
			case dto.EventSessionDeleted:
				h.purgeSessionIndex(ev.Session)
			case dto.EventTurnSucceeded, dto.EventTurnFailed, dto.EventTurnInterrupted, dto.EventSessionRenamed:
				h.indexSessionAsync(ev.Session)
			case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded,
				dto.EventToolStarted, dto.EventToolCalled, dto.EventToolFinished,
				dto.EventApprovalRequested, dto.EventInteractionRequested, dto.EventTurnStarted,
				dto.EventModelChanged, dto.EventModelsChanged, dto.EventProviderAuth,
				dto.EventWorkerUpdated, dto.EventTerminalUpdated, dto.EventWorkspaceUpdated,
				dto.EventScheduleUpdated, dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
			}
			h.emit(ev)
		}
	}
}

func (h *Backend) trackTurn(ev dto.Event) {
	if ev.Session == "" {
		return
	}
	h.turnsMu.Lock()
	defer h.turnsMu.Unlock()
	switch ev.Kind {
	case dto.EventTurnStarted:
		h.turns[ev.Session] = true
	case dto.EventTurnSucceeded, dto.EventTurnFailed, dto.EventTurnInterrupted, dto.EventSessionDeleted:
		delete(h.turns, ev.Session)
	case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded, dto.EventToolStarted,
		dto.EventToolCalled, dto.EventToolFinished, dto.EventApprovalRequested,
		dto.EventInteractionRequested, dto.EventModelChanged, dto.EventSessionRenamed,
		dto.EventModelsChanged, dto.EventProviderAuth, dto.EventWorkerUpdated,
		dto.EventTerminalUpdated, dto.EventWorkspaceUpdated, dto.EventScheduleUpdated,
		dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
	}
}

func (h *Backend) turnRunning(session string) bool {
	h.turnsMu.Lock()
	defer h.turnsMu.Unlock()
	return h.turns[session]
}

func (h *Backend) placeSession(ctx context.Context, sess dto.Session) dto.Session {
	if sess.Directory == "" {
		return sess
	}
	if w, err := h.workspaces.Adopt(ctx, sess.Directory); err == nil {
		sess.Workspace = w.ID
	}
	return sess
}

func (h *Backend) placeTerminal(t dto.TerminalInfo) dto.TerminalInfo {
	if w, ok := h.workspaces.Active(t.Directory); ok {
		t.Workspace = w.ID
	}
	return t
}

func (h *Backend) Sessions(ctx context.Context, q dto.SessionQuery) (dto.SessionPage, error) {
	if q.Workspace != "" {
		dir, err := h.workspaceDir(q.Workspace, q.Directory)
		if err != nil {
			return dto.SessionPage{}, err
		}
		q.Directory, q.Workspace = dir, ""
	}
	page, err := h.orch.Sessions(ctx, q)
	if err != nil {
		return dto.SessionPage{}, err
	}
	for i := range page.Sessions {
		page.Sessions[i] = h.placeSession(ctx, page.Sessions[i])
	}
	return page, nil
}

func (h *Backend) Create(ctx context.Context, req dto.CreateSessionRequest) (dto.Session, error) {
	if req.Workspace != "" {
		dir, err := h.workspaceDir(req.Workspace, req.Directory)
		if err != nil {
			return dto.Session{}, err
		}
		req.Directory, req.Workspace = dir, ""
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = uuid.NewString()
	}
	sess, err := h.orch.Create(ctx, req)
	if err != nil {
		return sess, err
	}
	return h.placeSession(ctx, sess), nil
}

func (h *Backend) Spawn(ctx context.Context, req dto.SpawnRequest) (dto.Session, error) {
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = uuid.NewString()
	}
	return h.orch.Spawn(ctx, req)
}

func (h *Backend) MessagesSince(ctx context.Context, id, known string, prefix int) ([]dto.Message, string, error) {
	msgs, epoch, err := h.orch.MessageSnapshot(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if epoch != "" && epoch == known && prefix >= 0 && prefix <= len(msgs) {
		return msgs[prefix:], epoch, nil
	}
	return msgs, epoch, nil
}

func (h *Backend) Running(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return h.turnRunning(id), nil
}

func (h *Backend) Send(ctx context.Context, req dto.SendRequest) (dto.SendDisposition, error) {
	if req.MessageID == "" {
		req.MessageID = uuid.NewString()
	}
	disp, err := h.orch.Send(ctx, req)
	if err != nil {
		if errors.Is(err, pig.ErrNotSent) {
			return "", fmt.Errorf("%w: %s", ErrNotSent, strings.TrimPrefix(err.Error(), pig.ErrNotSent.Error()+": "))
		}
		return "", err
	}
	if h.workspaces.HasAutoNamed() {
		h.nameFromSend(req.Session, req.Text)
	}
	return disp, nil
}

func (h *Backend) nameFromSend(session, text string) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(h.ctx, 2*time.Minute)
		defer cancel()
		page, err := h.orch.Sessions(ctx, dto.SessionQuery{})
		if err != nil {
			return
		}
		for _, sess := range page.Sessions {
			if sess.ID == session {
				_ = h.workspaces.NameFromMessage(ctx, sess.Directory, text, h.generator(sess.Model))
				return
			}
		}
	}()
}

func (h *Backend) generator(ref dto.ModelRef) workspaces.Generator {
	return func(ctx context.Context, system, prompt string) (string, error) {
		return h.orch.Generate(ctx, ref, system, prompt)
	}
}

func (h *Backend) Abort(ctx context.Context, id string) error { return h.orch.Abort(ctx, id) }
func (h *Backend) Reply(ctx context.Context, req dto.ReplyRequest) error {
	return h.orch.Reply(ctx, req)
}
func (h *Backend) Rename(ctx context.Context, id, title string) error {
	return h.orch.Rename(ctx, id, title)
}
func (h *Backend) Delete(ctx context.Context, id string) error { return h.orch.Delete(ctx, id) }
func (h *Backend) Rewind(ctx context.Context, id, msg string) (string, error) {
	return h.orch.Rewind(ctx, id, msg)
}
func (h *Backend) Changes(ctx context.Context, id string) ([]dto.FileChange, error) {
	return h.orch.Changes(ctx, id)
}
func (h *Backend) Models(ctx context.Context) ([]dto.Model, error) { return h.orch.Models(ctx) }
func (h *Backend) DefaultModel(ctx context.Context) (dto.ModelRef, error) {
	return h.orch.DefaultModel(ctx)
}
func (h *Backend) SetModel(ctx context.Context, id string, ref dto.ModelRef) error {
	return h.orch.SetModel(ctx, id, ref)
}
func (h *Backend) Modes(ctx context.Context) ([]dto.Mode, error) { return h.orch.Modes(ctx) }
func (h *Backend) SessionMode(ctx context.Context, id string) (string, error) {
	return h.orch.SessionMode(ctx, id)
}
func (h *Backend) FindFiles(ctx context.Context, dir, query string, limit int) ([]dto.FileEntry, error) {
	return h.orch.FindFiles(ctx, dir, query, limit)
}
func (h *Backend) ReadFile(ctx context.Context, dir, path string) ([]byte, error) {
	return h.orch.ReadFile(ctx, dir, path)
}
func (h *Backend) FitImage(ctx context.Context, ref dto.ModelRef, file dto.File) (int, int, error) {
	return h.orch.FitImage(ctx, ref, file)
}
func (h *Backend) Skills(ctx context.Context, dir string) ([]dto.Skill, error) {
	return h.orch.Skills(ctx, dir)
}
func (h *Backend) Providers(ctx context.Context) ([]dto.ProviderInfo, error) {
	return h.orch.Providers(ctx)
}
func (h *Backend) StartProviderLogin(ctx context.Context, req dto.ProviderLoginStartRequest) (string, error) {
	return h.orch.StartProviderLogin(ctx, req)
}
func (h *Backend) AnswerProviderLogin(ctx context.Context, loginID, value string) error {
	return h.orch.AnswerProviderLogin(ctx, loginID, value)
}
func (h *Backend) CancelProviderLogin(ctx context.Context, loginID string) error {
	return h.orch.CancelProviderLogin(ctx, loginID)
}
func (h *Backend) LogoutProvider(ctx context.Context, providerID string) error {
	return h.orch.LogoutProvider(ctx, providerID)
}
func (h *Backend) PendingApprovals(ctx context.Context) ([]dto.PendingApproval, error) {
	return h.orch.PendingApprovals(ctx)
}
func (h *Backend) PendingInteractions(ctx context.Context, id string) ([]dto.Interaction, error) {
	return h.orch.PendingInteractions(ctx, id)
}
func (h *Backend) AnswerInteraction(ctx context.Context, ans dto.InteractionAnswer) error {
	return h.orch.AnswerInteraction(ctx, ans)
}
func (h *Backend) Profiles(ctx context.Context, dir string) ([]dto.AgentProfile, error) {
	return h.orch.Profiles(ctx, dir)
}
func (h *Backend) SaveProfile(ctx context.Context, p dto.AgentProfile) error {
	return h.orch.SaveProfile(ctx, p)
}
func (h *Backend) DeleteProfile(ctx context.Context, name string) error {
	return h.orch.DeleteProfile(ctx, name)
}
func (h *Backend) Workers(ctx context.Context, parent string) ([]dto.WorkerInfo, error) {
	return h.orch.Workers(ctx, parent)
}
func (h *Backend) WorktreePR(ctx context.Context, dir string) (*dto.PRStatus, error) {
	return h.orch.WorktreePR(ctx, dir)
}
func (h *Backend) CreateWorktreePR(ctx context.Context, req dto.WorktreeCreatePRRequest) (*dto.PRStatus, error) {
	return h.orch.CreateWorktreePR(ctx, req)
}

func (h *Backend) Terminals(ctx context.Context) ([]dto.TerminalInfo, error) {
	list, err := h.orch.ListTerminals(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = h.placeTerminal(list[i])
	}
	return list, nil
}

func (h *Backend) CreateTerminal(ctx context.Context, req dto.TerminalCreateRequest) (dto.TerminalInfo, error) {
	info, err := h.orch.CreateTerminal(ctx, req)
	if err != nil {
		return dto.TerminalInfo{}, err
	}
	return h.placeTerminal(info), nil
}

func (h *Backend) AttachTerminal(ctx context.Context, clientID string, req dto.TerminalAttachRequest) (dto.TerminalInfo, []byte, <-chan []byte, func(), error) {
	info, snap, out, detach, err := h.orch.AttachTerminal(ctx, clientID, req)
	if err != nil {
		return dto.TerminalInfo{}, nil, nil, nil, err
	}
	return h.placeTerminal(info), snap, out, detach, nil
}

func (h *Backend) TerminalInput(ctx context.Context, id string, data []byte) error {
	return h.orch.TerminalInput(ctx, id, data)
}
func (h *Backend) TerminalResize(ctx context.Context, id string, cols, rows int) error {
	return h.orch.TerminalResize(ctx, id, cols, rows)
}
func (h *Backend) CaptureTerminal(ctx context.Context, id string, lines int) (dto.TerminalCaptureResponse, error) {
	return h.orch.CaptureTerminal(ctx, id, lines)
}
func (h *Backend) KillTerminal(ctx context.Context, id string) error {
	return h.orch.KillTerminal(ctx, id)
}

func (h *Backend) stopWorkIn(ctx context.Context, w dto.WorkspaceInfo) error {
	if w.Directory == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	q := dto.SessionQuery{Directory: w.Directory}
	sessions := map[string]bool{}
	for {
		page, err := h.orch.Sessions(ctx, q)
		if err != nil {
			return err
		}
		for _, sess := range page.Sessions {
			sessions[sess.ID] = true
		}
		if page.Next == "" {
			break
		}
		q.Cursor = page.Next
	}
	if children, err := h.orch.WorkspaceChildSessions(ctx, w.Directory); err == nil {
		for _, id := range children {
			sessions[id] = true
		}
	}
	var failed error
	for id := range sessions {
		if err := h.orch.StopTurn(ctx, id); err != nil {
			failed = errors.Join(failed, fmt.Errorf("stop conversation %s: %w", id, err))
		}
	}
	list, err := h.orch.ListTerminals(ctx)
	if err != nil {
		return errors.Join(failed, err)
	}
	for _, t := range list {
		if t.Running && t.Directory == w.Directory {
			if err := h.orch.KillTerminal(ctx, t.ID); err != nil {
				failed = errors.Join(failed, fmt.Errorf("stop terminal %s: %w", t.ID, err))
			}
		}
	}
	return failed
}

func (h *Backend) forgetWorkIn(ctx context.Context, w dto.WorkspaceInfo) {
	if w.Directory == "" {
		return
	}
	list, err := h.orch.ListTerminals(ctx)
	if err != nil {
		return
	}
	for _, t := range list {
		if t.Directory == w.Directory {
			_ = h.orch.KillTerminal(ctx, t.ID)
		}
	}
}

func (h *Backend) workspaceDir(id, dir string) (string, error) {
	w, ok := h.workspaces.Workspace(id)
	if !ok || w.Archived != 0 {
		return "", fmt.Errorf("no active workspace %s", id)
	}
	if dir != "" && dir != w.Directory {
		return "", errors.New("the directory is not the workspace's")
	}
	return w.Directory, nil
}

func (h *Backend) latestModel(ctx context.Context, q dto.SessionQuery) dto.ModelRef {
	var ref dto.ModelRef
	page, err := h.orch.Sessions(ctx, q)
	if err != nil {
		return ref
	}
	var updated int64
	for _, sess := range page.Sessions {
		if !sess.Model.IsZero() && sess.Updated > updated {
			ref, updated = sess.Model, sess.Updated
		}
	}
	return ref
}

func (h *Backend) workspaceGenerator(ctx context.Context, id string) workspaces.Generator {
	var ref dto.ModelRef
	if dir, err := h.workspaceDir(id, ""); err == nil {
		ref = h.latestModel(ctx, dto.SessionQuery{Directory: dir})
	}
	if ref.IsZero() {
		ref = h.latestModel(ctx, dto.SessionQuery{})
	}
	return h.generator(ref)
}

func (h *Backend) SearchMessages(ctx context.Context, req dto.SearchMessagesRequest) ([]dto.SearchHit, error) {
	if h.search == nil {
		return []dto.SearchHit{}, nil
	}
	hits, err := h.search.Search(ctx, search.Query{
		Text: req.Query, Workspace: req.Workspace, SessionID: req.Session, Limit: req.Limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]dto.SearchHit, len(hits))
	for i, hit := range hits {
		out[i] = dto.SearchHit(hit)
	}
	return out, nil
}

func (h *Backend) InspectSession(ctx context.Context, sessionID string) (dto.SessionInspection, error) {
	insp, err := h.orch.InspectSession(ctx, sessionID)
	if err != nil {
		return dto.SessionInspection{}, err
	}
	insp.Config = h.configProvenanceFor(ctx, sessionID, insp.Directory)
	return insp, nil
}

func (h *Backend) indexAll() {
	if h.search == nil {
		return
	}
	cursor := ""
	for {
		if h.ctx.Err() != nil {
			return
		}
		page, err := h.orch.Sessions(h.ctx, dto.SessionQuery{Cursor: cursor})
		if err != nil {
			return
		}
		for _, sess := range page.Sessions {
			if h.ctx.Err() != nil {
				return
			}
			h.indexSessionAsync(sess.ID)
		}
		if page.Next == "" || page.Next == cursor {
			return
		}
		cursor = page.Next
	}
}

func (h *Backend) indexSessionAsync(sessionID string) {
	if h.search == nil || sessionID == "" {
		return
	}
	h.indexMu.Lock()
	if h.indexActive[sessionID] {
		h.indexPending[sessionID] = true
		h.indexMu.Unlock()
		return
	}
	h.indexActive[sessionID] = true
	h.indexMu.Unlock()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		for {
			h.indexSessionOnce(sessionID)
			h.indexMu.Lock()
			if h.indexPending[sessionID] && h.ctx.Err() == nil {
				delete(h.indexPending, sessionID)
				h.indexMu.Unlock()
				continue
			}
			delete(h.indexPending, sessionID)
			delete(h.indexActive, sessionID)
			h.indexMu.Unlock()
			return
		}
	}()
}

func (h *Backend) indexSessionOnce(sessionID string) {
	entries, err := h.orch.SearchableEntries(h.ctx, sessionID)
	if err != nil {
		return
	}
	rows := make([]search.Entry, len(entries))
	for i, e := range entries {
		wsID := e.Workspace
		if wsID == "" && e.Directory != "" {
			if w, ok := h.workspaces.At(e.Directory); ok {
				wsID = w.ID
			}
		}
		rows[i] = search.Entry{
			SessionID: e.SessionID, Workspace: wsID, Title: e.Title, EntryID: e.EntryID,
			Role: e.Role, Timestamp: e.Timestamp, Body: e.Body,
		}
	}
	_ = h.search.ReplaceSession(h.ctx, sessionID, rows)
}

func (h *Backend) purgeSessionIndex(sessionID string) {
	if h.search == nil || sessionID == "" {
		return
	}
	_ = h.search.DeleteSession(h.ctx, sessionID)
}

func (h *Backend) configProvenanceFor(ctx context.Context, sessionID, dir string) []dto.ConfigProvenance {
	chain := config.Scopes{Session: sessionID}
	if dir != "" {
		if w, ok := h.workspaces.At(dir); ok {
			chain.Workspace = w.ID
			chain.Project = w.Project
		}
	}
	eff, err := h.config.Effective(ctx, chain)
	if err != nil {
		return nil
	}
	return eff.Provenance
}

func workspaceErr(err error) error {
	var pending *workspaces.PendingError
	var teardown *workspaces.TeardownError
	switch {
	case errors.As(err, &pending), errors.As(err, &teardown):
		return fmt.Errorf("%w: %s", ErrWorkUnsaved, err.Error())
	case errors.Is(err, workspaces.ErrUntrusted):
		return fmt.Errorf("%w: %s", ErrUntrusted, err.Error())
	}
	return err
}
