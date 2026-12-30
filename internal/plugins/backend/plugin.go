// Package backend opens Wada's embedded PiG backend in-process and provides
// all internal/contract/agent capabilities.
package backend

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"wada-desktop-go/internal/agentstream"
	"wada-desktop-go/internal/backend/dto"
	hostpkg "wada-desktop-go/internal/backend/host"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/browser"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/miniapps"
	"wada-desktop-go/internal/contract/ports"
	"wada-desktop-go/internal/contract/sessiondebug"
	"wada-desktop-go/internal/contract/terminal"
)

var attempts atomic.Uint64

// Plugin owns the embedded backend and exposes it to the UI kernel.
type Plugin struct {
	ctx       *kernel.Context
	shellHost shell.Host
	run       *kernel.Scope
	mu        sync.Mutex
	status    agent.Status
	host      *hostpkg.Backend
	done      chan struct{}
	forwards  map[string]localForward
	history   []cachedMessages // protected by mu, newest first
	providers providerForm
	defaults  defaultsForm
}

func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID:          "backend",
		Title:       "Backend",
		Description: "Runs Wada's embedded PiG coding-agent backend in this app.",
		Locked:      true,
		// Runtime recovery is explicit; a failure must not replay initialization.
		Restart:  &kernel.Restart{},
		Requires: []kernel.Named{shell.HostKey},
		Provides: []kernel.Named{
			agent.ServiceKey,
			browser.PreviewKey,
			agent.ModelsKey,
			agent.ModesKey,
			agent.ChildrenKey,
			agent.FilesKey,
			agent.EditorKey,
			agent.SkillsKey,
			agent.FileTypesKey,
			agent.ImagesKey,
			agent.RewindKey,
			agent.ChangesKey,
			agent.InteractionsKey,
			agent.ProfilesKey,
			agent.SchedulesKey,
			agent.WorkersKey,
			agent.WorktreesKey,
			agent.WorkspacesKey,
			miniapps.ServiceKey,
			ports.ServiceKey,
			sessiondebug.ServiceKey,
			terminal.ServiceKey,
		},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.shellHost = kernel.Require(c, shell.HostKey)
	kernel.Provide[agent.Service](c, agent.ServiceKey, p)
	kernel.Provide[browser.Preview](c, browser.PreviewKey, p)
	kernel.Provide[agent.Models](c, agent.ModelsKey, p)
	kernel.Provide[agent.Modes](c, agent.ModesKey, p)
	kernel.Provide[agent.Children](c, agent.ChildrenKey, p)
	kernel.Provide[agent.Files](c, agent.FilesKey, p)
	kernel.Provide[agent.WorkspaceEditor](c, agent.EditorKey, p)
	kernel.Provide[agent.Skills](c, agent.SkillsKey, p)
	kernel.Provide[agent.FileTypes](c, agent.FileTypesKey, fileTypes{})
	kernel.Provide[agent.Images](c, agent.ImagesKey, p)
	kernel.Provide[agent.Rewinder](c, agent.RewindKey, p)
	kernel.Provide[agent.Changes](c, agent.ChangesKey, p)
	kernel.Provide[agent.Interactions](c, agent.InteractionsKey, p)
	kernel.Provide[agent.Profiles](c, agent.ProfilesKey, p)
	kernel.Provide[agent.Schedules](c, agent.SchedulesKey, p)
	kernel.Provide[agent.Workers](c, agent.WorkersKey, p)
	kernel.Provide[agent.Worktrees](c, agent.WorktreesKey, p)
	kernel.Provide[agent.Workspaces](c, agent.WorkspacesKey, p)
	kernel.Provide[miniapps.Service](c, miniapps.ServiceKey, p)
	kernel.Provide[ports.Service](c, ports.ServiceKey, p)
	kernel.Provide[sessiondebug.Service](c, sessiondebug.ServiceKey, p)
	kernel.Provide[terminal.Service](c, terminal.ServiceKey, terminalService{p: p})
	c.OnDispose(p.drop)
	kernel.Contribute(c, kernel.Commands, "backend.restart", 0, kernel.Command{
		Title: "Restart Backend",
		Menu:  "Agent",
		Run:   p.Restart,
	})
	p.contributeSettings(c)
	kernel.Contribute(c, chat.Requirements, "backend.provider-setup", 0, chat.Requirement{
		Needed: p.providerNeeded,
		Render: p.providerSetup,
	})
	p.connect()
	return nil
}

func (p *Plugin) Status() agent.Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *Plugin) setStatus(st agent.Status) {
	p.mu.Lock()
	p.status = st
	p.mu.Unlock()
	kernel.Emit(p.ctx, agent.StatusChanged, st)
}

func (p *Plugin) setReady(b *hostpkg.Backend, st agent.Status) {
	p.mu.Lock()
	p.host = b
	p.history = nil
	p.status = st
	p.mu.Unlock()
	kernel.Emit(p.ctx, agent.StatusChanged, st)
}

func (p *Plugin) current() (*hostpkg.Backend, error) {
	p.mu.Lock()
	h, st := p.host, p.status
	p.mu.Unlock()
	if h == nil || st.State != agent.Ready {
		return nil, agent.ErrNotConnected
	}
	return h, nil
}

func (p *Plugin) drop() {
	p.mu.Lock()
	run := p.run
	p.run = nil
	p.host = nil
	p.done = nil
	p.history = nil
	p.mu.Unlock()
	p.closeForwards()
	if run != nil {
		run.Dispose()
	}
}

// Restart stops the embedded backend and opens a fresh one.
func (p *Plugin) Restart() { p.connect() }

func (p *Plugin) connect() {
	p.resetLoginState()
	p.resetDefaults()
	p.providers.load.Cancel()
	p.providers.list = nil
	p.providers.loaded = false
	p.providers.err = ""

	p.mu.Lock()
	oldDone := p.done
	p.mu.Unlock()
	p.drop()

	run := p.ctx.NewScope()
	done := make(chan struct{})
	p.mu.Lock()
	p.run = run
	p.done = done
	p.mu.Unlock()

	connecting := agent.Status{
		State:    agent.Connecting,
		Attempt:  attempts.Add(1),
		Endpoint: "Embedded PiG",
	}
	p.setStatus(connecting)

	dataDir := p.shellHost.DataDir()
	run.Spawn(func(ctx context.Context) {
		defer close(done)
		if oldDone != nil {
			select {
			case <-oldDone:
			case <-ctx.Done():
				return
			}
		}
		b, err := hostpkg.Open(ctx, hostpkg.Options{DataDir: dataDir})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			down := connecting
			down.State = agent.Down
			down.Err = err
			run.Post(func() { p.setStatus(down) })
			return
		}
		ready := connecting
		ready.State = agent.Ready
		ready.Origin = b.Origin()
		ready.Version = hostpkg.Version
		ready.Endpoint = "Embedded PiG"

		run.Post(func() {
			if ctx.Err() != nil {
				return
			}
			p.setReady(b, ready)
			p.loadProviders()
			p.loadDefaults(false)
		})
		p.pump(ctx, run, b.Events())
		_ = b.Close()
		if ctx.Err() != nil {
			return
		}
		run.Post(func() {
			p.mu.Lock()
			if p.host == b {
				p.host = nil
				p.history = nil
			}
			p.mu.Unlock()
			p.closeForwards()
			lost := ready
			lost.State = agent.Down
			lost.Err = errors.New("embedded backend stopped")
			p.setStatus(lost)
		})
	})
}

func (p *Plugin) pump(ctx context.Context, run *kernel.Scope, queue <-chan dto.Event) {
	flushBatch := func(batch []agent.Event) bool {
		if len(batch) == 0 {
			return true
		}
		applied := make(chan struct{})
		agentstream.Post(run, batch, applied)
		select {
		case <-applied:
			return true
		case <-ctx.Done():
			return false
		}
	}

	dispatchControl := func(ev dto.Event) {
		switch ev.Kind {
		case dto.EventModelsChanged:
			run.Post(func() {
				kernel.Emit(p.ctx, agent.ModelsChanged, struct{}{})
				p.loadProviders()
			})
		case dto.EventSessionDeleted:
			sess := agent.SessionID(ev.Session)
			run.Post(func() { kernel.Emit(p.ctx, agent.Deleted, sess) })
		case dto.EventProviderAuth:
			authEv := ev.ProviderAuth
			run.Post(func() { p.handleProviderAuth(authEv) })
		case dto.EventWorkerUpdated:
			if ev.Worker != nil {
				w := fromProtoWorker(*ev.Worker)
				run.Post(func() { kernel.Emit(p.ctx, agent.WorkerUpdated, w) })
			}
		case dto.EventTerminalUpdated:
			if ev.Terminal != nil {
				info := fromProtoTerminal(*ev.Terminal)
				run.Post(func() { kernel.Emit(p.ctx, terminal.Updated, info) })
			}
		case dto.EventWorkspaceUpdated:
			var up agent.WorkspaceUpdate
			if ev.Project != nil {
				pr := fromProtoProject(*ev.Project)
				up.Project = &pr
			}
			if ev.Workspace != nil {
				w := fromProtoWorkspace(*ev.Workspace)
				up.Workspace = &w
			}
			run.Post(func() { kernel.Emit(p.ctx, agent.WorkspaceUpdated, up) })
		case dto.EventScheduleUpdated:
			if ev.Schedule != nil {
				sc := fromProtoSchedule(*ev.Schedule)
				run.Post(func() { kernel.Emit(p.ctx, agent.ScheduleUpdated, sc) })
			}
		case dto.EventAppUpdated:
			if ev.App != nil {
				app := *ev.App
				run.Post(func() { p.emitAppUpdated(app) })
			}
		case dto.EventAppOpen:
			if ev.App != nil {
				app := *ev.App
				run.Post(func() { p.emitAppOpen(app) })
			}
		case dto.EventPortsChanged:
			if ev.Ports != nil {
				active := slices.Clone(*ev.Ports)
				run.Post(func() { p.reconcileForwards(active) })
			}
		case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded,
			dto.EventToolStarted, dto.EventToolCalled, dto.EventToolFinished,
			dto.EventApprovalRequested, dto.EventInteractionRequested,
			dto.EventTurnStarted, dto.EventTurnSucceeded,
			dto.EventTurnFailed, dto.EventTurnInterrupted,
			dto.EventModelChanged, dto.EventSessionRenamed:
		}
	}

	isControl := func(kind dto.EventKind) bool {
		switch kind {
		case dto.EventModelsChanged, dto.EventSessionDeleted, dto.EventProviderAuth,
			dto.EventWorkerUpdated, dto.EventTerminalUpdated, dto.EventWorkspaceUpdated,
			dto.EventScheduleUpdated, dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
			return true
		case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded,
			dto.EventToolStarted, dto.EventToolCalled, dto.EventToolFinished,
			dto.EventApprovalRequested, dto.EventInteractionRequested,
			dto.EventTurnStarted, dto.EventTurnSucceeded,
			dto.EventTurnFailed, dto.EventTurnInterrupted,
			dto.EventModelChanged, dto.EventSessionRenamed:
			return false
		}
		return false
	}

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		var (
			batch   []agent.Event
			pending *dto.Event
		)
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-queue:
			if !ok {
				return
			}
			if isControl(ev.Kind) {
				dispatchControl(ev)
				continue
			}
			aev := fromProtoEvent(ev)
			batch = append(batch, aev)
			size := aev.Bytes

			timer.Reset(time.Second / 60)
		collect:
			for len(batch) < 64 && size < 256<<10 {
				select {
				case next, ok := <-queue:
					if !ok {
						timer.Stop()
						_ = flushBatch(batch)
						return
					}
					if isControl(next.Kind) {
						cp := next
						pending = &cp
						break collect
					}
					na := fromProtoEvent(next)
					batch = append(batch, na)
					size += na.Bytes
				case <-timer.C:
					break collect
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			timer.Stop()
		}

		if !flushBatch(batch) {
			return
		}
		if pending != nil {
			dispatchControl(*pending)
		}
	}
}
