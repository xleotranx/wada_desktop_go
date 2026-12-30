// Package workspaces keeps Wada's record of the projects the user works in
// and their workspaces, the working directories conversations and terminals
// run in. The record is read into memory at startup and every change is
// written to the local store before it applies.
package workspaces

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
)

// ErrNotFound reports a project or workspace the record doesn't have, or no
// longer has active.
var ErrNotFound = errors.New("workspaces: not found")

// Store is where the record is saved.
type Store interface {
	Projects(ctx context.Context) ([]store.ProjectRow, error)
	Workspaces(ctx context.Context) ([]store.WorkspaceRow, error)
	PutProject(ctx context.Context, projects []store.ProjectRow, workspaces []store.WorkspaceRow) error
}

// Registry is the record. Its methods are safe for concurrent use; changes are
// made one at a time.
type Registry struct {
	st     Store
	inbox  string
	emitFn func(dto.Event)
	now    func() int64

	mu             sync.Mutex
	projects       map[string]store.ProjectRow
	workspaces     map[string]store.WorkspaceRow
	activeByDir    map[string]string // dir -> active workspace ID
	autoNamedCount int               // active workspaces waiting to be named
}

// Options configures Open.
type Options struct {
	// Inbox is the directory of conversations started without a project. Its
	// project is created when missing and can't be archived.
	Inbox string
	// Emit, when set, receives a workspace_updated event for each project and
	// workspace a change touched, after the change is saved.
	Emit func(dto.Event)
	// Now is the clock in Unix milliseconds; tests replace it.
	Now func() int64
}

// Open reads the record from st and makes sure the inbox project exists.
func Open(ctx context.Context, st Store, opts Options) (*Registry, error) {
	if !filepath.IsAbs(opts.Inbox) {
		return nil, errors.New("workspaces: the inbox needs an absolute directory")
	}
	r := &Registry{
		st:          st,
		inbox:       filepath.Clean(opts.Inbox),
		emitFn:      opts.Emit,
		now:         opts.Now,
		projects:    map[string]store.ProjectRow{},
		workspaces:  map[string]store.WorkspaceRow{},
		activeByDir: map[string]string{},
	}
	if r.now == nil {
		r.now = func() int64 { return time.Now().UnixMilli() }
	}

	projects, err := st.Projects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		r.projects[p.ID] = p
	}
	workspaces, err := st.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, w := range workspaces {
		r.indexWorkspace(store.WorkspaceRow{}, w)
		r.workspaces[w.ID] = w
	}
	if _, _, err := r.AddProject(ctx, r.inbox); err != nil {
		return nil, fmt.Errorf("workspaces: inbox: %w", err)
	}
	return r, nil
}

// ---- Reading

// Projects lists the active projects by name, the inbox last, and with
// archived, the archived ones after them.
func (r *Registry) Projects(archived bool) []dto.ProjectInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []dto.ProjectInfo
	for _, p := range r.projects {
		if p.Archived == 0 || archived {
			out = append(out, r.projectInfo(p))
		}
	}
	slices.SortFunc(out, func(a, b dto.ProjectInfo) int {
		return cmp.Or(compareBool(a.Archived != 0, b.Archived != 0), compareBool(a.Inbox, b.Inbox),
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Root, b.Root),
			strings.Compare(a.ID, b.ID))
	})
	return out
}

// Workspaces lists the active workspaces of project, or of every project when
// project is empty, oldest first; with archived, the archived ones after them.
func (r *Registry) Workspaces(project string, archived bool) []dto.WorkspaceInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []dto.WorkspaceInfo
	for _, w := range r.workspaces {
		if (project == "" || w.Project == project) && (w.Archived == 0 || archived) {
			out = append(out, workspaceInfo(w))
		}
	}
	slices.SortFunc(out, func(a, b dto.WorkspaceInfo) int {
		return cmp.Or(compareBool(a.Archived != 0, b.Archived != 0), cmp.Compare(a.Created, b.Created), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Workspace returns a workspace, archived or not.
func (r *Registry) Workspace(id string) (dto.WorkspaceInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workspaces[id]
	return workspaceInfo(w), ok
}

// Active returns the active workspace at dir.
func (r *Registry) Active(dir string) (dto.WorkspaceInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.activeAt(clean(dir))
	return workspaceInfo(w), ok
}

// Inbox returns the inbox's workspace.
func (r *Registry) Inbox() dto.WorkspaceInfo {
	w, _ := r.Active(r.inbox)
	return w
}

// At returns the workspace a conversation in dir belongs to: the active one
// there, else the one there archived last.
func (r *Registry) At(dir string) (dto.WorkspaceInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.at(clean(dir))
	return workspaceInfo(w), ok
}

func (r *Registry) at(dir string) (store.WorkspaceRow, bool) {
	if w, ok := r.activeAt(dir); ok {
		return w, true
	}
	var last store.WorkspaceRow
	for _, w := range r.workspaces {
		if w.Dir == dir && w.Archived > last.Archived {
			last = w
		}
	}
	return last, last.ID != ""
}

func (r *Registry) activeAt(dir string) (store.WorkspaceRow, bool) {
	w, ok := r.workspaces[r.activeByDir[dir]]
	return w, ok
}

// indexWorkspace updates the directory and auto-name indexes for a row
// replacing old, which may be zero for a new row.
func (r *Registry) indexWorkspace(old, w store.WorkspaceRow) {
	if old.ID != "" {
		if old.Archived == 0 && r.activeByDir[old.Dir] == old.ID {
			delete(r.activeByDir, old.Dir)
		}
		if old.Archived == 0 && old.AutoName {
			r.autoNamedCount--
		}
	}
	if w.Archived == 0 {
		r.activeByDir[w.Dir] = w.ID
		if w.AutoName {
			r.autoNamedCount++
		}
	}
}

func (r *Registry) activeProjectAt(root string) (store.ProjectRow, bool) {
	for _, p := range r.projects {
		if p.Archived == 0 && p.Root == root {
			return p, true
		}
	}
	return store.ProjectRow{}, false
}

func (r *Registry) projectInfo(p store.ProjectRow) dto.ProjectInfo {
	inbox := p.Root == r.inbox
	name := p.Name
	if name == "" && inbox {
		name = "Inbox"
	}
	if name == "" {
		name = filepath.Base(p.Root)
	}
	return dto.ProjectInfo{ID: p.ID, Root: p.Root, Name: name, Inbox: inbox, Created: p.Created, Archived: p.Archived}
}

func workspaceInfo(w store.WorkspaceRow) dto.WorkspaceInfo {
	return dto.WorkspaceInfo{ID: w.ID, Project: w.Project, Isolation: w.Isolation, Directory: w.Dir,
		WorktreeRoot: w.WorktreeRoot, Owned: w.Owned, Branch: w.Branch, BaseRef: w.BaseRef, PR: w.PR,
		Title: w.Title, Created: w.Created, Archived: w.Archived}
}

// Project returns a project, archived or not.
func (r *Registry) Project(id string) (dto.ProjectInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.projects[id]
	if !ok {
		return dto.ProjectInfo{}, false
	}
	return r.projectInfo(p), true
}

// addWorkspace records a new active workspace of an active project.
func (r *Registry) addWorkspace(ctx context.Context, w store.WorkspaceRow) (dto.WorkspaceInfo, error) {
	r.mu.Lock()
	if p, ok := r.projects[w.Project]; !ok || p.Archived != 0 {
		r.mu.Unlock()
		return dto.WorkspaceInfo{}, ErrNotFound
	}
	w.Dir = filepath.Clean(w.Dir)
	if x, ok := r.activeAt(w.Dir); ok {
		r.mu.Unlock()
		return dto.WorkspaceInfo{}, fmt.Errorf("workspaces: %s is already the workspace %s", x.Dir, x.ID)
	}
	w.ID, w.Created, w.Archived = newID("wks_"), r.now(), 0
	err := r.put(ctx, nil, []store.WorkspaceRow{w})
	r.mu.Unlock()
	if err != nil {
		return dto.WorkspaceInfo{}, err
	}
	wi := workspaceInfo(w)
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	return wi, nil
}

// setArchived archives or restores one workspace of an active project. A
// restored one must not share its directory with an active one.
func (r *Registry) setArchived(ctx context.Context, id string, archived bool) (dto.WorkspaceInfo, error) {
	r.mu.Lock()
	w, ok := r.workspaces[id]
	if !ok || (w.Archived != 0) == archived {
		r.mu.Unlock()
		return dto.WorkspaceInfo{}, ErrNotFound
	}
	if p, ok := r.projects[w.Project]; !ok || p.Archived != 0 {
		r.mu.Unlock()
		return dto.WorkspaceInfo{}, fmt.Errorf("workspaces: its project is archived; add the project again first")
	}
	if archived {
		w.Archived = r.now()
	} else {
		if x, ok := r.activeAt(w.Dir); ok {
			r.mu.Unlock()
			return dto.WorkspaceInfo{}, fmt.Errorf("workspaces: %s is already the workspace %s", x.Dir, x.ID)
		}
		w.Archived = 0
	}
	err := r.put(ctx, nil, []store.WorkspaceRow{w})
	r.mu.Unlock()
	if err != nil {
		return dto.WorkspaceInfo{}, err
	}
	wi := workspaceInfo(w)
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	return wi, nil
}

// Ports are given to workspaces in blocks of PortBlock from FirstPort: a
// workspace's services take its block's ports in order.
const (
	FirstPort = 41000
	PortBlock = 10
)

// portBase is the first of the workspace's ports, giving it the lowest block
// no other active workspace has when it has none.
func (r *Registry) portBase(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workspaces[id]
	if !ok || w.Archived != 0 {
		return 0, ErrNotFound
	}
	used := map[int]bool{}
	for _, x := range r.workspaces {
		if x.ID != id && x.Archived == 0 && x.PortBase != 0 {
			used[x.PortBase] = true
		}
	}
	// A restored workspace keeps its block only while no other has taken it.
	if w.PortBase != 0 && !used[w.PortBase] {
		return w.PortBase, nil
	}
	base := FirstPort
	for used[base] {
		base += PortBlock
	}
	w.PortBase = base
	if err := r.put(ctx, nil, []store.WorkspaceRow{w}); err != nil {
		return 0, err
	}
	return base, nil
}

// trustedConfig is the hash of the wada.json the user allowed in a
// workspace: its own for a pull request's checkout, whose files come from
// someone else, and otherwise its project's.
func (r *Registry) trustedConfig(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.workspaces[id]
	if w.PR > 0 {
		return w.TrustedConfig
	}
	return r.projects[w.Project].TrustedConfig
}

// setTrustedConfig records the hash of the wada.json the user allowed in a
// workspace: for a pull request's checkout in it alone, and otherwise in its
// whole project.
func (r *Registry) setTrustedConfig(ctx context.Context, id, hash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workspaces[id]
	if !ok || w.Archived != 0 {
		return ErrNotFound
	}
	if w.PR > 0 {
		w.TrustedConfig = hash
		return r.put(ctx, nil, []store.WorkspaceRow{w})
	}
	p, ok := r.projects[w.Project]
	if !ok || p.Archived != 0 {
		return ErrNotFound
	}
	p.TrustedConfig = hash
	return r.put(ctx, []store.ProjectRow{p}, nil)
}

// activeUsers counts the active workspaces in the checkout at root.
func (r *Registry) activeUsers(root string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, w := range r.workspaces {
		if w.Archived == 0 && w.WorktreeRoot == root {
			n++
		}
	}
	return n
}

// SetEmit sends later workspace_updated events to emit.
func (r *Registry) SetEmit(emit func(dto.Event)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emitFn = emit
}

// ---- Changing

// Adopt returns the workspace a conversation in dir belongs to, adding a
// project at dir when no workspace was ever there.
func (r *Registry) Adopt(ctx context.Context, dir string) (dto.WorkspaceInfo, error) {
	if w, ok := r.At(dir); ok {
		return w, nil
	}
	_, w, err := r.AddProject(ctx, dir)
	return w, err
}

// AddProject returns the active project at root and its project-directory
// workspace. It restores the one archived there last, or else creates one.
func (r *Registry) AddProject(ctx context.Context, root string) (dto.ProjectInfo, dto.WorkspaceInfo, error) {
	if !filepath.IsAbs(root) {
		return dto.ProjectInfo{}, dto.WorkspaceInfo{}, fmt.Errorf("workspaces: %q is not an absolute path", root)
	}
	root = filepath.Clean(root)
	r.mu.Lock()
	if p, ok := r.activeProjectAt(root); ok {
		w, _ := r.activeAt(root)
		r.mu.Unlock()
		return r.projectInfo(p), workspaceInfo(w), nil
	}
	if w, ok := r.activeAt(root); ok {
		r.mu.Unlock()
		return dto.ProjectInfo{}, dto.WorkspaceInfo{}, fmt.Errorf("workspaces: %s is already a workspace of another project", w.Dir)
	}
	now := r.now()
	var p store.ProjectRow
	for _, q := range r.projects {
		if q.Root == root && q.Archived > p.Archived {
			p = q
		}
	}
	var w store.WorkspaceRow
	if p.ID != "" {
		p.Archived = 0
		for _, x := range r.workspaces {
			if x.Project == p.ID && x.Isolation == dto.IsolationProject && x.Archived > w.Archived {
				w = x
			}
		}
	} else {
		p = store.ProjectRow{ID: newID("prj_"), Root: root, Created: now}
	}
	if w.ID != "" {
		w.Archived = 0
	} else {
		w = store.WorkspaceRow{ID: newID("wks_"), Project: p.ID, Isolation: dto.IsolationProject, Dir: root, Created: now}
	}
	err := r.put(ctx, []store.ProjectRow{p}, []store.WorkspaceRow{w})
	pi := r.projectInfo(p)
	r.mu.Unlock()
	if err != nil {
		return dto.ProjectInfo{}, dto.WorkspaceInfo{}, err
	}
	wi := workspaceInfo(w)
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Project: &pi})
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	return pi, wi, nil
}

// RenameProject sets an active project's name; empty goes back to the root's
// base name.
func (r *Registry) RenameProject(ctx context.Context, id, name string) error {
	r.mu.Lock()
	p, ok := r.projects[id]
	if !ok || p.Archived != 0 {
		r.mu.Unlock()
		return ErrNotFound
	}
	p.Name = strings.TrimSpace(name)
	err := r.put(ctx, []store.ProjectRow{p}, nil)
	pi := r.projectInfo(p)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Project: &pi})
	return nil
}

// ArchiveProject archives an active project and its active workspaces. Their
// conversations stay with the backend; adding the project again restores it.
func (r *Registry) ArchiveProject(ctx context.Context, id string) error {
	r.mu.Lock()
	p, ok := r.projects[id]
	if !ok || p.Archived != 0 {
		r.mu.Unlock()
		return ErrNotFound
	}
	if p.Root == r.inbox {
		r.mu.Unlock()
		return errors.New("workspaces: the inbox can't be archived")
	}
	now := r.now()
	p.Archived = now
	var ws []store.WorkspaceRow
	for _, w := range r.workspaces {
		if w.Project == id && w.Archived == 0 {
			w.Archived = now
			ws = append(ws, w)
		}
	}
	err := r.put(ctx, []store.ProjectRow{p}, ws)
	pi := r.projectInfo(p)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Project: &pi})
	for _, w := range ws {
		wi := workspaceInfo(w)
		r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	}
	return nil
}

// RenameWorkspace sets an active workspace's title; empty shows its
// project's name.
func (r *Registry) RenameWorkspace(ctx context.Context, id, title string) error {
	r.mu.Lock()
	w, ok := r.workspaces[id]
	if !ok || w.Archived != 0 {
		r.mu.Unlock()
		return ErrNotFound
	}
	w.Title = strings.TrimSpace(title)
	err := r.put(ctx, nil, []store.WorkspaceRow{w})
	r.mu.Unlock()
	if err != nil {
		return err
	}
	wi := workspaceInfo(w)
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	return nil
}

func (r *Registry) emit(ev dto.Event) {
	r.mu.Lock()
	fn := r.emitFn
	r.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

// put saves rows, then applies them in memory. Called with mu held.
func (r *Registry) put(ctx context.Context, ps []store.ProjectRow, ws []store.WorkspaceRow) error {
	if err := r.st.PutProject(ctx, ps, ws); err != nil {
		return err
	}
	for _, p := range ps {
		r.projects[p.ID] = p
	}
	for _, w := range ws {
		r.indexWorkspace(r.workspaces[w.ID], w)
		r.workspaces[w.ID] = w
	}
	return nil
}

func clean(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

func newID(prefix string) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return prefix + hex.EncodeToString(raw[:])
}

// update changes an active workspace's row, saves it and announces it.
func (r *Registry) update(ctx context.Context, id string, change func(*store.WorkspaceRow)) (dto.WorkspaceInfo, error) {
	r.mu.Lock()
	w, ok := r.workspaces[id]
	if !ok || w.Archived != 0 {
		r.mu.Unlock()
		return dto.WorkspaceInfo{}, ErrNotFound
	}
	change(&w)
	err := r.put(ctx, nil, []store.WorkspaceRow{w})
	r.mu.Unlock()
	if err != nil {
		return dto.WorkspaceInfo{}, err
	}
	wi := workspaceInfo(w)
	r.emit(dto.Event{Kind: dto.EventWorkspaceUpdated, Workspace: &wi})
	return wi, nil
}

// autoNamed is the active workspace at dir waiting to be named.
func (r *Registry) autoNamed(dir string) (store.WorkspaceRow, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.activeAt(clean(dir))
	return w, ok && w.AutoName
}

// HasAutoNamed reports a workspace waiting to be named from a message.
func (r *Registry) HasAutoNamed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.autoNamedCount > 0
}
