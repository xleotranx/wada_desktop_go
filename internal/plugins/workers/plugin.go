// Package workers provides desktop UI for choosing the agent harness on new chats,
// monitoring spawned external CLI workers, and inspecting their live transcripts
// and diffs in a drawer.
package workers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	onechat "github.com/oneo-me/onevra/source/components/chat"
	"github.com/xleotranx/wada-kit/contract/settings"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
)

type drawerTab uint8

const (
	tabTranscript drawerTab = iota
	tabDiff
)

// Plugin owns the composer harness picker, the Work panel's Agents section,
// and the Worker Inspector drawer.
type Plugin struct {
	ctx   *kernel.Context
	agent agent.Service
	chat  chat.Controller
	host  shell.Host

	conv    chat.Conversation
	attempt uint64

	harnesses        []agent.Harness
	selectedProvider string
	picker           onechat.PickerState
	loadHarnesses    kernel.Task

	// profiles are the agent profiles of the new chat's folder; the picker
	// offers them beside the harnesses.
	profiles        []agent.Profile
	profilesDir     string
	selectedProfile string
	loadProfiles    kernel.Task
	profEdit        profileEditorState
	saveProfile     kernel.Task
	deleteProfile   kernel.Task

	workers      []agent.Worker
	workersEpoch uint64
	loadWorkers  kernel.Task
	// One task per worker stopped, so one action never cancels another's.
	stopTasks map[agent.SessionID]*kernel.Task

	inspected      agent.SessionID
	drawerTab      drawerTab
	drawerMessages []agent.Message
	drawerChanges  []agent.FileChange
	drawerOpenDiff map[string]bool
	drawerLive     strings.Builder
	drawerLoading  bool
	loadDrawer     kernel.Task
}

func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID:          "workers",
		Title:       "Agents",
		Description: "Select an agent harness, supervise external CLI workers, and inspect their diffs.",
		Requires:    []kernel.Named{agent.ServiceKey, chat.ControllerKey, shell.HostKey},
		Provides:    []kernel.Named{chat.StarterKey},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.agent = kernel.Require(c, agent.ServiceKey)
	p.chat = kernel.Require(c, chat.ControllerKey)
	p.host = kernel.Require(c, shell.HostKey)
	p.selectedProvider = agent.EmbeddedHarness
	p.drawerOpenDiff = map[string]bool{}
	p.stopTasks = map[agent.SessionID]*kernel.Task{}

	p.follow(p.chat.Current())
	kernel.On(c, chat.Changed, p.follow)
	kernel.On(c, agent.StatusChanged, p.onStatusChanged)
	kernel.On(c, agent.WorkerUpdated, p.onWorkerUpdated)
	kernel.On(c, agent.Events, p.onEvents)
	kernel.On(c, kernel.PluginsChanged, func([]kernel.Status) {
		if p.agent.Status().State == agent.Ready {
			p.reloadHarnesses()
			p.reloadProfiles()
			p.reloadWorkspaceState()
		}
	})

	if p.agent.Status().State == agent.Ready {
		p.attempt = p.agent.Status().Attempt
		p.reloadHarnesses()
		p.reloadProfiles()
		p.reloadWorkspaceState()
	}

	if err := kernel.Provide[chat.Starter](c, chat.StarterKey, p); err != nil {
		return err
	}
	// Stamp chosen harness early on new chats before outgoing attachments/models commit.
	kernel.Transform(c, chat.Outgoing, -15, p.outgoing)
	// After every transform that adds files or skills.
	kernel.Transform(c, chat.Outgoing, 5000, p.textOnly)

	kernel.Contribute(c, chat.ComposerOptions, "workers.harness", -10, chat.ComposerOption{
		Title:  "Agent",
		Shown:  p.harnessShown,
		Active: p.activeAgentLabel,
		Render: p.harnessPickerView,
	})
	kernel.Contribute(c, chat.ComposerStrip, "workers.strip", 0, chat.StripView{Shown: p.workShown, Render: p.stripView})
	kernel.Contribute(c, chat.Work, "workers.panel", 15, chat.WorkSection{
		Title:  "Agents",
		Shown:  p.workShown,
		Render: p.workPanelView,
	})
	kernel.Contribute(c, chat.HideWork, "workers.hide-work", 0, func() bool { return p.inspected != "" })
	kernel.Contribute(c, chat.Drawers, "workers.drawer", 10, shell.View{Render: p.drawerView})
	kernel.Contribute(c, settings.Sections, "workers.profiles", 13, settings.Section{
		Title:       "Agents",
		Description: "Named agent profiles (harness, model, effort, mode, and instructions) saved in agents.json.",
		Render:      p.profilesSection,
	})
	c.OnDispose(func() {
		p.saveProfile.Cancel()
		p.deleteProfile.Cancel()
	})
	return nil
}

func (p *Plugin) workShown() bool {
	return p.conv.Session != "" && len(p.workers) > 0
}

func (p *Plugin) onStatusChanged(st agent.Status) {
	if st.State == agent.Ready && st.Attempt != p.attempt {
		p.attempt = st.Attempt
		p.reloadHarnesses()
		p.reloadProfiles()
		p.reloadWorkspaceState()
	}
}

func (p *Plugin) follow(conv chat.Conversation) {
	changedSess := conv.Session != p.conv.Session
	changedDir := conv.Directory != p.conv.Directory
	p.conv = conv
	if !changedSess && !changedDir {
		return
	}
	p.loadWorkers.Cancel()
	p.loadDrawer.Cancel()
	p.workers = nil
	p.workersEpoch++
	if changedSess {
		p.closeDrawer()
	}
	if p.agent.Status().State == agent.Ready {
		p.reloadWorkspaceState()
		if conv.Session == "" && conv.Directory != p.profilesDir {
			p.reloadProfiles()
		}
	}
}

// Starting is the agent the new chat will start, with the chosen profile's
// model and mode.
func (p *Plugin) Starting() chat.Start {
	st := chat.Start{Provider: p.selectedProvider}
	if st.Provider == agent.EmbeddedHarness {
		st.Provider = ""
	}
	if prof, ok := p.profile(p.selectedProfile); ok {
		st.Profile, st.Model, st.Mode = prof.Name, prof.Model, prof.Mode
		if !st.Model.IsZero() && st.Model.Variant == "" {
			st.Model.Variant = prof.Effort
		}
	}
	return st
}

func (p *Plugin) outgoing(d chat.Draft) (chat.Draft, func(), error) {
	if d.Session != "" {
		return d, nil, nil
	}
	if st := p.Starting(); st.Profile != "" {
		// The profile's model and mode come before the composer's, which
		// shows them while the profile is chosen.
		d.Profile = st.Profile
		if !st.Model.IsZero() {
			d.Model = st.Model
		}
		d.Mode = cmp.Or(st.Mode, d.Mode)
	}
	chosen := p.selectedProvider
	if !agent.ExternalHarness(chosen) {
		return d, nil, nil
	}
	for _, h := range p.harnesses {
		if h.ID == chosen && !h.Available {
			return d, nil, fmt.Errorf("%s CLI (%s) is not installed or unavailable on PATH", cmp.Or(h.Name, h.ID), h.Binary)
		}
	}
	if d.Provider == "" {
		d.Provider = chosen
	}
	return d, nil, nil
}

// textOnly refuses binary/file attachments on an external CLI harness's
// conversation; skills are expanded into prompt text by the orchestrator.
func (p *Plugin) textOnly(d chat.Draft) (chat.Draft, func(), error) {
	provider := d.Provider
	if d.Session != "" && d.Session == p.conv.Session {
		provider = cmp.Or(provider, p.conv.Provider)
	}
	if !agent.ExternalHarness(provider) {
		return d, nil, nil
	}
	if len(d.Files) == 0 {
		return d, nil, nil
	}
	return d, nil, fmt.Errorf("%s takes text only; remove the attached files", p.harnessName(provider))
}

func (p *Plugin) harnessName(id string) string {
	for _, h := range p.harnesses {
		if h.ID == id {
			return cmp.Or(h.Name, h.ID)
		}
	}
	return id
}

func (p *Plugin) reloadHarnesses() {
	svc, ok := kernel.Use(p.ctx, agent.HarnessesKey)
	if !ok {
		p.loadHarnesses.Cancel()
		p.harnesses = nil
		return
	}
	kernel.Go(p.ctx, &p.loadHarnesses, func(ctx context.Context) ([]agent.Harness, error) {
		return svc.Harnesses(ctx)
	}, func(list []agent.Harness, err error) {
		if err != nil {
			return
		}
		p.harnesses = list
		p.ctx.Invalidate()
	})
}

// profile is the named profile of the new chat's folder.
func (p *Plugin) profile(name string) (agent.Profile, bool) {
	if name == "" {
		return agent.Profile{}, false
	}
	i := slices.IndexFunc(p.profiles, func(pr agent.Profile) bool { return pr.Name == name })
	if i < 0 {
		return agent.Profile{}, false
	}
	return p.profiles[i], true
}

// choose picks a harness or, with an ID from profileOption, a profile and
// its harness.
func (p *Plugin) choose(id string) {
	name, isProfile := strings.CutPrefix(id, profilePrefix)
	if !isProfile {
		p.selectedProvider, p.selectedProfile = id, ""
		return
	}
	prof, ok := p.profile(name)
	if !ok {
		return
	}
	p.selectedProfile = prof.Name
	p.selectedProvider = cmp.Or(prof.Provider, agent.EmbeddedHarness)
}

// profilePrefix marks a picker option that is a profile, not a harness.
const profilePrefix = "profile:"

func (p *Plugin) reloadProfiles() {
	svc, ok := kernel.Use(p.ctx, agent.ProfilesKey)
	dir := p.conv.Directory
	p.profilesDir = dir
	if !ok {
		p.loadProfiles.Cancel()
		p.profiles = nil
		return
	}
	kernel.Go(p.ctx, &p.loadProfiles, func(ctx context.Context) ([]agent.Profile, error) {
		return svc.Profiles(ctx, dir)
	}, func(list []agent.Profile, err error) {
		if dir != p.profilesDir {
			return
		}
		if err != nil {
			list = nil
		}
		p.profiles = list
		if _, ok := p.profile(p.selectedProfile); !ok && p.selectedProfile != "" {
			p.selectedProfile, p.selectedProvider = "", agent.EmbeddedHarness
		}
		p.ctx.Invalidate()
	})
}

func (p *Plugin) reloadWorkspaceState() {
	if p.conv.Session == "" && p.conv.Directory == "" {
		return
	}
	if p.conv.Session != "" {
		if wsvc, ok := kernel.Use(p.ctx, agent.WorkersKey); ok {
			parent := p.conv.Session
			epoch := p.workersEpoch
			kernel.Go(p.ctx, &p.loadWorkers, func(ctx context.Context) ([]agent.Worker, error) {
				return wsvc.Workers(ctx, parent)
			}, func(list []agent.Worker, err error) {
				if err != nil || parent != p.conv.Session {
					return
				}
				if p.workersEpoch == epoch {
					p.workers = list
				} else {
					for _, w := range list {
						if !slices.ContainsFunc(p.workers, func(cur agent.Worker) bool { return cur.ID == w.ID }) {
							p.workers = append(p.workers, w)
						}
					}
				}
				p.ctx.Invalidate()
			})
		}
	}
}

func (p *Plugin) onWorkerUpdated(w agent.Worker) {
	if w.ParentSession == p.conv.Session && p.conv.Session != "" {
		p.workersEpoch++
		idx := slices.IndexFunc(p.workers, func(cur agent.Worker) bool { return cur.ID == w.ID })
		if idx >= 0 {
			p.workers[idx] = w
		} else {
			p.workers = append([]agent.Worker{w}, p.workers...)
		}
		p.ctx.Invalidate()
	}
	if p.inspected != "" && w.ID == p.inspected {
		if isTerminalWorkerStatus(w.Status) {
			p.loadInspected(w.ID)
		}
		p.ctx.Invalidate()
	}
}

func (p *Plugin) onEvents(batch []agent.Event) {
	if p.inspected == "" {
		return
	}
	reload := false
	changed := false
	for _, ev := range batch {
		if ev.Session != p.inspected {
			continue
		}
		switch ev.Kind {
		case agent.TurnStarted:
			p.drawerLive.Reset()
			changed = true
		case agent.TextDelta:
			if ev.Text != nil && ev.Text.Delta != "" {
				p.drawerLive.WriteString(ev.Text.Delta)
				changed = true
			}
		case agent.TurnSucceeded, agent.TurnFailed, agent.TurnInterrupted:
			p.drawerLive.Reset()
			reload = true
		case agent.TextStarted, agent.TextEnded, agent.ToolStarted, agent.ToolCalled,
			agent.ToolFinished, agent.ApprovalRequested, agent.InteractionRequested,
			agent.ModelChanged, agent.SessionRenamed:
		}
	}
	if reload {
		p.loadInspected(p.inspected)
	} else if changed {
		p.ctx.Invalidate()
	}
}

func (p *Plugin) openDrawer(id agent.SessionID) {
	if id == "" {
		return
	}
	p.inspected = id
	p.drawerMessages = nil
	p.drawerChanges = nil
	p.drawerLive.Reset()
	clear(p.drawerOpenDiff)
	p.loadInspected(id)
}

func (p *Plugin) closeDrawer() {
	p.inspected = ""
	p.drawerMessages = nil
	p.drawerChanges = nil
	p.drawerLive.Reset()
	p.drawerLoading = false
	p.loadDrawer.Cancel()
}

type drawerPayload struct {
	msgs    []agent.Message
	changes []agent.FileChange
}

func (p *Plugin) loadInspected(id agent.SessionID) {
	p.drawerLoading = true
	backend := p.agent
	changesSvc, hasChanges := kernel.Use(p.ctx, agent.ChangesKey)
	kernel.Go(p.ctx, &p.loadDrawer, func(ctx context.Context) (drawerPayload, error) {
		msgs, err := backend.Messages(ctx, id)
		if err != nil {
			return drawerPayload{}, err
		}
		var ch []agent.FileChange
		if hasChanges {
			ch, _ = changesSvc.Changes(ctx, id)
		}
		return drawerPayload{msgs: msgs, changes: ch}, nil
	}, func(res drawerPayload, err error) {
		if id != p.inspected {
			return
		}
		p.drawerLoading = false
		if err == nil {
			p.drawerMessages = res.msgs
			p.drawerChanges = res.changes
		}
		p.ctx.Invalidate()
	})
}

func (p *Plugin) inspectedWorker() (agent.Worker, bool) {
	for _, w := range p.workers {
		if w.ID == p.inspected {
			return w, true
		}
	}
	return agent.Worker{}, false
}

func (p *Plugin) stopWorker(id agent.SessionID) {
	backend := p.agent
	task := p.stopTasks[id]
	if task == nil {
		task = new(kernel.Task)
		p.stopTasks[id] = task
	}
	kernel.Go(p.ctx, task, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, backend.Abort(ctx, id)
	}, func(_ struct{}, err error) {
		delete(p.stopTasks, id)
		if err != nil {
			p.host.Toast(ui.Toast{Title: "Could not stop the agent", Description: err.Error(), Type: components.ToastError})
		}
		p.reloadWorkspaceState()
	})
}

func isTerminalWorkerStatus(st agent.WorkerStatus) bool {
	switch st {
	case agent.WorkerCompleted, agent.WorkerFailed, agent.WorkerStopped:
		return true
	case agent.WorkerIdle, agent.WorkerRunning, agent.WorkerWaitingApproval:
		return false
	}
	return false
}
