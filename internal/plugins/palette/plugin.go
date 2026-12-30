// Package palette is All chats (⌘K): one search box over the conversations
// started in this app, the folders they belong to, and every registered
// command. With nothing typed it lists the conversations open in tabs, the
// latest others, the folders, then the commands. Commands come straight from
// kernel.Commands, so a command another plugin contributes is in the palette
// without that plugin knowing about it.
package palette

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/sessiondebug"
	"wada-desktop-go/internal/contract/tabs"
	"wada-desktop-go/internal/contract/workspace"
	lucide "wada-desktop-go/internal/icons"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
)

const (
	openID       = "palette.open"
	groupOpen    = "Open in tabs"
	groupEarlier = "Earlier"
	groupFolders = "Projects"
	groupMsgs    = "Messages"
	groupCmds    = "Commands"
	sessionID    = "session:" // prefixes the item ID of a conversation
	msgHitID     = "msghit:"  // prefixes the item ID of an FTS5 message search hit
	folderID     = "folder:"  // prefixes the item ID of a folder
	recentShown  = 5          // earlier conversations listed before anything is typed
	foldersShown = 5          // folders listed before anything is typed
)

// Plugin is All chats.
//
// Commands need nothing else. Conversations and folders come from the
// workspace record when it is active, so the palette keeps working without
// it; the open tabs come from the tabs service when there is one.
type Plugin struct {
	ctx *kernel.Context

	open  bool
	state commandState
	opts  commandOptions

	// items caches the conversation and folder rows; commands are rebuilt
	// each frame because their Enabled state can change without an event.
	itemsCache []commandItem
	itemsBase  int
	itemsDirty bool

	scope    *kernel.Scope
	msgJob   kernel.Task
	msgQuery string
	msgHits  []sessiondebug.SearchHit
}

// New makes the plugin; the kernel makes one for each activation.
func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID: "palette", Title: "All chats",
		Description: "Find any conversation, folder or command with ⌘K.",
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.scope = c.NewScope()
	p.opts = commandOptions{
		Filter:      filter,
		SearchLabel: "Search commands and conversations", Placeholder: "Search chats, projects and commands",
		ResultsLabel: "Results", EmptyText: "No matching chats, projects or commands",
		OnActivate:    p.activate,
		OnQueryChange: p.updateMessageSearch,
	}
	p.itemsDirty = true
	kernel.On(c, workspace.Changed, func(struct{}) { p.itemsDirty = true })
	kernel.On(c, tabs.Changed, func(struct{}) { p.itemsDirty = true })
	kernel.Contribute(c, shell.Overlays, "palette.dialog", 10, shell.View{Render: p.view})
	kernel.Contribute(c, kernel.Commands, openID, 0, kernel.Command{
		Title: "All Chats…", Menu: "View", Keys: []string{"cmd+k"}, Run: p.toggle})
	return kernel.Contribute(c, tabs.EndActions, "palette.search", 0, tabs.EndAction{
		Label: "All chats", Tooltip: "All chats  ⌘K", Icon: lucide.Search, Run: p.toggle})
}

// toggle opens the palette on an empty search, or closes it. The dialog also
// closes itself on Escape or a press outside, so the query is dropped when
// the palette opens, not when it closes.
func (p *Plugin) toggle() {
	if p.open {
		p.open = false
		return
	}
	p.open = true
	p.state.Query, p.state.ActiveID = "", ""
	p.msgQuery, p.msgHits = "", nil
	p.msgJob.Cancel()
	p.itemsDirty = true
}

// ---- Activation

// activate closes the palette and acts on the item once the handler that
// activated it has returned, so a command that opens a dialog or asks for the
// focus doesn't do it from inside the palette's own event handling.
func (p *Plugin) activate(id string) {
	p.open = false
	p.ctx.Post(func() { p.run(id) })
}

func (p *Plugin) run(id string) {
	if folder, ok := strings.CutPrefix(id, folderID); ok {
		if ctl, ok := kernel.Use(p.ctx, chat.ControllerKey); ok {
			ctl.NewChat(folder)
		}
		return
	}
	if rest, ok := strings.CutPrefix(id, msgHitID); ok {
		sid, _, _ := strings.Cut(rest, ":")
		ctl, ok := kernel.Use(p.ctx, chat.ControllerKey)
		ws, known := kernel.Use(p.ctx, workspace.ServiceKey)
		if !ok || !known {
			return
		}
		if conv, ok := ws.Lookup(agent.SessionID(sid)); ok {
			ctl.Open(conv.Session())
		}
		return
	}
	if sid, ok := strings.CutPrefix(id, sessionID); ok {
		ctl, ok := kernel.Use(p.ctx, chat.ControllerKey)
		ws, known := kernel.Use(p.ctx, workspace.ServiceKey)
		if !ok || !known {
			return
		}
		if conv, ok := ws.Lookup(agent.SessionID(sid)); ok {
			ctl.Open(conv.Session())
		}
		return
	}
	for _, e := range kernel.Items(p.ctx, kernel.Commands) {
		if e.ID != id {
			continue
		}
		kernel.Invoke(p.ctx, e, func(cmd kernel.Command) {
			if cmd.Run != nil && (cmd.Enabled == nil || cmd.Enabled()) {
				cmd.Run()
			}
		})
		return
	}
}

// ---- View

// view draws the dialog; it is called every frame, as the dialog requires.
func (p *Plugin) view(c *ui.Context) {
	var items []commandItem
	if p.open {
		items = p.items()
	}
	commandDialog(c, &p.open, &p.state, items, p.opts, native.DialogOptions{Label: "All chats"})
}

func (p *Plugin) updateMessageSearch(raw string) {
	q := strings.TrimSpace(raw)
	if q == p.msgQuery {
		return
	}
	p.msgQuery = q
	p.msgHits = nil
	p.itemsDirty = true
	if len(q) < 2 {
		p.msgJob.Cancel()
		return
	}
	svc, ok := kernel.Use(p.ctx, sessiondebug.ServiceKey)
	if !ok {
		return
	}
	kernel.Go(p.scope, &p.msgJob, func(ctx context.Context) ([]sessiondebug.SearchHit, error) {
		return svc.SearchMessages(ctx, q, "", "", 10)
	}, func(hits []sessiondebug.SearchHit, err error) {
		if p.msgQuery != q {
			return
		}
		if err != nil {
			p.msgHits = nil
			p.itemsDirty = true
			p.ctx.Invalidate()
			return
		}
		p.msgHits = hits
		p.itemsDirty = true
		p.ctx.Invalidate()
	})
}

// items lists the conversations open in tabs, the other conversations, the
// folders, then the commands.
func (p *Plugin) items() []commandItem {
	if p.itemsDirty {
		p.baseItems()
	}
	items := p.itemsCache[:p.itemsBase]
	for _, e := range kernel.Items(p.ctx, kernel.Commands) {
		if e.ID == openID || e.Value.Run == nil {
			continue
		}
		disabled := false
		if e.Value.Enabled != nil {
			kernel.Invoke(p.ctx, e, func(cmd kernel.Command) { disabled = !cmd.Enabled() })
		}
		item := commandItem{ID: e.ID, Title: e.Value.Title, Group: groupCmds, Disabled: disabled}
		if e.Value.Menu != "" {
			item.Keywords = []string{e.Value.Menu}
		}
		if len(e.Value.Keys) > 0 {
			item.Shortcut = shortcutLabel(e.Value.Keys[0])
		}
		items = append(items, item)
	}
	p.itemsCache = items
	return items
}

func (p *Plugin) baseItems() {
	items := p.itemsCache[:0]
	for _, h := range p.msgHits {
		desc := strings.ReplaceAll(strings.ReplaceAll(h.Snippet, "[", ""), "]", "")
		items = append(items, commandItem{
			ID:          msgHitID + h.SessionID + ":" + h.EntryID,
			Title:       cmp.Or(h.Title, "Untitled chat"),
			Description: desc,
			Group:       groupMsgs,
			Icon:        lucide.Search(),
		})
	}
	if ws, ok := kernel.Use(p.ctx, workspace.ServiceKey); ok {
		inTabs := map[agent.SessionID]bool{}
		if t, ok := kernel.Use(p.ctx, tabs.ServiceKey); ok {
			for _, tab := range t.Tabs() {
				if tab.Kind == tabs.Conversation {
					inTabs[tab.Session] = true
				}
			}
		}
		convs := ws.Conversations()
		counts, latest := map[string]int{}, map[string]int64{}
		var earlier []commandItem
		for _, conv := range convs {
			counts[conv.Directory]++
			latest[conv.Directory] = max(latest[conv.Directory], conv.Updated)
			item := commandItem{ID: sessionID + string(conv.ID), Title: cmp.Or(conv.Title, "Untitled chat"),
				Description: ws.Name(conv.Directory), Group: groupEarlier, Icon: lucide.MessageSquare()}
			if inTabs[conv.ID] {
				item.Group = groupOpen
				items = append(items, item)
				continue
			}
			earlier = append(earlier, item)
		}
		items = append(items, earlier...)
		// The workspaces worked in last come first; the filter shows only the
		// first few before anything is typed.
		spaces := slices.Clone(ws.Workspaces())
		slices.SortStableFunc(spaces, func(a, b agent.Workspace) int {
			return cmp.Compare(max(latest[b.Directory], b.Created), max(latest[a.Directory], a.Created))
		})
		for _, w := range spaces {
			desc := chatsLabel(counts[w.Directory]) + " · " + native.Tilde(w.Directory)
			icon := lucide.Folder()
			// A worktree is a workspace of its project, not a project of
			// its own: say whose.
			if pr, ok := ws.Project(w.Project); ok && w.Isolation != agent.IsolateProject {
				desc = "Workspace of " + pr.Name + " · " + desc
				icon = lucide.GitBranch()
			}
			items = append(items, commandItem{ID: folderID + w.Directory, Title: ws.Name(w.Directory),
				Description: desc, Group: groupFolders, Icon: icon, Keywords: []string{"New chat in"}})
		}
	}
	p.itemsCache = items
	p.itemsBase = len(items)
	p.itemsDirty = false
}

func chatsLabel(n int) string {
	if n == 1 {
		return "1 chat"
	}
	return strconv.Itoa(n) + " chats"
}

// filter matches typed words against titles and menus. With nothing typed it
// lists only the latest few of the conversations not open in tabs, and of
// the folders.
func filter(items []commandItem, query string) []commandItem {
	if strings.TrimSpace(query) != "" {
		var msgs, rest []commandItem
		for _, it := range items {
			if it.Group == groupMsgs {
				msgs = append(msgs, it)
			} else {
				rest = append(rest, it)
			}
		}
		return append(msgs, filterCommands(rest, query)...)
	}
	out := make([]commandItem, 0, len(items))
	earlier, folders := 0, 0
	for _, it := range items {
		switch {
		case it.Group == groupEarlier:
			if earlier == recentShown {
				continue
			}
			earlier++
		case strings.HasPrefix(it.ID, folderID):
			if folders == foldersShown {
				continue
			}
			folders++
		}
		out = append(out, it)
	}
	return out
}

// shortcutLabel spells a command's accelerator the way macOS menus do:
// "cmd+shift+a" is "⇧⌘A".
func shortcutLabel(keys string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(keys)), "+")
	var ctrl, alt, shift, cmd bool
	for _, mod := range parts[:len(parts)-1] {
		switch mod {
		case "ctrl":
			ctrl = true
		case "alt", "option":
			alt = true
		case "shift":
			shift = true
		case "cmd", "cmdorctrl":
			cmd = true
		}
	}
	var b strings.Builder
	for _, m := range []struct {
		on  bool
		sym string
	}{{ctrl, "⌃"}, {alt, "⌥"}, {shift, "⇧"}, {cmd, "⌘"}} {
		if m.on {
			b.WriteString(m.sym)
		}
	}
	key := parts[len(parts)-1]
	if sym, ok := keySymbols[key]; ok {
		key = sym
	} else {
		key = strings.ToUpper(key)
	}
	return b.String() + key
}

var keySymbols = map[string]string{
	"enter": "↩", "escape": "⎋", "esc": "⎋", "tab": "⇥", "space": "Space", "backspace": "⌫", "delete": "⌦",
	"left": "←", "right": "→", "up": "↑", "down": "↓", "pageup": "⇞", "pagedown": "⇟", "home": "↖", "end": "↘",
}
