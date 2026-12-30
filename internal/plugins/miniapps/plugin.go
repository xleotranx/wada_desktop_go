// Package miniapps renders agent-authored native Hako OpenUI Lang mini-apps
// inside companion tabs beside the chat, persisting user state in the backend and
// routing @ToAssistant actions back to the active conversation.
package miniapps

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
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

// Plugin hosts Hako mini-app panes, the workspace Mini-Apps browser tab, and
// the workspace Mini-Apps work section.
type Plugin struct {
	ctx   *kernel.Context
	svc   contract.Service
	ws    workspace.Service
	chat  chat.Controller
	agent agent.Service

	scope   *kernel.Scope
	attempt uint64
	lists   map[string]*wsList
	apps    map[string]*appEntry
}

type wsList struct {
	apps    []contract.App
	loading bool
	loaded  bool
	err     string
	job     kernel.Task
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
	if cur == nil || cur.app == nil || (gen >= 0 && cur.saveGen != gen) || !cur.dirty || cur.saving || p.scope == nil {
		return
	}
	cur.dirty = false
	raw, err := json.Marshal(cur.app.State())
	if err != nil || bytes.Equal(raw, cur.lastState) {
		return
	}
	prev := cur.lastState
	cur.lastState = raw
	cur.saving = true
	p.scope.Spawn(func(ctx context.Context) {
		saved, err := p.svc.SetMiniAppState(ctx, id, raw)
		p.ctx.Post(func() {
			c := p.apps[id]
			if c == nil {
				return
			}
			c.saving = false
			if err != nil {
				c.lastState = prev
				c.dirty = true
				c.saveErr = "Could not save mini-app state: " + err.Error()
				p.ctx.Invalidate()
				return
			}
			c.saveErr = ""
			c.meta.Revision = saved.Revision
			c.meta.UpdatedAt = saved.UpdatedAt
			if c.dirty {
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
	p.lists = map[string]*wsList{}
	p.apps = map[string]*appEntry{}

	kernel.On(c, contract.Updated, p.onUpdated)
	kernel.On(c, contract.OpenRequested, p.onOpen)
	kernel.On(c, chat.Changed, func(chat.Conversation) { p.reloadActiveLists(false) })
	kernel.On(c, workspace.Changed, func(struct{}) { p.reloadActiveLists(false) })
	kernel.On(c, tabs.Changed, func(struct{}) { p.reloadActiveLists(false) })
	kernel.On(c, agent.StatusChanged, func(st agent.Status) {
		if st.State == agent.Ready && st.Attempt != p.attempt {
			p.attempt = st.Attempt
			p.reloadActiveLists(true)
		}
	})

	kernel.Contribute(c, tabs.Panes, contract.PaneKind, 35, tabs.PaneKind{
		Title:  p.tabTitle,
		Icon:   lucide.Sparkles,
		Render: p.renderPane,
		Show:   p.showTab,
	})
	kernel.Contribute(c, kernel.Commands, "miniapps.show", 0, kernel.Command{
		Title: "Mini-Apps",
		Menu:  "View",
		Keys:  []string{"shift+cmd+u"},
		Enabled: func() bool {
			_, ok := kernel.Use(c, tabs.ServiceKey)
			return ok
		},
		Run: p.openList,
	})
	kernel.Contribute(c, tabs.EndActions, "miniapps.show", 8, tabs.EndAction{
		Label:   "Mini-Apps",
		Tooltip: "Mini-Apps  ⇧⌘U",
		Icon:    lucide.Sparkles,
		Run:     p.openList,
	})
	kernel.Contribute(c, chat.Work, "miniapps.list", 45, chat.WorkSection{
		Title:  "Mini-Apps",
		Shown:  func() bool { return len(p.workApps()) > 0 },
		Render: p.renderWorkSection,
	})
	if st := p.agent.Status(); st.State == agent.Ready {
		p.attempt = st.Attempt
		p.reloadActiveLists(true)
	}
	return nil
}

func (p *Plugin) openList() {
	if t, ok := kernel.Use(p.ctx, tabs.ServiceKey); ok {
		t.Open(contract.PaneKind, "", t.Space())
	}
}

func (p *Plugin) tabTitle(ref string) string {
	if ref == "" {
		return "Mini-Apps"
	}
	if entry := p.apps[ref]; entry != nil && entry.meta.Title != "" {
		return entry.meta.Title
	}
	for _, st := range p.lists {
		for _, a := range st.apps {
			if a.ID == ref && a.Title != "" {
				return a.Title
			}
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
	if t.Ref == "" {
		if wsID := p.workspaceIDForDir(t.Folder); wsID != "" {
			p.ensureList(wsID, true)
		}
		return
	}
	id := t.Ref
	entry := p.apps[id]
	if entry != nil && !entry.meta.Archived && entry.meta.Source != "" {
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
		if entry := p.apps[a.ID]; entry != nil {
			entry.meta.Archived = true
			entry.app = nil
			entry.loading = false
			entry.dirty = false
			entry.saving = false
			entry.saveErr = ""
			entry.sendErr = ""
			entry.problem = "Mini-app was deleted."
		}
	} else {
		entry := p.ensureEntry(a)
		entry.problem = ""
	}
	if a.Workspace != "" {
		p.ensureList(a.Workspace, true)
	}
	p.ctx.Invalidate()
}

func (p *Plugin) onOpen(a contract.App) {
	entry := p.ensureEntry(a)
	entry.problem = ""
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

func (p *Plugin) workspaceIDForDir(dir string) string {
	if w, ok := p.ws.At(dir); ok {
		return string(w.ID)
	}
	return ""
}

func (p *Plugin) ensureList(wsID string, force bool) {
	if wsID == "" || p.scope == nil {
		return
	}
	st := p.lists[wsID]
	if st == nil {
		st = &wsList{}
		p.lists[wsID] = st
	}
	if !force && (st.loaded || st.loading) {
		return
	}
	st.loading = true
	kernel.Go(p.scope, &st.job, func(ctx context.Context) ([]contract.App, error) {
		return p.svc.ListMiniApps(ctx, wsID)
	}, func(apps []contract.App, err error) {
		st.loading = false
		if err != nil {
			st.err = err.Error()
			p.ctx.Invalidate()
			return
		}
		st.loaded = true
		st.err = ""
		st.apps = apps
		p.ctx.Invalidate()
	})
}

func (p *Plugin) reloadActiveLists(force bool) {
	if wsID := p.workspaceIDForDir(p.chat.Current().Directory); wsID != "" {
		p.ensureList(wsID, force)
	}
	if t, ok := kernel.Use(p.ctx, tabs.ServiceKey); ok {
		if wsID := p.workspaceIDForDir(t.Space()); wsID != "" {
			p.ensureList(wsID, force)
		}
	}
	if force {
		for wsID := range p.lists {
			p.ensureList(wsID, true)
		}
	}
}

func (p *Plugin) workApps() []contract.App {
	wsID := p.workspaceIDForDir(p.chat.Current().Directory)
	if st := p.lists[wsID]; st != nil {
		return st.apps
	}
	return nil
}

func (p *Plugin) deleteApp(wsID, id string) {
	if p.scope == nil || id == "" {
		return
	}
	p.scope.Spawn(func(ctx context.Context) {
		err := p.svc.DeleteMiniApp(ctx, id)
		p.ctx.Post(func() {
			if err != nil {
				if st := p.lists[wsID]; st != nil {
					st.err = err.Error()
				}
				p.ctx.Invalidate()
				return
			}
			if wsID != "" {
				p.ensureList(wsID, true)
			}
			p.ctx.Invalidate()
		})
	})
}

func (p *Plugin) renderPane(c *ui.Context, t tabs.Tab) {
	if t.Ref == "" {
		p.renderListPane(c, t)
		return
	}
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

func (p *Plugin) renderListPane(c *ui.Context, t tabs.Tab) {
	pal := native.PaletteFor(c)
	wsID := p.workspaceIDForDir(t.Folder)
	st := p.lists[wsID]
	ui.Column(c.Key("miniapps-list-"+t.Folder)).Fill().Padding(20, 24).Gap(12).Background(pal.Bg).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "Mini-Apps").FontSize(16).FontWeight(600).TextColor(pal.Text)
				ui.Text(c, cmp.Or(p.ws.Name(t.Folder), "Workspace")).FontSize(12).TextColor(pal.Muted).SingleLine().Ellipsis("…")
			})
			c.Key("refresh")
			native.Button(c, "Refresh", native.ButtonSecondary).Disabled(wsID == "" || (st != nil && st.loading)).OnClick(func() {
				p.ensureList(wsID, true)
			})
		})
		if wsID == "" {
			ui.Text(c, "Select a workspace to view its mini-apps.").FontSize(12.5).TextColor(pal.Muted)
			return
		}
		if st == nil || (!st.loaded && st.loading) {
			ui.Text(c, "Loading mini-apps…").FontSize(12.5).TextColor(pal.Muted)
			return
		}
		if st.err != "" {
			ui.Row(c.Key("err")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, st.err).FontSize(12.5).TextColor(pal.Danger).Grow(1).MinWidth(0)
				c.Key("retry")
				native.Button(c, "Retry", native.ButtonSecondary).OnClick(func() {
					p.ensureList(wsID, true)
				})
			})
		}
		if len(st.apps) == 0 {
			ui.Text(c, "No mini-apps in this workspace yet. Ask the agent to create one, or use /miniapp in chat.").
				FontSize(12.5).TextColor(pal.Muted)
			return
		}
		c.Key("miniapps-list-scroll")
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				for _, a := range st.apps {
					app := a
					c.Key(app.ID)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(10, 12).Radius(8).Background(pal.Raised).Children(func() {
						ui.Icon(c, lucide.Sparkles()).FontSize(14).TextColor(pal.Muted).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, cmp.Or(app.Title, "Mini-App")).FontSize(13).FontWeight(500).TextColor(pal.Text).SingleLine().Ellipsis("…")
							meta := "rev " + strconv.FormatInt(app.Revision, 10)
							if app.UpdatedAt > 0 {
								meta += " · updated " + time.UnixMilli(app.UpdatedAt).Local().Format("Jan 2, 15:04")
							}
							ui.Text(c, meta).FontSize(11.5).TextColor(pal.Faint).SingleLine().Ellipsis("…")
						})
						c.Key("open")
						native.Button(c, "Open", native.ButtonSecondary).OnClick(func() {
							p.onOpen(app)
						})
						c.Key("delete")
						native.Button(c, "Delete", native.ButtonGhost).TextColor(pal.Muted).OnClick(func() {
							p.deleteApp(wsID, app.ID)
						})
					})
				}
			})
		})
	})
}

func (p *Plugin) renderWorkSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	wsID := p.workspaceIDForDir(p.chat.Current().Directory)
	apps := p.workApps()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for _, a := range apps {
			app := a
			c.Key("miniapp-row-" + app.ID)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(4).Children(func() {
				c.Key("open")
				native.Button(c, app.Title, native.ButtonGhost).OnClick(func() {
					p.onOpen(app)
				})
				c.Key("delete")
				native.Button(c, "Delete", native.ButtonGhost).TextColor(pal.Muted).OnClick(func() {
					p.deleteApp(wsID, app.ID)
				})
			})
		}
	})
}
