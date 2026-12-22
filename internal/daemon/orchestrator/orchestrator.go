// Package orchestrator unifies embedded PiG (Chief Agent) with external CLI
// coding harnesses (ACP, Claude Code, Codex, Pi) and Git worktrees inside wadad.
package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"wada-desktop-go/internal/daemon/config"
	"wada-desktop-go/internal/daemon/harness"
	"wada-desktop-go/internal/daemon/mcp"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/ports"
	"wada-desktop-go/internal/daemon/preview"
	"wada-desktop-go/internal/daemon/profiles"
	"wada-desktop-go/internal/daemon/search"
	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/daemon/terminal"
	"wada-desktop-go/internal/daemon/workspaces"
	"wada-desktop-go/internal/daemon/worktree"
	"wada-desktop-go/internal/protocol"
)

// Options configures a multi-provider Orchestrator.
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
	Registry   *harness.Registry
	Terminals  *terminal.Supervisor
}

type managedWorker struct {
	mu          sync.Mutex
	info        protocol.WorkerInfo
	isPiG       bool
	sess        harness.Session
	msgs        []protocol.Message
	activeText  strings.Builder
	activeTools []protocol.Part
	turnOpen    bool
	// stopped reports that the worker's process has ended, by stop_agent or
	// a daemon restart. It is kept, with its transcript, but takes no prompts.
	stopped bool
	msgSeq  int
	// approvals are the ones still waiting for a reply, by ID.
	approvals   map[string]protocol.Approval
	mcpApproval *chiefApproval
	// mcpToken is the worker's token on the orchestrator's MCP server.
	mcpToken string
	// profile is the agent profile it started as, whose instructions its
	// first prompt begins with.
	profile *protocol.AgentProfile
}

// Orchestrator implements server.Backend and server.OrchestrationBackend across
// embedded PiG sessions and supervised external CLI harness workers.
type Orchestrator struct {
	dataDir    string
	store      *store.Store
	config     *config.Service
	search     *search.Index
	ports      *ports.Manager
	pig        *pig.Runtime
	worktrees  *worktree.Manager
	workspaces *workspaces.Service
	preview    *preview.Broker
	registry   *harness.Registry
	terminals  *terminal.Supervisor
	// mcp serves the Chief tools to external workers; nil when it could not
	// listen.
	mcp *mcp.Server

	ctx    context.Context
	cancel context.CancelFunc
	events chan protocol.Event
	wg     sync.WaitGroup

	mu      sync.Mutex
	closed  bool // set by Close; no worker is added after it
	workers map[string]*managedWorker
	waiters map[string][]chan struct{}
	// firstPrompts are the profiles of embedded conversations that have not
	// had their first message yet.
	firstPrompts map[string]protocol.AgentProfile
}

// New creates an Orchestrator and starts forwarding PiG events into its merged stream.
func New(ctx context.Context, opts Options) (*Orchestrator, error) {
	if opts.PiG == nil {
		return nil, errors.New("orchestrator: PiG runtime is required")
	}
	if opts.Worktrees == nil {
		return nil, errors.New("orchestrator: worktree manager is required")
	}
	if opts.Registry == nil {
		opts.Registry = harness.DefaultRegistry()
		_ = harness.RegisterCustom(opts.Registry, opts.DataDir)
	}
	octx, cancel := context.WithCancel(ctx)
	o := &Orchestrator{
		dataDir:    opts.DataDir,
		store:      opts.Store,
		config:     opts.Config,
		search:     opts.Search,
		ports:      opts.Ports,
		pig:        opts.PiG,
		worktrees:  opts.Worktrees,
		workspaces: opts.Workspaces,
		preview:    opts.Preview,
		registry:   opts.Registry,
		terminals:  opts.Terminals,
		ctx:        octx,
		cancel:     cancel,
		events:     make(chan protocol.Event, 512),
		workers:    map[string]*managedWorker{},
		waiters:    map[string][]chan struct{}{},

		firstPrompts: map[string]protocol.AgentProfile{},
	}
	if srv, err := mcp.Start("wadad"); err == nil {
		o.mcp = srv
	}

	o.rehydratePiGWorkers(ctx)
	o.rehydrateExternalWorkers()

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

func (o *Orchestrator) InspectSession(ctx context.Context, id string) (protocol.SessionInspection, error) {
	return o.pig.InspectSession(ctx, id)
}

func (o *Orchestrator) SearchableEntries(ctx context.Context, id string) ([]protocol.SearchEntry, error) {
	return o.pig.SearchableEntries(ctx, id)
}

// rehydratePiGWorkers restores durable PiG child conversations into o.workers
// after a daemon restart so list_agents, read_agent_output, and the Agents UI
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
		status := protocol.WorkerIdle
		if ch.Busy {
			status = protocol.WorkerRunning
		}
		var branch, wtPath string
		if o.workspaces != nil {
			if ws, ok := o.workspaces.Active(ch.Session.Directory); ok {
				branch, wtPath = ws.Branch, ws.WorktreeRoot
			}
		}
		o.workers[ch.Session.ID] = &managedWorker{
			isPiG: true,
			info: protocol.WorkerInfo{
				ID:            ch.Session.ID,
				ParentSession: ch.Parent,
				Provider:      "pig",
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
func (o *Orchestrator) Generate(ctx context.Context, ref protocol.ModelRef, system, prompt string) (string, error) {
	return o.pig.Generate(ctx, ref, system, prompt)
}

func (o *Orchestrator) Events() <-chan protocol.Event { return o.events }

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
		if w.sess != nil {
			_ = w.sess.Close()
		}
		o.notifyWaiters(w.id())
	}

	err := o.pig.Close()
	if o.mcp != nil {
		_ = o.mcp.Close()
	}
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

func (o *Orchestrator) emit(ev protocol.Event) {
	select {
	case o.events <- ev:
	case <-o.ctx.Done():
	}
}

func (o *Orchestrator) pumpPiG(ch <-chan protocol.Event) {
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

func (o *Orchestrator) handlePiGWorkerEvent(ev protocol.Event) {
	if ev.Session == "" {
		return
	}
	w := o.getWorker(ev.Session)
	if w == nil || !w.isPiG {
		return
	}
	var (
		workerUpdate *protocol.WorkerInfo
		settled      bool
	)
	w.mu.Lock()
	w.info.Updated = time.Now().UnixMilli()
	switch ev.Kind {
	case protocol.EventTurnStarted:
		w.info.Status = protocol.WorkerRunning
		w.info.LastError = ""
		w.turnOpen = true
		cp := w.info
		workerUpdate = &cp
	case protocol.EventApprovalRequested:
		w.info.Status = protocol.WorkerWaitingApproval
		settled = true
		cp := w.info
		workerUpdate = &cp
	case protocol.EventTurnSucceeded:
		w.info.Status = protocol.WorkerCompleted
		w.turnOpen = false
		settled = true
		cp := w.info
		workerUpdate = &cp
	case protocol.EventTurnInterrupted:
		w.info.Status = protocol.WorkerStopped
		w.turnOpen = false
		settled = true
		cp := w.info
		workerUpdate = &cp
	case protocol.EventTurnFailed:
		w.info.Status = protocol.WorkerFailed
		w.info.LastError = ev.Error
		w.turnOpen = false
		settled = true
		cp := w.info
		workerUpdate = &cp
	case protocol.EventTextStarted, protocol.EventTextDelta, protocol.EventTextEnded,
		protocol.EventToolStarted, protocol.EventToolCalled, protocol.EventToolFinished,
		protocol.EventInteractionRequested, protocol.EventModelChanged, protocol.EventSessionRenamed,
		protocol.EventSessionDeleted, protocol.EventModelsChanged, protocol.EventProviderAuth,
		protocol.EventWorkerUpdated, protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated,
		protocol.EventScheduleUpdated, protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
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

func (w *managedWorker) snapshot() protocol.WorkerInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.info
}

func (o *Orchestrator) pumpWorker(w *managedWorker) {
	ch := w.sess.Events()
	for ev := range ch {
		var (
			forward      []protocol.Event
			workerUpdate *protocol.WorkerInfo
			settled      bool
		)

		w.mu.Lock()
		ev.Session = w.info.ID
		now := time.Now().UnixMilli()
		w.info.Updated = now
		parentID := w.info.ParentSession

		switch ev.Kind {
		case protocol.EventTurnStarted:
			w.info.Status = protocol.WorkerRunning
			if len(w.approvals) > 0 {
				w.info.Status = protocol.WorkerWaitingApproval
			}
			w.info.LastError = ""
			w.turnOpen = true
			cp := w.info
			workerUpdate = &cp
			forward = append(forward, ev)

		case protocol.EventTextDelta:
			if ev.Text != nil {
				w.activeText.WriteString(ev.Text.Delta)
			}
			forward = append(forward, ev)

		case protocol.EventToolCalled:
			if ev.Tool != nil {
				tCopy := *ev.Tool
				w.activeTools = append(w.activeTools, protocol.Part{Kind: protocol.PartTool, Tool: &tCopy})
			}
			forward = append(forward, ev)

		case protocol.EventToolFinished:
			if ev.Tool != nil {
				updated := false
				for i := len(w.activeTools) - 1; i >= 0; i-- {
					t := w.activeTools[i].Tool
					if t != nil && t.ID == ev.Tool.ID {
						t.Status = ev.Tool.Status
						t.Command = cmp.Or(ev.Tool.Command, t.Command)
						if len(ev.Tool.Output) > 0 {
							t.Output = slices.Clone(ev.Tool.Output)
						}
						t.Exit = ev.Tool.Exit
						updated = true
						break
					}
				}
				if !updated {
					tCopy := *ev.Tool
					w.activeTools = append(w.activeTools, protocol.Part{Kind: protocol.PartTool, Tool: &tCopy})
				}
			}
			forward = append(forward, ev)

		case protocol.EventApprovalRequested:
			w.info.Status = protocol.WorkerWaitingApproval
			cp := w.info
			workerUpdate = &cp
			if ev.Approval != nil {
				apCopy := *ev.Approval
				apCopy.Session = w.info.ID
				ev.Approval = &apCopy
				if w.approvals == nil {
					w.approvals = map[string]protocol.Approval{}
				}
				w.approvals[apCopy.ID] = apCopy
				if parentID != "" {
					parentEv := ev
					parentEv.Session = parentID
					forward = append(forward, parentEv)
				} else {
					forward = append(forward, ev)
				}
			} else {
				forward = append(forward, ev)
			}

		case protocol.EventTurnSucceeded:
			w.finalizeTurnLocked(protocol.WorkerCompleted, "")
			cp := w.info
			workerUpdate = &cp
			settled = true
			forward = append(forward, ev)

		case protocol.EventTurnFailed:
			errMsg := ev.Error
			if errMsg == "" {
				errMsg = "turn failed"
			}
			w.finalizeTurnLocked(protocol.WorkerFailed, errMsg)
			cp := w.info
			workerUpdate = &cp
			settled = true
			forward = append(forward, ev)

		case protocol.EventTurnInterrupted:
			w.finalizeTurnLocked(protocol.WorkerStopped, "interrupted")
			cp := w.info
			workerUpdate = &cp
			settled = true
			forward = append(forward, ev)

		case protocol.EventTextStarted, protocol.EventTextEnded, protocol.EventToolStarted,
			protocol.EventInteractionRequested, protocol.EventModelChanged, protocol.EventSessionRenamed,
			protocol.EventSessionDeleted, protocol.EventModelsChanged, protocol.EventProviderAuth,
			protocol.EventWorkerUpdated, protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated,
			protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
			forward = append(forward, ev)
		}
		w.mu.Unlock()

		for _, fev := range forward {
			o.emit(fev)
		}
		if workerUpdate != nil {
			updateSess := workerUpdate.ParentSession
			if updateSess == "" {
				updateSess = workerUpdate.ID
			}
			o.emit(protocol.Event{
				Kind:    protocol.EventWorkerUpdated,
				Session: updateSess,
				Worker:  workerUpdate,
			})
		}
		if settled {
			o.persistExternalWorkers()
			o.notifyWaiters(w.id())
		}
	}

	// Stream closed. A turn still open ends here: a deleted worker's is just
	// stopped, but one whose process exited fails, and its clients are told
	// so they stop showing it busy and drop its approvals.
	live := o.getWorker(w.id()) == w
	w.mu.Lock()
	var workerUpdate *protocol.WorkerInfo
	var turnEnd *protocol.Event
	if w.turnOpen {
		if live && !w.stopped {
			const exited = "The worker's process exited during the turn."
			w.finalizeTurnLocked(protocol.WorkerFailed, exited)
			turnEnd = &protocol.Event{Kind: protocol.EventTurnFailed, Session: w.info.ID, Error: exited}
		} else {
			w.finalizeTurnLocked(protocol.WorkerStopped, "")
		}
		cp := w.info
		workerUpdate = &cp
	}
	w.mu.Unlock()
	if turnEnd != nil {
		o.emit(*turnEnd)
	}
	if workerUpdate != nil {
		updateSess := workerUpdate.ParentSession
		if updateSess == "" {
			updateSess = workerUpdate.ID
		}
		o.emit(protocol.Event{
			Kind:    protocol.EventWorkerUpdated,
			Session: updateSess,
			Worker:  workerUpdate,
		})
	}
	o.notifyWaiters(w.id())
}

func (w *managedWorker) finalizeTurnLocked(status protocol.WorkerStatus, lastErr string) {
	w.info.Status = status
	w.info.LastError = lastErr
	w.turnOpen = false
	if w.mcpApproval != nil {
		w.mcpApproval.cancel()
		w.mcpApproval = nil
	}
	clear(w.approvals)
	if m, ok := w.activeMessageLocked(); ok {
		w.msgSeq++
		w.msgs = append(w.msgs, m)
	}
	w.activeText.Reset()
	w.activeTools = nil
}

// activeMessageLocked is the open turn's work so far as the message it
// becomes when the turn ends; ok is false while it has none.
func (w *managedWorker) activeMessageLocked() (protocol.Message, bool) {
	parts := make([]protocol.Part, 0, len(w.activeTools)+1)
	for _, p := range w.activeTools {
		if p.Tool != nil {
			t := *p.Tool
			t.Output = slices.Clone(t.Output)
			p.Tool = &t
		}
		parts = append(parts, p)
	}
	if text := strings.TrimSpace(w.activeText.String()); text != "" {
		parts = append(parts, protocol.Part{Kind: protocol.PartText, Text: text})
	}
	if len(parts) == 0 {
		return protocol.Message{}, false
	}
	return protocol.Message{
		ID:    fmt.Sprintf("%s_m%d", w.info.ID, w.msgSeq+1),
		Role:  protocol.RoleAssistant,
		Parts: parts,
		Model: protocol.ModelRef{Provider: w.info.Provider, ID: w.info.Provider},
	}, true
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
	Provider      string
	Name          string
	Directory     string
	Branch        string
	WorktreePath  string
	Mode          string
	Command       string
	Args          []string
	Env           []string
	Profile       *protocol.AgentProfile
}

func (o *Orchestrator) spawnWorker(ctx context.Context, args spawnWorkerArgs) (protocol.WorkerInfo, error) {
	dir := args.Directory
	if dir == "" {
		dir = args.WorktreePath
	}
	if dir == "" {
		return protocol.WorkerInfo{}, errors.New("worker directory is required")
	}
	mode := args.Mode
	if mode == "" {
		mode = "ask"
	}
	if args.Provider == "pig" {
		name := strings.TrimSpace(args.Name)
		if name == "" {
			name = "PiG"
		}
		var model protocol.ModelRef
		if args.Profile != nil {
			model = args.Profile.Model
			if model.Variant == "" && args.Profile.Effort != "" {
				model.Variant = args.Profile.Effort
			}
		}
		sess, err := o.pig.Spawn(ctx, protocol.SpawnRequest{
			Parent:    args.ParentSession,
			Name:      name,
			Directory: dir,
			Model:     model,
			Mode:      mode,
		})
		if err != nil {
			return protocol.WorkerInfo{}, err
		}
		info := protocol.WorkerInfo{
			ID:            sess.ID,
			ParentSession: args.ParentSession,
			Provider:      "pig",
			Name:          name,
			Directory:     dir,
			Branch:        args.Branch,
			WorktreePath:  args.WorktreePath,
			Mode:          mode,
			Status:        protocol.WorkerIdle,
			Updated:       time.Now().UnixMilli(),
		}
		w := &managedWorker{isPiG: true, info: info, profile: args.Profile}
		o.mu.Lock()
		if o.closed {
			o.mu.Unlock()
			_ = o.pig.Delete(ctx, sess.ID)
			return protocol.WorkerInfo{}, errors.New("orchestrator is shutting down")
		}
		o.workers[sess.ID] = w
		if args.Profile != nil {
			o.firstPrompts[sess.ID] = *args.Profile
		}
		o.mu.Unlock()
		o.emitWorker(info)
		return info, nil
	}

	prov, ok := o.registry.Get(args.Provider)
	if !ok {
		return protocol.WorkerInfo{}, fmt.Errorf("unknown harness provider %q", args.Provider)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		name = prov.Info().Name
	}

	workerID := "wrk_" + uuid.NewString()[:12]
	extraArgs := slices.Clone(args.Args)
	extraEnv := slices.Clone(args.Env)
	if args.Profile != nil {
		extraArgs = append(extraArgs, args.Profile.Args...)
		extraEnv = append(extraEnv, profiles.EnvSlice(args.Profile.Env)...)
	}
	opts := harness.SessionOptions{
		SessionID: workerID,
		Directory: dir,
		Mode:      mode,
		Command:   args.Command,
		Args:      extraArgs,
		Env:       extraEnv,
	}
	if o.config != nil {
		chain := config.Scopes{Session: workerID}
		if o.workspaces != nil {
			if w, ok := o.workspaces.At(dir); ok {
				chain.Workspace = w.ID
				chain.Project = w.Project
			}
		}
		eff, err := o.config.Effective(ctx, chain)
		if err != nil {
			return protocol.WorkerInfo{}, fmt.Errorf("load scoped config: %w", err)
		}
		for _, m := range eff.MCPServers {
			opts.ExtraMCP = append(opts.ExtraMCP, harness.MCPServer{
				Name:  m.Name,
				URL:   m.URL,
				Token: m.Token,
			})
		}
	}
	var token string
	if o.mcp != nil {
		// The worker calls the Chief tools as itself: what it spawns is its
		// own, and it gets no more access than it has.
		cc := pig.ChiefContext{SessionID: workerID, Dir: dir, FullAccess: mode == "full"}
		ep, err := o.mcp.Register(o.mcpTools(cc))
		if err != nil {
			return protocol.WorkerInfo{}, err
		}
		token = ep.Token
		opts.MCP = &harness.MCPServer{Name: mcp.Name, URL: ep.URL, Token: ep.Token}
	}
	sess, err := prov.Start(ctx, opts)
	if err != nil {
		if token != "" {
			o.mcp.Revoke(token)
		}
		return protocol.WorkerInfo{}, err
	}

	info := protocol.WorkerInfo{
		ID:            workerID,
		ParentSession: args.ParentSession,
		Provider:      args.Provider,
		Name:          name,
		Directory:     dir,
		Branch:        args.Branch,
		WorktreePath:  args.WorktreePath,
		Mode:          mode,
		Status:        protocol.WorkerIdle,
		Updated:       time.Now().UnixMilli(),
	}
	w := &managedWorker{info: info, sess: sess, mcpToken: token, profile: args.Profile}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		_ = sess.Close()
		if token != "" {
			o.mcp.Revoke(token)
		}
		return protocol.WorkerInfo{}, errors.New("orchestrator is shutting down")
	}
	o.workers[workerID] = w
	o.wg.Add(1)
	o.mu.Unlock()
	o.persistExternalWorkers()

	go func() {
		defer o.wg.Done()
		o.pumpWorker(w)
	}()

	updateSess := info.ParentSession
	if updateSess == "" {
		updateSess = info.ID
	}
	o.emit(protocol.Event{
		Kind:    protocol.EventWorkerUpdated,
		Session: updateSess,
		Worker:  &info,
	})
	return info, nil
}

// ---- server.OrchestrationBackend methods ----

func (o *Orchestrator) Harnesses(_ context.Context) ([]protocol.HarnessInfo, error) {
	out := []protocol.HarnessInfo{{
		ID:          "pig",
		Name:        "PiG (Chief Agent)",
		Kind:        protocol.HarnessEmbedded,
		Available:   true,
		Description: "Built-in coding agent and multi-harness orchestrator with Wada-managed credentials.",
	}}
	out = append(out, o.registry.List()...)
	return out, nil
}

// SaveHarness adds or updates a custom ACP CLI harness in harnesses.json and registers it live.
func (o *Orchestrator) SaveHarness(_ context.Context, req protocol.HarnessSaveRequest) error {
	cfg, err := harness.SaveCustom(o.dataDir, req.ID, harness.CustomHarnessEntry{
		Name:        req.Name,
		Binary:      req.Binary,
		Args:        req.Args,
		Env:         req.Env,
		Description: req.Description,
	})
	if err != nil {
		return err
	}
	o.registry.Register(harness.NewACPProvider(cfg))
	return nil
}

// DeleteHarness removes a custom ACP CLI harness from harnesses.json and unregisters it.
func (o *Orchestrator) DeleteHarness(_ context.Context, id string) error {
	if err := harness.DeleteCustom(o.dataDir, id); err != nil {
		return err
	}
	o.registry.Unregister(id)
	return nil
}

func (o *Orchestrator) Workers(_ context.Context, parentSession string) ([]protocol.WorkerInfo, error) {
	o.mu.Lock()
	list := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		list = append(list, w)
	}
	o.mu.Unlock()

	var out []protocol.WorkerInfo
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

func (o *Orchestrator) WorktreePR(ctx context.Context, dir string) (*protocol.PRStatus, error) {
	return o.worktrees.PRStatus(ctx, dir)
}

func (o *Orchestrator) CreateWorktreePR(ctx context.Context, req protocol.WorktreeCreatePRRequest) (*protocol.PRStatus, error) {
	return o.worktrees.CreatePR(ctx, req)
}

// ---- server.TerminalBackend methods ----

func (o *Orchestrator) ListTerminals(ctx context.Context) ([]protocol.TerminalInfo, error) {
	if o.terminals == nil {
		return []protocol.TerminalInfo{}, nil
	}
	return o.terminals.List(ctx)
}

func (o *Orchestrator) CreateTerminal(ctx context.Context, req protocol.TerminalCreateRequest) (protocol.TerminalInfo, error) {
	if o.terminals == nil {
		return protocol.TerminalInfo{}, errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Create(ctx, req)
}

func (o *Orchestrator) AttachTerminal(ctx context.Context, clientID string, req protocol.TerminalAttachRequest) (protocol.TerminalInfo, []byte, <-chan []byte, func(), error) {
	if o.terminals == nil {
		return protocol.TerminalInfo{}, nil, nil, nil, errors.New("terminal subsystem is unavailable")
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

func (o *Orchestrator) CaptureTerminal(ctx context.Context, id string, lines int) (protocol.TerminalCaptureResponse, error) {
	if o.terminals == nil {
		return protocol.TerminalCaptureResponse{}, errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Capture(ctx, id, lines)
}

func (o *Orchestrator) KillTerminal(ctx context.Context, id string) error {
	if o.terminals == nil {
		return errors.New("terminal subsystem is unavailable")
	}
	return o.terminals.Kill(ctx, id)
}

// ---- server.Backend delegation + worker routing ----

func (o *Orchestrator) Sessions(ctx context.Context, q protocol.SessionQuery) (protocol.SessionPage, error) {
	page, err := o.pig.Sessions(ctx, q)
	if err != nil {
		return protocol.SessionPage{}, err
	}
	for i := range page.Sessions {
		if page.Sessions[i].Provider == "" {
			page.Sessions[i].Provider = "pig"
		}
	}

	// On first page, include standalone (non-child) external worker sessions.
	if q.Cursor == "" {
		workers, _ := o.Workers(ctx, "")
		for _, w := range workers {
			if w.ParentSession != "" {
				continue
			}
			if q.Directory != "" && q.Directory != w.Directory {
				continue
			}
			if q.Search != "" && !strings.Contains(strings.ToLower(w.Name), strings.ToLower(q.Search)) {
				continue
			}
			page.Sessions = append(page.Sessions, protocol.Session{
				ID:        w.ID,
				Title:     w.Name,
				Directory: w.Directory,
				Provider:  w.Provider,
				Updated:   w.Updated,
				Model:     protocol.ModelRef{Provider: w.Provider, ID: w.Provider},
			})
		}
		sort.Slice(page.Sessions, func(i, j int) bool {
			if page.Sessions[i].Updated != page.Sessions[j].Updated {
				return page.Sessions[i].Updated > page.Sessions[j].Updated
			}
			return page.Sessions[i].ID < page.Sessions[j].ID
		})
	}
	return page, nil
}

func (o *Orchestrator) Create(ctx context.Context, req protocol.CreateSessionRequest) (protocol.Session, error) {
	var prof *protocol.AgentProfile
	if req.Profile != "" {
		p, err := profiles.Find(o.dataDir, req.Directory, req.Profile)
		if err != nil {
			return protocol.Session{}, err
		}
		prof = &p
		req.Provider = cmp.Or(req.Provider, p.Provider)
		req.Mode = cmp.Or(req.Mode, p.Mode)
		req.Title = cmp.Or(req.Title, p.Name)
		if req.Model.IsZero() && !p.Model.IsZero() {
			req.Model = p.Model
		}
		if req.Model.Variant == "" && p.Effort != "" {
			req.Model.Variant = p.Effort
		}
	}
	if req.Provider == "" || req.Provider == "pig" {
		s, err := o.pig.Create(ctx, req)
		if err == nil && s.Provider == "" {
			s.Provider = "pig"
		}
		if err == nil && prof != nil && strings.TrimSpace(prof.Instructions) != "" {
			o.mu.Lock()
			o.firstPrompts[s.ID] = *prof
			o.mu.Unlock()
		}
		return s, err
	}
	info, err := o.spawnWorker(ctx, spawnWorkerArgs{
		Provider:  req.Provider,
		Name:      req.Title,
		Directory: req.Directory,
		Mode:      req.Mode,
		Profile:   prof,
	})
	if err != nil {
		return protocol.Session{}, err
	}
	return protocol.Session{
		ID:        info.ID,
		Title:     info.Name,
		Directory: info.Directory,
		Provider:  info.Provider,
		Updated:   info.Updated,
		Model:     protocol.ModelRef{Provider: info.Provider, ID: info.Provider},
	}, nil
}

func (o *Orchestrator) Messages(ctx context.Context, id string) ([]protocol.Message, error) {
	msgs, _, err := o.MessageSnapshot(ctx, id)
	return msgs, err
}

func (o *Orchestrator) MessageSnapshot(ctx context.Context, id string) ([]protocol.Message, string, error) {
	if w := o.getWorker(id); w != nil && !w.isPiG {
		w.mu.Lock()
		defer w.mu.Unlock()
		msgs := slices.Clone(w.msgs)
		// A turn still going shows the work it has done so far.
		if m, ok := w.activeMessageLocked(); ok && w.turnOpen {
			msgs = append(msgs, m)
		}
		return msgs, "", nil
	}
	return o.pig.MessageSnapshot(ctx, id)
}

func (o *Orchestrator) Send(ctx context.Context, req protocol.SendRequest) (protocol.SendDisposition, error) {
	if w := o.getWorker(req.Session); w != nil && !w.isPiG {
		w.mu.Lock()
		stopped := w.stopped
		w.mu.Unlock()
		if stopped || w.sess == nil {
			return "", fmt.Errorf("%w: this external worker has stopped; spawn a new one", pig.ErrNotSent)
		}
		if err := harnessCanTake(req); err != nil {
			return "", fmt.Errorf("%w: %s %w", pig.ErrNotSent, w.snapshot().Provider, err)
		}
		if len(req.Skills) > 0 {
			extra, err := o.pig.ExpandSkills(ctx, w.snapshot().Directory, req.Skills)
			if err != nil {
				return "", err
			}
			req.Text += extra
		}
		if err := o.clearWorker(ctx, w, req.Deliver); err != nil {
			return "", err
		}
		// Mark the worker running before the prompt goes out, so a wait right
		// after this send cannot see the previous turn's result.
		w.mu.Lock()
		prevStatus, prevErr := w.info.Status, w.info.LastError
		prof := w.profile
		if prof != nil && !slices.ContainsFunc(w.msgs, func(m protocol.Message) bool { return m.Role == protocol.RoleUser }) {
			req.Text = profiles.Prompt(*prof, req.Text)
		}
		w.msgSeq++
		msgID := fmt.Sprintf("%s_m%d", w.info.ID, w.msgSeq)
		w.msgs = append(w.msgs, protocol.Message{ID: msgID, Role: protocol.RoleUser, Text: req.Text})
		w.info.Status = protocol.WorkerRunning
		w.info.LastError = ""
		w.info.Updated = time.Now().UnixMilli()
		running := w.info
		w.mu.Unlock()
		o.emitWorker(running)

		err := w.sess.Send(ctx, req.Text)
		if err == nil {
			return protocol.SendAccepted, nil
		}
		if !errors.Is(err, harness.ErrNotSent) {
			// Part of the prompt may have reached the harness; the outcome is
			// unknown, and the harness reports the turn's end itself.
			return "", err
		}
		w.mu.Lock()
		w.msgs = slices.DeleteFunc(w.msgs, func(m protocol.Message) bool { return m.ID == msgID })
		var restored *protocol.WorkerInfo
		if !w.turnOpen && w.info.Status == protocol.WorkerRunning {
			w.info.Status, w.info.LastError = prevStatus, prevErr
			cp := w.info
			restored = &cp
		}
		w.mu.Unlock()
		if restored != nil {
			o.emitWorker(*restored)
		}
		return "", fmt.Errorf("%w: %w", pig.ErrNotSent, err)
	}
	if w := o.getWorker(req.Session); w != nil && w.isPiG {
		w.mu.Lock()
		w.info.Status = protocol.WorkerRunning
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
func (o *Orchestrator) Profiles(_ context.Context, dir string) ([]protocol.AgentProfile, error) {
	return profiles.Load(o.dataDir, dir)
}

// SaveProfile creates or updates a user-scoped agent profile in agents.json.
func (o *Orchestrator) SaveProfile(_ context.Context, p protocol.AgentProfile) error {
	return profiles.SaveUser(o.dataDir, p)
}

// DeleteProfile removes a user-scoped agent profile from agents.json.
func (o *Orchestrator) DeleteProfile(_ context.Context, name string) error {
	return profiles.DeleteUser(o.dataDir, name)
}

// harnessCanTake refuses what an external CLI harness cannot be given: it
// takes a prompt's text, nothing else.
// clearWorker readies a running worker for a message: an interrupt stops
// its turn and waits for it to end. External harnesses can't be steered, so
// a steer or a queue is refused; a plain send goes to the harness as before.
func (o *Orchestrator) clearWorker(ctx context.Context, w *managedWorker, deliver protocol.Delivery) error {
	busy := func() bool {
		st := w.snapshot().Status
		return st == protocol.WorkerRunning || st == protocol.WorkerWaitingApproval
	}
	if deliver == "" || !busy() {
		return nil
	}
	if deliver != protocol.DeliverInterrupt {
		return fmt.Errorf("%w: %s is running and can only be interrupted", pig.ErrNotSent, w.snapshot().Provider)
	}
	if err := w.sess.Abort(ctx); err != nil {
		return fmt.Errorf("%w: %v", pig.ErrNotSent, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for busy() {
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: the running turn didn't stop", pig.ErrNotSent)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

func harnessCanTake(req protocol.SendRequest) error {
	if len(req.Files) == 0 {
		return nil
	}
	return errors.New("sessions take text only, not attached files")
}

// emitWorker reports info to its parent conversation, or to the worker's own
// session when it has no parent.
func (o *Orchestrator) emitWorker(info protocol.WorkerInfo) {
	updateSess := info.ParentSession
	if updateSess == "" {
		updateSess = info.ID
	}
	o.emit(protocol.Event{Kind: protocol.EventWorkerUpdated, Session: updateSess, Worker: &info})
}

// WorkspaceChildSessions lists embedded side chats and supervised external workers.
func (o *Orchestrator) WorkspaceChildSessions(ctx context.Context, dir string) ([]string, error) {
	ids, err := o.pig.WorkspaceChildSessions(ctx, dir)
	if err != nil {
		return nil, err
	}
	workers, err := o.Workers(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, w := range workers {
		if w.ParentSession != "" && w.Provider != "pig" && w.Directory == dir {
			ids = append(ids, w.ID)
		}
	}
	return ids, nil
}

// StopTurn waits for a workspace conversation or worker to settle.
func (o *Orchestrator) StopTurn(ctx context.Context, id string) error {
	if w := o.getWorker(id); w != nil && !w.isPiG {
		if w.sess == nil {
			return nil
		}
		return o.clearWorker(ctx, w, protocol.DeliverInterrupt)
	}
	return o.pig.StopTurn(ctx, id)
}

func (o *Orchestrator) Abort(ctx context.Context, id string) error {
	if w := o.getWorker(id); w != nil && w.sess != nil {
		return w.sess.Abort(ctx)
	}
	return o.pig.Abort(ctx, id)
}

func (o *Orchestrator) Reply(ctx context.Context, req protocol.ReplyRequest) error {
	if strings.HasPrefix(req.Approval, chiefApprovalPrefix) {
		return o.replyChiefApproval(req)
	}
	if w := o.getWorker(req.Session); w != nil && w.sess != nil {
		if err := w.sess.Reply(ctx, req.Approval, req.Decision); err != nil {
			return err
		}
		w.mu.Lock()
		delete(w.approvals, req.Approval)
		if w.turnOpen && w.info.Status == protocol.WorkerWaitingApproval && len(w.approvals) == 0 {
			w.info.Status = protocol.WorkerRunning
		}
		w.info.Updated = time.Now().UnixMilli()
		cp := w.info
		w.mu.Unlock()
		o.emitWorker(cp)
		return nil
	}
	return o.pig.Reply(ctx, req)
}

func (o *Orchestrator) Rename(ctx context.Context, id, title string) error {
	if w := o.getWorker(id); w != nil {
		w.mu.Lock()
		w.info.Name = title
		w.info.Updated = time.Now().UnixMilli()
		cp := w.info
		w.mu.Unlock()
		o.emit(protocol.Event{Kind: protocol.EventSessionRenamed, Session: id, Title: title})
		if cp.ParentSession != "" {
			o.emit(protocol.Event{Kind: protocol.EventWorkerUpdated, Session: cp.ParentSession, Worker: &cp})
		}
		return nil
	}
	return o.pig.Rename(ctx, id, title)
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

// stopWorker ends w's turn and, for an external worker, its process and MCP
// token, and stops the workers it spawned. Unlike removeWorker it keeps w and
// its transcript, so its work can still be reviewed.
func (o *Orchestrator) stopWorker(ctx context.Context, w *managedWorker) error {
	id := w.id()
	if w.isPiG {
		if err := o.pig.StopTurn(ctx, id); err != nil {
			return err
		}
	} else {
		w.mu.Lock()
		already := w.stopped
		w.stopped = true
		if w.mcpApproval != nil {
			w.mcpApproval.cancel()
		}
		token := w.mcpToken
		w.mcpToken = ""
		if !w.turnOpen && w.info.Status == protocol.WorkerIdle {
			w.info.Status = protocol.WorkerStopped
		}
		w.info.Updated = time.Now().UnixMilli()
		cp := w.info
		w.mu.Unlock()
		if !already {
			// The pump sees the stream close and ends an open turn as
			// stopped.
			if w.sess != nil {
				_ = w.sess.Close()
			}
			if token != "" {
				o.mcp.Revoke(token)
			}
			o.persistExternalWorkers()
			if cp.ParentSession != "" {
				o.emit(protocol.Event{Kind: protocol.EventWorkerUpdated, Session: cp.ParentSession, Worker: &cp})
			}
		}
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

// removeWorker stops w's process and forgets it, and the workers it spawned
// through its MCP tools.
func (o *Orchestrator) removeWorker(w *managedWorker) {
	id := w.id()
	if w.isPiG {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := o.pig.AbortAndDelete(ctx, id); err != nil {
			log.Printf("orchestrator: delete PiG worker %s: %v", id, err)
		}
		cancel()
	} else {
		w.mu.Lock()
		w.stopped = true
		if w.mcpApproval != nil {
			w.mcpApproval.cancel()
		}
		token := w.mcpToken
		w.mcpToken = ""
		w.mu.Unlock()
		if token != "" {
			o.mcp.Revoke(token)
		}
		if w.sess != nil {
			_ = w.sess.Close()
		}
	}
	o.mu.Lock()
	delete(o.workers, id)
	rest := make([]*managedWorker, 0, len(o.workers))
	for _, c := range o.workers {
		rest = append(rest, c)
	}
	o.mu.Unlock()
	if !w.isPiG {
		o.persistExternalWorkers()
	}
	o.notifyWaiters(id)
	o.emit(protocol.Event{Kind: protocol.EventSessionDeleted, Session: id})
	for _, c := range rest {
		if c.snapshot().ParentSession == id {
			o.removeWorker(c)
		}
	}
}

func (o *Orchestrator) Spawn(ctx context.Context, req protocol.SpawnRequest) (protocol.Session, error) {
	if w := o.getWorker(req.Parent); w != nil {
		return protocol.Session{}, fmt.Errorf("%s sessions cannot start child conversations", w.snapshot().Provider)
	}
	return o.pig.Spawn(ctx, req)
}

func (o *Orchestrator) Rewind(ctx context.Context, id, msg string) (string, error) {
	if o.getWorker(id) != nil {
		return "", errors.New("rewind is only supported on embedded PiG sessions")
	}
	return o.pig.Rewind(ctx, id, msg)
}

func (o *Orchestrator) Changes(ctx context.Context, id string) ([]protocol.FileChange, error) {
	if w := o.getWorker(id); w != nil {
		info := w.snapshot()
		diff, err := o.worktrees.Diff(ctx, info.Directory)
		if err != nil {
			// Directory may not be a Git repo; report empty diff gracefully.
			return nil, nil
		}
		return diff, nil
	}
	return o.pig.Changes(ctx, id)
}

func (o *Orchestrator) Models(ctx context.Context) ([]protocol.Model, error) {
	return o.pig.Models(ctx)
}

func (o *Orchestrator) DefaultModel(ctx context.Context) (protocol.ModelRef, error) {
	return o.pig.DefaultModel(ctx)
}

func (o *Orchestrator) SetModel(ctx context.Context, id string, ref protocol.ModelRef) error {
	if w := o.getWorker(id); w != nil {
		return fmt.Errorf("the model of a %s session is chosen by its CLI", w.snapshot().Provider)
	}
	return o.pig.SetModel(ctx, id, ref)
}

func (o *Orchestrator) Modes(ctx context.Context) ([]protocol.Mode, error) {
	return o.pig.Modes(ctx)
}

// SessionMode is a PiG conversation's mode; an external worker's harness
// keeps its own, so it has none.
func (o *Orchestrator) SessionMode(ctx context.Context, id string) (string, error) {
	if w := o.getWorker(id); w != nil && !w.isPiG {
		return "", nil
	}
	return o.pig.SessionMode(ctx, id)
}

func (o *Orchestrator) FindFiles(ctx context.Context, dir, query string, limit int) ([]protocol.FileEntry, error) {
	return o.pig.FindFiles(ctx, dir, query, limit)
}

func (o *Orchestrator) ReadFile(ctx context.Context, dir, path string) ([]byte, error) {
	return o.pig.ReadFile(ctx, dir, path)
}

func (o *Orchestrator) FitImage(ctx context.Context, ref protocol.ModelRef, file protocol.File) (int, int, error) {
	return o.pig.FitImage(ctx, ref, file)
}

func (o *Orchestrator) Skills(ctx context.Context, dir string) ([]protocol.Skill, error) {
	return o.pig.Skills(ctx, dir)
}

func (o *Orchestrator) Providers(ctx context.Context) ([]protocol.ProviderInfo, error) {
	return o.pig.Providers(ctx)
}

func (o *Orchestrator) StartProviderLogin(ctx context.Context, req protocol.ProviderLoginStartRequest) (string, error) {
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

// PendingApprovals lists PiG's pending approvals and the workers'. A worker's
// is shown in its parent conversation, as its approval events are.
func (o *Orchestrator) PendingApprovals(ctx context.Context) ([]protocol.PendingApproval, error) {
	out, err := o.pig.PendingApprovals(ctx)
	if err != nil {
		return nil, err
	}
	o.mu.Lock()
	workers := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		workers = append(workers, w)
	}
	o.mu.Unlock()
	for _, w := range workers {
		w.mu.Lock()
		shownIn := cmp.Or(w.info.ParentSession, w.info.ID)
		for _, ap := range w.approvals {
			ap.Resources = slices.Clone(ap.Resources)
			out = append(out, protocol.PendingApproval{ShownIn: shownIn, Approval: ap})
		}
		w.mu.Unlock()
	}
	return out, nil
}

func (o *Orchestrator) PendingInteractions(ctx context.Context, id string) ([]protocol.Interaction, error) {
	if o.getWorker(id) != nil {
		return nil, nil
	}
	return o.pig.PendingInteractions(ctx, id)
}

func (o *Orchestrator) AnswerInteraction(ctx context.Context, req protocol.InteractionAnswer) error {
	return o.pig.AnswerInteraction(ctx, req)
}
