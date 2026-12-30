// Package miniapps renders agent-authored native Hako OpenUI Lang mini-apps
// inside companion tabs beside the chat, persisting user state in the backend and
// routing @ToAssistant actions back to the active conversation.
package miniapps

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/hako/miniapp"
	"github.com/xleotranx/hako/openui"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	contract "wada-desktop-go/internal/contract/miniapps"
	"wada-desktop-go/internal/contract/tabs"
	"wada-desktop-go/internal/contract/workspace"
	lucide "wada-desktop-go/internal/icons"
)

// Plugin hosts Hako mini-app panes and the workspace Mini-Apps work section.
type Plugin struct {
	ctx   *kernel.Context
	svc   contract.Service
	ws    workspace.Service
	chat  chat.Controller
	agent agent.Service

	scope   *kernel.Scope
	wsID    string
	list    []contract.App
	listJob kernel.Task
	apps    map[string]*appEntry
}

type appEntry struct {
	meta      contract.App
	app       *miniapp.App
	loading   bool
	problem   string
	saveErr   string
	sendErr   string
	lastState []byte
	saveGen   int
	saving    bool
	dirty     bool
}

type entryHost struct {
	p  *Plugin
	id string
}

func (h entryHost) Fetch(f openui.Fetch) {
	args, _ := json.Marshal(f.Args)
	fetchID := f.ID
	tool := f.Tool
	h.p.ctx.Post(func() {
		entry := h.p.apps[h.id]
		if entry == nil || h.p.scope == nil {
			return
		}
		wsID := entry.meta.Workspace
		h.p.scope.Spawn(func(ctx context.Context) {
			raw, err := h.p.svc.QueryMiniApp(ctx, wsID, tool, args)
			var decoded any
			if err == nil && len(raw) > 0 {
				_ = json.Unmarshal(raw, &decoded)
			}
			h.p.ctx.Post(func() {
				if cur := h.p.apps[h.id]; cur != nil && cur.app != nil {
					cur.app.Deliver(fetchID, decoded, err)
					h.p.ctx.Invalidate()
				}
			})
		})
	})
}

func (h entryHost) Event(e openui.Event) {
	if e.Type != openui.EventMessage || e.Message == "" {
		return
	}
	text := e.Message
	h.p.ctx.Post(func() {
		entry := h.p.apps[h.id]
		if entry == nil {
			return
		}
		msg := fmt.Sprintf("[Mini-app %q]: %s", entry.meta.Title, text)
		conv := h.p.chat.Current()
		if conv.Session == "" {
			draft := strings.TrimRight(h.p.chat.DraftText(), "\n")
			if strings.TrimSpace(draft) != "" {
				draft += "\n\n"
			}
			h.p.chat.SetDraft(draft + msg)
			entry.sendErr = ""
			h.p.ctx.Invalidate()
			return
		}
		if h.p.scope == nil {
			return
		}
		entry.sendErr = ""
		h.p.scope.Spawn(func(ctx context.Context) {
			_, err := h.p.agent.Send(ctx, agent.Send{Session: conv.Session, Text: msg})
			if err != nil {
				h.p.ctx.Post(func() {
					if cur := h.p.apps[h.id]; cur != nil {
						cur.sendErr = "Message send failed: " + err.Error()
						h.p.ctx.Invalidate()
					}
				})
			}
		})
	})
}

func (h entryHost) Changed() {
	h.p.ctx.Post(func() {
		entry := h.p.apps[h.id]
		if entry == nil || entry.app == nil || h.p.scope == nil {
			return
		}
		state := entry.app.State()
		raw, err := json.Marshal(state)
		if err != nil || bytes.Equal(raw, entry.lastState) {
			return
		}
		entry.lastState = raw
		entry.dirty = true
		entry.saveGen++
		h.p.scheduleSave(h.id, entry.saveGen)
	})
}

func (p *Plugin) scheduleSave(id string, gen int) {
	if p.scope == nil {
		return
	}
	p.scope.Spawn(func(ctx context.Context) {
		timer := time.NewTimer(300 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		p.ctx.Post(func() {
			p.flushSave(id, gen)
		})
	})
}

func (p *Plugin) flushSave(id string, gen int) {
	cur := p.apps[id]
	if cur == nil || (gen >= 0 && cur.saveGen != gen) || !cur.dirty || cur.saving || p.scope == nil {
		return
	}
	cur.saving = true
	payload := append([]byte(nil), cur.lastState...)
	p.scope.Spawn(func(ctx context.Context) {
		saved, err := p.svc.SetMiniAppState(ctx, id, payload)
		p.ctx.Post(func() {
			c := p.apps[id]
			if c == nil {
				return
			}
			c.saving = false
			if err != nil {
				c.dirty = true
				c.saveErr = "Could not save mini-app state: " + err.Error()
				p.ctx.Invalidate()
				return
			}
			c.saveErr = ""
			c.meta.Revision = saved.Revision
			c.meta.UpdatedAt = saved.UpdatedAt
			if bytes.Equal(c.lastState, payload) {
				c.dirty = false
			} else {
				// Edits arrived while saving; flush them next.
				p.flushSave(id, -1)
			}
			p.ctx.Invalidate()
		})
	})
}

// New makes the plugin; the kernel makes one for each activation.
func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID: "miniapps", Title: "Mini-Apps",
		Description: "Native Hako OpenUI Lang mini-apps authored by agents and displayed beside chat.",
		Requires:    []kernel.Named{contract.ServiceKey, workspace.ServiceKey, chat.ControllerKey, agent.ServiceKey},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.svc = kernel.Require(c, contract.ServiceKey)
	p.ws = kernel.Require(c, workspace.ServiceKey)
	p.chat = kernel.Require(c, chat.ControllerKey)
	p.agent = kernel.Require(c, agent.ServiceKey)
	p.scope = c.NewScope()
	p.apps = map[string]*appEntry{}

	kernel.On(c, contract.Updated, p.onUpdated)
	kernel.On(c, contract.OpenRequested, p.onOpen)
	kernel.On(c, chat.Changed, func(chat.Conversation) { p.refreshList() })
	kernel.On(c, workspace.Changed, func(struct{}) { p.refreshList() })
	kernel.On(c, agent.StatusChanged, func(st agent.Status) {
		if st.State == agent.Ready {
			p.refreshList()
		}
	})

	kernel.Contribute(c, tabs.Panes, contract.PaneKind, 35, tabs.PaneKind{
		Title:  p.tabTitle,
		Icon:   lucide.Sparkles,
		Render: p.renderPane,
		Show:   p.showTab,
	})
	kernel.Contribute(c, chat.Work, "miniapps.list", 45, chat.WorkSection{
		Title:  "Mini-Apps",
		Shown:  func() bool { return len(p.list) > 0 },
		Render: p.renderWorkSection,
	})
	p.refreshList()
	return nil
}

func (p *Plugin) tabTitle(ref string) string {
	if entry := p.apps[ref]; entry != nil && entry.meta.Title != "" {
		return entry.meta.Title
	}
	for _, a := range p.list {
		if a.ID == ref && a.Title != "" {
			return a.Title
		}
	}
	return "Mini-App"
}

func (p *Plugin) ensureEntry(meta contract.App) *appEntry {
	entry := p.apps[meta.ID]
	if entry == nil {
		var state map[string]any
		if len(meta.State) > 0 {
			_ = json.Unmarshal(meta.State, &state)
		}
		entry = &appEntry{meta: meta}
		entry.app = miniapp.New(entryHost{p: p, id: meta.ID}, state)
		if raw, err := json.Marshal(state); err == nil {
			entry.lastState = raw
		}
		p.apps[meta.ID] = entry
		if meta.Source != "" {
			entry.app.SetProgram(meta.Source, false)
		}
		return entry
	}
	prevSource := entry.meta.Source
	entry.meta = meta
	if meta.Source != "" && meta.Source != prevSource {
		entry.app.SetProgram(meta.Source, false)
	}
	return entry
}

func (p *Plugin) showTab(t tabs.Tab) {
	id := t.Ref
	if id == "" {
		return
	}
	entry := p.apps[id]
	if entry != nil && entry.meta.Source != "" {
		return
	}
	if entry == nil {
		entry = &appEntry{meta: contract.App{ID: id}, loading: true}
		p.apps[id] = entry
	} else {
		entry.loading = true
	}
	p.scope.Spawn(func(ctx context.Context) {
		meta, err := p.svc.GetMiniApp(ctx, id)
		p.ctx.Post(func() {
			if err != nil {
				if cur := p.apps[id]; cur != nil {
					cur.loading = false
					cur.problem = err.Error()
				}
			} else {
				cur := p.ensureEntry(meta)
				cur.loading = false
				cur.problem = ""
			}
			p.ctx.Invalidate()
		})
	})
}

func (p *Plugin) onUpdated(a contract.App) {
	if a.Archived {
		delete(p.apps, a.ID)
	} else {
		p.ensureEntry(a)
	}
	if a.Workspace == p.wsID {
		p.reloadList()
	}
	p.ctx.Invalidate()
}

func (p *Plugin) onOpen(a contract.App) {
	p.ensureEntry(a)
	folder := ""
	if w, ok := p.ws.Workspace(agent.WorkspaceID(a.Workspace)); ok {
		folder = w.Directory
	} else if conv := p.chat.Current(); conv.Directory != "" {
		folder = conv.Directory
	}
	if t, ok := kernel.Use(p.ctx, tabs.ServiceKey); ok {
		t.OpenBeside(contract.PaneKind, a.ID, folder)
	}
}

func (p *Plugin) currentWorkspaceID() string {
	dir := p.chat.Current().Directory
	if w, ok := p.ws.At(dir); ok {
		return string(w.ID)
	}
	return ""
}

func (p *Plugin) refreshList() {
	id := p.currentWorkspaceID()
	if id == p.wsID {
		return
	}
	p.wsID = id
	p.list = nil
	if id != "" {
		p.reloadList()
	}
}

func (p *Plugin) reloadList() {
	wsID := p.wsID
	if wsID == "" {
		return
	}
	kernel.Go(p.scope, &p.listJob, func(ctx context.Context) ([]contract.App, error) {
		return p.svc.ListMiniApps(ctx, wsID)
	}, func(apps []contract.App, err error) {
		if err != nil || p.wsID != wsID {
			return
		}
		p.list = apps
		p.ctx.Invalidate()
	})
}

func (p *Plugin) renderPane(c *ui.Context, t tabs.Tab) {
	pal := native.PaletteFor(c)
	c.Key("miniapp-" + t.Ref)
	entry := p.apps[t.Ref]
	if entry == nil || entry.loading {
		ui.Column(c).Fill().Padding(20).Children(func() {
			ui.Text(c, "Loading mini-app…").TextColor(pal.Muted)
		})
		return
	}
	if entry.problem != "" {
		ui.Column(c).Fill().Padding(20).Children(func() {
			ui.Text(c, entry.problem).TextColor(pal.Danger)
		})
		return
	}
	if entry.app == nil {
		return
	}
	if entry.saveErr != "" || entry.sendErr != "" {
		ui.Row(c.Key("miniapp-err-"+t.Ref)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			errText := entry.saveErr
			if errText == "" {
				errText = entry.sendErr
			}
			ui.Text(c, errText).FontSize(12).TextColor(pal.Danger).Grow(1).MinWidth(0)
			if entry.saveErr != "" && entry.dirty && !entry.saving {
				native.Button(c, "Retry", native.ButtonSecondary).OnClick(func() {
					p.flushSave(t.Ref, -1)
				})
			}
		})
	}
	c.Key("miniapp-view-" + t.Ref)
	entry.app.View(c, nil)
}

func (p *Plugin) renderWorkSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for _, a := range p.list {
			app := a
			ui.Row(c.Key("miniapp-row-" + app.ID)).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(4).Children(func() {
				native.Button(c, app.Title, native.ButtonGhost).OnClick(func() {
					p.onOpen(app)
				})
				native.Button(c, "Delete", native.ButtonGhost).TextColor(pal.Muted).OnClick(func() {
					p.scope.Spawn(func(ctx context.Context) {
						_ = p.svc.DeleteMiniApp(ctx, app.ID)
					})
				})
			})
		}
	})
}
