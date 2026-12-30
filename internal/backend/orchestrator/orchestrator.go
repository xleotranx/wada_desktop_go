// Package orchestrator runs embedded PiG (Chief Agent) workers, Git worktrees
// and the Chief tools inside the desktop app.
package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"wada-desktop-go/internal/backend/config"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/pig"
	"wada-desktop-go/internal/backend/ports"
	"wada-desktop-go/internal/backend/preview"
	"wada-desktop-go/internal/backend/profiles"
	"wada-desktop-go/internal/backend/search"
	"wada-desktop-go/internal/backend/store"
	"wada-desktop-go/internal/backend/terminal"
	"wada-desktop-go/internal/backend/workspaces"
	"wada-desktop-go/internal/backend/worktree"
)

// Options configures an Orchestrator.
type Options struct {
	DataDir    string
	Store      *store.Store
	Config     *config.Service
	Search     *search.Index
	Ports      *ports.Manager
	PiG        *pig.Runtime
	Worktrees  *worktree.Manager
	Preview    *preview.Broker
	Workspaces *workspaces.Service // optional: the Chief tools' workspaces
	Terminals  *terminal.Supervisor
}

type managedWorker struct {
	mu    sync.Mutex
	info  dto.WorkerInfo
	isPiG bool
}

// Orchestrator implements the backend over embedded PiG sessions.
type Orchestrator struct {
	dataDir    string
	store      *store.Store
	search     *search.Index
	ports      *ports.Manager
	pig        *pig.Runtime
	worktrees  *worktree.Manager
	workspaces *workspaces.Service
	preview    *preview.Broker
	terminals  *terminal.Supervisor

	ctx    context.Context
	cancel context.CancelFunc
	events chan dto.Event
	wg     sync.WaitGroup

	mu      sync.Mutex
	closed  bool // set by Close; no worker is added after it
	workers map[string]*managedWorker
	waiters map[string][]chan struct{}
	// firstPrompts are the profiles of embedded conversations that have not
	// had their first message yet.
	firstPrompts map[string]dto.AgentProfile
}

// New creates an Orchestrator and starts forwarding PiG events into its merged stream.
func New(ctx context.Context, opts Options) (*Orchestrator, error) {
	if opts.PiG == nil {
		return nil, errors.New("orchestrator: PiG runtime is required")
	}
	if opts.Worktrees == nil {
		return nil, errors.New("orchestrator: worktree manager is required")
	}
	octx, cancel := context.WithCancel(ctx)
	o := &Orchestrator{
		dataDir:    opts.DataDir,
		store:      opts.Store,
		search:     opts.Search,
		ports:      opts.Ports,
		pig:        opts.PiG,
		worktrees:  opts.Worktrees,
		workspaces: opts.Workspaces,
		preview:    opts.Preview,
		terminals:  opts.Terminals,
		ctx:        octx,
		cancel:     cancel,
		events:     make(chan dto.Event, 512),
		workers:    map[string]*managedWorker{},
		waiters:    map[string][]chan struct{}{},

		firstPrompts: map[string]dto.AgentProfile{},
	}

	o.rehydratePiGWorkers(ctx)

	pigEvents := o.pig.Events()
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		o.pumpPiG(pigEvents)
	}()
	if o.terminals != nil {
		o.wg.Add(1)
		go func() {
			defer o.wg.Done()
			o.pumpTerminals()
		}()
	}
	return o, nil
}

func (o *Orchestrator) Origin() string { return o.pig.Origin() }

func (o *Orchestrator) InspectSession(ctx context.Context, id string) (dto.SessionInspection, error) {
	return o.pig.InspectSession(ctx, id)
}

func (o *Orchestrator) SearchableEntries(ctx context.Context, id string) ([]dto.SearchEntry, error) {
	return o.pig.SearchableEntries(ctx, id)
}

// rehydratePiGWorkers restores durable PiG child conversations into o.workers
// after an app restart so list_agents, read_agent_output, and the Agents UI
// continue showing them.
func (o *Orchestrator) rehydratePiGWorkers(ctx context.Context) {
	children, err := o.pig.Children(ctx)
	if err != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, ch := range children {
		if _, exists := o.workers[ch.Session.ID]; exists {
			continue
		}
		status := dto.WorkerIdle
		if ch.Busy {
			status = dto.WorkerRunning
		}
		var branch, wtPath string
		if o.workspaces != nil {
			if ws, ok := o.workspaces.Active(ch.Session.Directory); ok {
				branch, wtPath = ws.Branch, ws.WorktreeRoot
			}
		}
		o.workers[ch.Session.ID] = &managedWorker{
			isPiG: true,
			info: dto.WorkerInfo{
				ID:            ch.Session.ID,
				ParentSession: ch.Parent,
				Name:          cmp.Or(ch.Session.Title, "PiG"),
				Directory:     ch.Session.Directory,
				Branch:        branch,
				WorktreePath:  wtPath,
				Mode:          cmp.Or(ch.Mode, "ask"),
				Status:        status,
				Updated:       ch.Session.Updated,
			},
		}
	}
}

// Generate asks a model of the embedded PiG runtime for text: ref, or its
// default.
func (o *Orchestrator) Generate(ctx context.Context, ref dto.ModelRef, system, prompt string) (string, error) {
	return o.pig.Generate(ctx, ref, system, prompt)
}

func (o *Orchestrator) Events() <-chan dto.Event { return o.events }

func (o *Orchestrator) Close() error {
	o.cancel()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil
	}
	o.closed = true
	workers := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		workers = append(workers, w)
	}
	o.mu.Unlock()

	for _, w := range workers {
		o.notifyWaiters(w.id())
	}

	err := o.pig.Close()
	if o.terminals != nil {
		if terr := o.terminals.Close(); err == nil {
			err = terr
		}
	}
	o.wg.Wait()
	close(o.events)
	return err
}

func (o *Orchestrator) pumpTerminals() {
	ch := o.terminals.Events()
	for {
		select {
		case <-o.ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			o.emit(ev)
		}
	}
}

func (o *Orchestrator) emit(ev dto.Event) {
	select {
	case o.events <- ev:
	case <-o.ctx.Done():
	}
}

func (o *Orchestrator) pumpPiG(ch <-chan dto.Event) {
	for {
		select {
		case <-o.ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			o.handlePiGWorkerEvent(ev)
			o.emit(ev)
		}
	}
}

func (o *Orchestrator) handlePiGWorkerEvent(ev dto.Event) {
	if ev.Session == "" {
		return
	}
	w := o.getWorker(ev.Session)
	if w == nil || !w.isPiG {
		return
	}
	var (
		workerUpdate *dto.WorkerInfo
		settled      bool
	)
	w.mu.Lock()
	w.info.Updated = time.Now().UnixMilli()
	switch ev.Kind {
	case dto.EventTurnStarted:
		w.info.Status = dto.WorkerRunning
		w.info.LastError = ""
		cp := w.info
		workerUpdate = &cp
	case dto.EventApprovalRequested:
		w.info.Status = dto.WorkerWaitingApproval
		settled = true
		cp := w.info
		workerUpdate = &cp
	case dto.EventTurnSucceeded:
		w.info.Status = dto.WorkerCompleted
		settled = true
		cp := w.info
		workerUpdate = &cp
	case dto.EventTurnInterrupted:
		w.info.Status = dto.WorkerStopped
		settled = true
		cp := w.info
		workerUpdate = &cp
	case dto.EventTurnFailed:
		w.info.Status = dto.WorkerFailed
		w.info.LastError = ev.Error
		settled = true
		cp := w.info
		workerUpdate = &cp
	case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded,
		dto.EventToolStarted, dto.EventToolCalled, dto.EventToolFinished,
		dto.EventInteractionRequested, dto.EventModelChanged, dto.EventSessionRenamed,
		dto.EventSessionDeleted, dto.EventModelsChanged, dto.EventProviderAuth,
		dto.EventWorkerUpdated, dto.EventTerminalUpdated, dto.EventWorkspaceUpdated,
		dto.EventScheduleUpdated, dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
	}
	w.mu.Unlock()
	if workerUpdate != nil {
		o.emitWorker(*workerUpdate)
	}
	if settled {
		o.notifyWaiters(ev.Session)
	}
}

func (w *managedWorker) id() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.info.ID
}

func (w *managedWorker) snapshot() dto.WorkerInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.info
}

func (o *Orchestrator) notifyWaiters(workerID string) {
	o.mu.Lock()
	chans := o.waiters[workerID]
	delete(o.waiters, workerID)
	o.mu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
}

func (o *Orchestrator) subscribeWaiter(workerID string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	o.mu.Lock()
	o.waiters[workerID] = append(o.waiters[workerID], ch)
	o.mu.Unlock()
	return ch, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		list := o.waiters[workerID]
		for i, item := range list {
			if item == ch {
				o.waiters[workerID] = append(list[:i], list[i+1:]...)
				break
			}
		}
	}
}

func (o *Orchestrator) getWorker(id string) *managedWorker {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.workers[id]
}

type spawnWorkerArgs struct {
	ParentSession string
	Name          string
	Directory     string
	Branch        string
	WorktreePath  string
	Mode          string
	Profile       *dto.AgentProfile
}

func (o *Orchestrator) spawnWorker(ctx context.Context, args spawnWorkerArgs) (dto.WorkerInfo, error) {
	dir := args.Directory
	if dir == "" {
		dir = args.WorktreePath
	}
	if dir == "" {
		return dto.WorkerInfo{}, errors.New("worker directory is required")
	}
	mode := args.Mode
	if mode == "" {
		mode = "ask"
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		name = "PiG"
	}
	var model dto.ModelRef
	if args.Profile != nil {
		model = args.Profile.Model
		if model.Variant == "" && args.Profile.Effort != "" {
			model.Variant = args.Profile.Effort
		}
	}
	sess, err := o.pig.Spawn(ctx, dto.SpawnRequest{
		Parent:    args.ParentSession,
		Name:      name,
		Directory: dir,
		Model:     model,
		Mode:      mode,
	})
	if err != nil {
		return dto.WorkerInfo{}, err
	}
	info := dto.WorkerInfo{
		ID:            sess.ID,
		ParentSession: args.ParentSession,
		Name:          name,
		Directory:     dir,
		Branch:        args.Branch,
		WorktreePath:  args.WorktreePath,
		Mode:          mode,
		Status:        dto.WorkerIdle,
		Updated:       time.Now().UnixMilli(),
	}
	w := &managedWorker{isPiG: true, info: info}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		_ = o.pig.Delete(ctx, sess.ID)
		return dto.WorkerInfo{}, errors.New("orchestrator is shutting down")
	}
	o.workers[sess.ID] = w
	if args.Profile != nil {
		o.firstPrompts[sess.ID] = *args.Profile
	}
	o.mu.Unlock()
	o.emitWorker(info)
	return info, nil
}

// ---- worker and worktree operations ----

func (o *Orchestrator) Workers(_ context.Context, parentSession string) ([]dto.WorkerInfo, error) {
	o.mu.Lock()
	list := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		list = append(list, w)
	}
	o.mu.Unlock()

	var out []dto.WorkerInfo
	for _, w := range list {
		info := w.snapshot()
		if parentSession != "" && info.ParentSession != parentSession {
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Updated != out[j].Updated {
			return out[i].Updated > out[j].Updated
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (o *Orchestrator) WorktreePR(ctx context.Context, dir string) (*dto.PRStatus, error) {
	return o.worktrees.PRStatus(ctx, dir)
}

func (o *Orchestrator) CreateWorktreePR(ctx context.Context, req dto.WorktreeCreatePRRequest) (*dto.PRStatus, error) {
	return o.worktrees.CreatePR(ctx, req)
}

// ---- terminal operations ----

func (o *Orchestrator) ListTerminals(ctx context.Context) ([]dto.TerminalInfo, error) {
	if o.terminals == nil {
		return []dto.TerminalInfo{}, nil
	}
	return o.terminals.List(ctx)
}

func (o *Orchestrator) CreateTerminal(ctx context.Context, req dto.TerminalCreateRequest) (dto.TerminalInfo, error) {
	if o.terminals == nil {
		return dto.TerminalInfo{}, errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Create(ctx, req)
}

func (o *Orchestrator) AttachTerminal(ctx context.Context, clientID string, req dto.TerminalAttachRequest) (dto.TerminalInfo, []byte, <-chan []byte, func(), error) {
	if o.terminals == nil {
		return dto.TerminalInfo{}, nil, nil, nil, errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Attach(ctx, clientID, req)
}

func (o *Orchestrator) TerminalInput(ctx context.Context, id string, data []byte) error {
	if o.terminals == nil {
		return errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Input(ctx, id, data)
}

func (o *Orchestrator) TerminalResize(ctx context.Context, id string, cols, rows int) error {
	if o.terminals == nil {
		return errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Resize(ctx, id, cols, rows)
}

func (o *Orchestrator) CaptureTerminal(ctx context.Context, id string, lines int) (dto.TerminalCaptureResponse, error) {
	if o.terminals == nil {
		return dto.TerminalCaptureResponse{}, errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Capture(ctx, id, lines)
}

func (o *Orchestrator) KillTerminal(ctx context.Context, id string) error {
	if o.terminals == nil {
		return errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Kill(ctx, id)
}

// ---- backend delegation + worker routing ----

func (o *Orchestrator) Sessions(ctx context.Context, q dto.SessionQuery) (dto.SessionPage, error) {
	page, err := o.pig.Sessions(ctx, q)
	if err != nil {
		return dto.SessionPage{}, err
	}
	return page, nil
}

func (o *Orchestrator) Create(ctx context.Context, req dto.CreateSessionRequest) (dto.Session, error) {
	var prof *dto.AgentProfile
	if req.Profile != "" {
		p, err := profiles.Find(o.dataDir, req.Directory, req.Profile)
		if err != nil {
			return dto.Session{}, err
		}
		prof = &p
		req.Mode = cmp.Or(req.Mode, p.Mode)
		req.Title = cmp.Or(req.Title, p.Name)
		if req.Model.IsZero() && !p.Model.IsZero() {
			req.Model = p.Model
		}
		if req.Model.Variant == "" && p.Effort != "" {
			req.Model.Variant = p.Effort
		}
	}
	s, err := o.pig.Create(ctx, req)
	if err == nil && prof != nil && strings.TrimSpace(prof.Instructions) != "" {
		o.mu.Lock()
		o.firstPrompts[s.ID] = *prof
		o.mu.Unlock()
	}
	return s, err
}

func (o *Orchestrator) Messages(ctx context.Context, id string) ([]dto.Message, error) {
	msgs, _, err := o.MessageSnapshot(ctx, id)
	return msgs, err
}

func (o *Orchestrator) MessageSnapshot(ctx context.Context, id string) ([]dto.Message, string, error) {
	return o.pig.MessageSnapshot(ctx, id)
}

func (o *Orchestrator) Send(ctx context.Context, req dto.SendRequest) (dto.SendDisposition, error) {
	if w := o.getWorker(req.Session); w != nil && w.isPiG {
		w.mu.Lock()
		w.info.Status = dto.WorkerRunning
		w.info.LastError = ""
		w.info.Updated = time.Now().UnixMilli()
		running := w.info
		w.mu.Unlock()
		o.emitWorker(running)
	}
	o.mu.Lock()
	prof, first := o.firstPrompts[req.Session]
	o.mu.Unlock()
	if !first {
		return o.pig.Send(ctx, req)
	}
	text := req.Text
	req.Text = profiles.Prompt(prof, text)
	disp, err := o.pig.Send(ctx, req)
	if err == nil || !errors.Is(err, pig.ErrNotSent) {
		// Sent, or maybe: either way its first message has gone out.
		o.mu.Lock()
		delete(o.firstPrompts, req.Session)
		o.mu.Unlock()
	}
	return disp, err
}

// Profiles is the agent profiles for an agent starting in dir.
func (o *Orchestrator) Profiles(_ context.Context, dir string) ([]dto.AgentProfile, error) {
	return profiles.Load(o.dataDir, dir)
}

// SaveProfile creates or updates a user-scoped agent profile in agents.json.
func (o *Orchestrator) SaveProfile(_ context.Context, p dto.AgentProfile) error {
	return profiles.SaveUser(o.dataDir, p)
}

// DeleteProfile removes a user-scoped agent profile from agents.json.
func (o *Orchestrator) DeleteProfile(_ context.Context, name string) error {
	return profiles.DeleteUser(o.dataDir, name)
}

// emitWorker reports info to its parent conversation, or to the worker's own
// session when it has no parent.
func (o *Orchestrator) emitWorker(info dto.WorkerInfo) {
	updateSess := info.ParentSession
	if updateSess == "" {
		updateSess = info.ID
	}
	o.emit(dto.Event{Kind: dto.EventWorkerUpdated, Session: updateSess, Worker: &info})
}

// WorkspaceChildSessions lists a workspace's embedded child conversations.
func (o *Orchestrator) WorkspaceChildSessions(ctx context.Context, dir string) ([]string, error) {
	return o.pig.WorkspaceChildSessions(ctx, dir)
}

// StopTurn waits for a conversation to settle.
func (o *Orchestrator) StopTurn(ctx context.Context, id string) error {
	return o.pig.StopTurn(ctx, id)
}

func (o *Orchestrator) Abort(ctx context.Context, id string) error {
	return o.pig.Abort(ctx, id)
}

func (o *Orchestrator) Reply(ctx context.Context, req dto.ReplyRequest) error {
	return o.pig.Reply(ctx, req)
}

func (o *Orchestrator) Rename(ctx context.Context, id, title string) error {
	if err := o.pig.Rename(ctx, id, title); err != nil {
		return err
	}
	if w := o.getWorker(id); w != nil {
		w.mu.Lock()
		w.info.Name = title
		w.info.Updated = time.Now().UnixMilli()
		cp := w.info
		w.mu.Unlock()
		if cp.ParentSession != "" {
			o.emitWorker(cp)
		}
	}
	return nil
}

func (o *Orchestrator) Delete(ctx context.Context, id string) error {
	if w := o.getWorker(id); w != nil {
		o.removeWorker(w)
		return nil
	}
	if err := o.pig.Delete(ctx, id); err != nil {
		return err
	}
	o.mu.Lock()
	delete(o.firstPrompts, id)
	o.mu.Unlock()
	// Workers the conversation spawned would otherwise run on with nothing
	// left that shows them.
	o.mu.Lock()
	workers := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		workers = append(workers, w)
	}
	o.mu.Unlock()
	for _, w := range workers {
		if w.snapshot().ParentSession == id {
			o.removeWorker(w)
		}
	}
	return nil
}

// stopWorker ends w's turn and the turns of the workers it spawned. Unlike
// removeWorker it keeps w and its transcript, so its work can still be
// reviewed.
func (o *Orchestrator) stopWorker(ctx context.Context, w *managedWorker) error {
	id := w.id()
	if err := o.pig.StopTurn(ctx, id); err != nil {
		return err
	}
	o.mu.Lock()
	var children []*managedWorker
	for _, c := range o.workers {
		if c.snapshot().ParentSession == id {
			children = append(children, c)
		}
	}
	o.mu.Unlock()
	for _, c := range children {
		if err := o.stopWorker(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// removeWorker deletes w's PiG conversation and forgets it, and the workers
// it spawned.
func (o *Orchestrator) removeWorker(w *managedWorker) {
	id := w.id()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := o.pig.AbortAndDelete(ctx, id); err != nil {
		log.Printf("orchestrator: delete PiG worker %s: %v", id, err)
	}
	cancel()
	o.mu.Lock()
	delete(o.workers, id)
	delete(o.firstPrompts, id)
	rest := make([]*managedWorker, 0, len(o.workers))
	for _, c := range o.workers {
		rest = append(rest, c)
	}
	o.mu.Unlock()
	o.notifyWaiters(id)
	o.emit(dto.Event{Kind: dto.EventSessionDeleted, Session: id})
	for _, c := range rest {
		if c.snapshot().ParentSession == id {
			o.removeWorker(c)
		}
	}
}

func (o *Orchestrator) Spawn(ctx context.Context, req dto.SpawnRequest) (dto.Session, error) {
	return o.pig.Spawn(ctx, req)
}

func (o *Orchestrator) Rewind(ctx context.Context, id, msg string) (string, error) {
	return o.pig.Rewind(ctx, id, msg)
}

func (o *Orchestrator) Changes(ctx context.Context, id string) ([]dto.FileChange, error) {
	return o.pig.Changes(ctx, id)
}

func (o *Orchestrator) Models(ctx context.Context) ([]dto.Model, error) {
	return o.pig.Models(ctx)
}

func (o *Orchestrator) DefaultModel(ctx context.Context) (dto.ModelRef, error) {
	return o.pig.DefaultModel(ctx)
}

func (o *Orchestrator) SetModel(ctx context.Context, id string, ref dto.ModelRef) error {
	return o.pig.SetModel(ctx, id, ref)
}

func (o *Orchestrator) Modes(ctx context.Context) ([]dto.Mode, error) {
	return o.pig.Modes(ctx)
}

// SessionMode is a PiG conversation's mode.
func (o *Orchestrator) SessionMode(ctx context.Context, id string) (string, error) {
	return o.pig.SessionMode(ctx, id)
}

func (o *Orchestrator) FindFiles(ctx context.Context, dir, query string, limit int) ([]dto.FileEntry, error) {
	return o.pig.FindFiles(ctx, dir, query, limit)
}

func (o *Orchestrator) ReadFile(ctx context.Context, dir, path string) ([]byte, error) {
	return o.pig.ReadFile(ctx, dir, path)
}

func (o *Orchestrator) FitImage(ctx context.Context, ref dto.ModelRef, file dto.File) (int, int, error) {
	return o.pig.FitImage(ctx, ref, file)
}

func (o *Orchestrator) Skills(ctx context.Context, dir string) ([]dto.Skill, error) {
	return o.pig.Skills(ctx, dir)
}

func (o *Orchestrator) Providers(ctx context.Context) ([]dto.ProviderInfo, error) {
	return o.pig.Providers(ctx)
}

func (o *Orchestrator) StartProviderLogin(ctx context.Context, req dto.ProviderLoginStartRequest) (string, error) {
	return o.pig.StartProviderLogin(ctx, req)
}

func (o *Orchestrator) AnswerProviderLogin(ctx context.Context, loginID, value string) error {
	return o.pig.AnswerProviderLogin(ctx, loginID, value)
}

func (o *Orchestrator) CancelProviderLogin(ctx context.Context, loginID string) error {
	return o.pig.CancelProviderLogin(ctx, loginID)
}

func (o *Orchestrator) LogoutProvider(ctx context.Context, providerID string) error {
	return o.pig.LogoutProvider(ctx, providerID)
}

// PendingApprovals lists PiG's pending approvals.
func (o *Orchestrator) PendingApprovals(ctx context.Context) ([]dto.PendingApproval, error) {
	return o.pig.PendingApprovals(ctx)
}

func (o *Orchestrator) PendingInteractions(ctx context.Context, id string) ([]dto.Interaction, error) {
	return o.pig.PendingInteractions(ctx, id)
}

func (o *Orchestrator) AnswerInteraction(ctx context.Context, req dto.InteractionAnswer) error {
	return o.pig.AnswerInteraction(ctx, req)
}
