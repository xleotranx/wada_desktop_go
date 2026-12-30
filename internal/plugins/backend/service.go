package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/dto"
	hostpkg "wada-desktop-go/internal/backend/host"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/terminal"
)

type fileTypes struct{}

func (fileTypes) Accepts(mime string) bool {
	return strings.HasPrefix(mime, "text/") ||
		slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, mime)
}

func (fileTypes) Summary() string { return "images and text files" }

func (p *Plugin) Sessions(ctx context.Context, q agent.SessionQuery) (agent.SessionPage, error) {
	h, err := p.current()
	if err != nil {
		return agent.SessionPage{}, err
	}
	page, err := h.Sessions(ctx, dto.SessionQuery{
		Cursor:    q.Cursor,
		Search:    q.Search,
		Directory: q.Directory,
	})
	if err != nil {
		return agent.SessionPage{}, err
	}
	out := make([]agent.Session, len(page.Sessions))
	for i, s := range page.Sessions {
		out[i] = fromProtoSession(s)
	}
	return agent.SessionPage{Sessions: out, Next: page.Next}, nil
}

func (p *Plugin) Create(ctx context.Context, req agent.CreateSession) (agent.Session, error) {
	h, err := p.current()
	if err != nil {
		return agent.Session{}, err
	}
	sess, err := h.Create(ctx, dto.CreateSessionRequest{
		IdempotencyKey: uuid.NewString(),
		Title:          req.Title,
		Directory:      req.Directory,
		Profile:        req.Profile,
		Model:          toProtoModelRef(req.Model),
		Mode:           req.Mode,
	})
	return fromProtoSession(sess), err
}

func (p *Plugin) Spawn(ctx context.Context, req agent.Spawn) (agent.Session, error) {
	h, err := p.current()
	if err != nil {
		return agent.Session{}, err
	}
	pol := toProtoToolPolicy(&req.Policy)
	var policy dto.ToolPolicy
	if pol != nil {
		policy = *pol
	}
	sess, err := h.Spawn(ctx, dto.SpawnRequest{
		IdempotencyKey: uuid.NewString(),
		Parent:         string(req.Parent),
		Name:           req.Name,
		Directory:      req.Directory,
		Mode:           req.Mode,
		Model:          toProtoModelRef(req.Model),
		Policy:         policy,
	})
	return fromProtoSession(sess), err
}

type cachedMessages struct {
	id       agent.SessionID
	epoch    string
	messages []agent.Message // cache-owned buffer; published clipped to len
	rev      string
}

func (c cachedMessages) published() []agent.Message { return slices.Clip(c.messages) }

func (c cachedMessages) revision() string {
	if c.rev != "" {
		return c.rev
	}
	return revision(c.epoch, len(c.messages))
}

func revision(epoch string, n int) string { return fmt.Sprintf("%s:%d", epoch, n) }

func (p *Plugin) Messages(ctx context.Context, id agent.SessionID) ([]agent.Message, error) {
	msgs, _, err := p.ReadMessages(ctx, id)
	return msgs, err
}

func (p *Plugin) ReadMessages(ctx context.Context, id agent.SessionID) ([]agent.Message, string, error) {
	p.mu.Lock()
	h := p.host
	var prev cachedMessages
	for _, v := range p.history {
		if v.id == id {
			prev = v
			break
		}
	}
	p.mu.Unlock()
	if h == nil {
		return nil, "", agent.ErrNotConnected
	}
	delta, epoch, err := h.MessagesSince(ctx, string(id), prev.epoch, len(prev.messages))
	if err != nil {
		return nil, "", err
	}
	out, rev := p.mergeHistory(h, id, prev, delta, epoch)
	return out, rev, nil
}

func (p *Plugin) mergeHistory(h *hostpkg.Backend, id agent.SessionID, prev cachedMessages, delta []dto.Message, epoch string) ([]agent.Message, string) {
	var converted []agent.Message
	if len(delta) > 0 {
		converted = make([]agent.Message, len(delta))
		for i, m := range delta {
			converted[i] = fromProtoMessage(m)
		}
	}
	if epoch == "" {
		return converted, ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.host != h {
		if epoch != prev.epoch {
			return slices.Clip(converted), revision(epoch, len(converted))
		}
		out := prev.messages
		if len(converted) > 0 {
			out = make([]agent.Message, 0, len(prev.messages)+len(converted))
			out = append(out, prev.messages...)
			out = append(out, converted...)
		}
		return slices.Clip(out), revision(epoch, len(out))
	}
	cur := -1
	for i, v := range p.history {
		if v.id == id {
			cur = i
			break
		}
	}
	has := cur >= 0
	var v cachedMessages
	if has {
		v = p.history[cur]
	}
	// A slower concurrent refresh must not replace a newer prefix.
	changed := has && (v.epoch != prev.epoch || len(v.messages) != len(prev.messages))
	if epoch == prev.epoch && !changed && len(converted) > 0 {
		// Extend the cache buffer in place. Published snapshots are clipped,
		// so earlier readers never see the appended suffix.
		out := append(prev.messages, converted...)
		rev := revision(epoch, len(out))
		p.storeHistory(cachedMessages{id: id, epoch: epoch, messages: out, rev: rev})
		return slices.Clip(out), rev
	}
	var out []agent.Message
	if epoch == prev.epoch {
		if len(converted) == 0 {
			out = prev.messages
		} else {
			out = make([]agent.Message, 0, len(prev.messages)+len(converted))
			out = append(out, prev.messages...)
			out = append(out, converted...)
		}
	} else {
		out = converted
	}
	extends := has && v.epoch == epoch && len(out) > len(v.messages)
	if changed && !extends {
		if epoch == prev.epoch && len(converted) == 0 {
			return prev.published(), prev.revision()
		}
		return slices.Clip(out), revision(epoch, len(out))
	}
	rev := ""
	if epoch == prev.epoch && len(converted) == 0 {
		rev = prev.revision()
	} else {
		rev = revision(epoch, len(out))
	}
	p.storeHistory(cachedMessages{id: id, epoch: epoch, messages: out, rev: rev})
	return slices.Clip(out), rev
}

func (p *Plugin) storeHistory(entry cachedMessages) {
	p.history = slices.DeleteFunc(p.history, func(v cachedMessages) bool { return v.id == entry.id })
	if len(p.history) == 9 {
		p.history = slices.Delete(p.history, 8, 9)
	}
	p.history = slices.Insert(p.history, 0, entry)
}

func (p *Plugin) Running(ctx context.Context, id agent.SessionID) (bool, error) {
	h, err := p.current()
	if err != nil {
		return false, err
	}
	return h.Running(ctx, string(id))
}

func (p *Plugin) Send(ctx context.Context, req agent.Send) (agent.SendDisposition, error) {
	h, err := p.current()
	if err != nil {
		return 0, err
	}
	files := make([]dto.File, len(req.Files))
	for i, f := range req.Files {
		files[i] = toProtoFile(f)
	}
	skills := make([]dto.SkillRef, len(req.Skills))
	for i, s := range req.Skills {
		skills[i] = dto.SkillRef{ID: s.ID}
	}
	disp, err := h.Send(ctx, dto.SendRequest{
		MessageID: uuid.NewString(),
		Session:   string(req.Session),
		Mode:      req.Mode,
		Text:      req.Text,
		Files:     files,
		Skills:    skills,
		Deliver:   toProtoDelivery(req.Deliver),
	})
	if err != nil {
		return 0, rewrapError(err, hostpkg.ErrNotSent, agent.ErrNotSent)
	}
	return fromProtoDisposition(disp), nil
}

func (p *Plugin) PendingApprovals(ctx context.Context, id agent.SessionID) ([]agent.Approval, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	pending, err := h.PendingApprovals(ctx)
	if err != nil {
		return nil, err
	}
	var out []agent.Approval
	for _, item := range pending {
		if cmp.Or(item.ShownIn, item.Approval.Session) == string(id) {
			out = append(out, *fromProtoApproval(&item.Approval))
		}
	}
	return out, nil
}

func (p *Plugin) Abort(ctx context.Context, id agent.SessionID) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.Abort(ctx, string(id))
}

func (p *Plugin) Reply(ctx context.Context, req agent.Reply) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.Reply(ctx, dto.ReplyRequest{
		Session:  string(req.Session),
		Approval: string(req.Approval),
		Decision: toProtoDecision(req.Decision),
	})
}

func (p *Plugin) Rename(ctx context.Context, id agent.SessionID, title string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.Rename(ctx, string(id), title)
}

func (p *Plugin) Delete(ctx context.Context, id agent.SessionID) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.Delete(ctx, string(id))
}

func (p *Plugin) Models(ctx context.Context) ([]agent.Model, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	models, err := h.Models(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Model, len(models))
	for i, m := range models {
		out[i] = fromProtoModel(m)
	}
	return out, nil
}

func (p *Plugin) DefaultModel(ctx context.Context) (agent.ModelRef, error) {
	h, err := p.current()
	if err != nil {
		return agent.ModelRef{}, err
	}
	ref, err := h.DefaultModel(ctx)
	return fromProtoModelRef(ref), err
}

func (p *Plugin) SetModel(ctx context.Context, id agent.SessionID, model agent.ModelRef) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.SetModel(ctx, string(id), toProtoModelRef(model))
}

func (p *Plugin) Modes(ctx context.Context) ([]agent.Mode, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	modes, err := h.Modes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Mode, len(modes))
	for i, m := range modes {
		out[i] = agent.Mode{ID: m.ID, Name: m.Name, Description: m.Description}
	}
	return out, nil
}

func (p *Plugin) SessionMode(ctx context.Context, id agent.SessionID) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	return h.SessionMode(ctx, string(id))
}

func (p *Plugin) Find(ctx context.Context, directory, query string, limit int) ([]agent.FileEntry, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	entries, err := h.FindFiles(ctx, directory, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]agent.FileEntry, len(entries))
	for i, e := range entries {
		out[i] = agent.FileEntry{Path: e.Path, IsDir: e.IsDir}
	}
	return out, nil
}

func (p *Plugin) Read(ctx context.Context, directory, path string) ([]byte, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	return h.ReadFile(ctx, directory, path)
}

func (p *Plugin) Fit(ctx context.Context, model agent.ModelRef, file agent.File) (int, int, error) {
	h, err := p.current()
	if err != nil {
		return 0, 0, err
	}
	return h.FitImage(ctx, toProtoModelRef(model), toProtoFile(file))
}

func (p *Plugin) Skills(ctx context.Context, directory string) ([]agent.Skill, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	skills, err := h.Skills(ctx, directory)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Skill, len(skills))
	for i, s := range skills {
		out[i] = agent.Skill{ID: s.ID, Name: s.Name, Description: s.Description}
	}
	return out, nil
}

func (p *Plugin) Changes(ctx context.Context, id agent.SessionID) ([]agent.FileChange, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	changes, err := h.Changes(ctx, string(id))
	if err != nil {
		return nil, err
	}
	return fromProtoChanges(changes), nil
}

func (p *Plugin) Rewind(ctx context.Context, id agent.SessionID, msg agent.MessageID) (agent.SessionID, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	nextID, err := h.Rewind(ctx, string(id), string(msg))
	return agent.SessionID(nextID), err
}

func (p *Plugin) Pending(ctx context.Context, id agent.SessionID) ([]agent.Interaction, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	pending, err := h.PendingInteractions(ctx, string(id))
	if err != nil {
		return nil, err
	}
	out := make([]agent.Interaction, len(pending))
	for i := range pending {
		out[i] = *fromProtoInteraction(&pending[i])
	}
	return out, nil
}

func (p *Plugin) Answer(ctx context.Context, ans agent.InteractionAnswer) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.AnswerInteraction(ctx, dto.InteractionAnswer{
		Answers:   ans.Answers,
		Session:   string(ans.Session),
		ID:        string(ans.ID),
		Cancelled: ans.Cancelled,
		Confirmed: ans.Confirmed,
		Value:     ans.Value,
	})
}

func (p *Plugin) Profiles(ctx context.Context, dir string) ([]agent.Profile, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Profiles(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Profile, len(list))
	for i, pr := range list {
		src := agent.ProfileUser
		if pr.Source == dto.ProfileProject {
			src = agent.ProfileProject
		}
		out[i] = agent.Profile{
			Name:         pr.Name,
			Description:  pr.Description,
			Model:        agent.ModelRef{Provider: pr.Model.Provider, ID: pr.Model.ID, Variant: pr.Model.Variant},
			Effort:       pr.Effort,
			Mode:         pr.Mode,
			Instructions: pr.Instructions,
			Source:       src,
		}
	}
	return out, nil
}

func (p *Plugin) SaveProfile(ctx context.Context, pr agent.Profile) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.SaveProfile(ctx, dto.AgentProfile{
		Name:         pr.Name,
		Description:  pr.Description,
		Model:        dto.ModelRef{Provider: pr.Model.Provider, ID: pr.Model.ID, Variant: pr.Model.Variant},
		Effort:       pr.Effort,
		Mode:         pr.Mode,
		Instructions: pr.Instructions,
	})
}

func (p *Plugin) DeleteProfile(ctx context.Context, name string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.DeleteProfile(ctx, name)
}

func (p *Plugin) Workers(ctx context.Context, parent agent.SessionID) ([]agent.Worker, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Workers(ctx, string(parent))
	if err != nil {
		return nil, err
	}
	out := make([]agent.Worker, len(list))
	for i, w := range list {
		out[i] = fromProtoWorker(w)
	}
	return out, nil
}

func (p *Plugin) PRStatus(ctx context.Context, directory string) (*agent.PRStatus, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	pr, err := h.WorktreePR(ctx, directory)
	if err != nil {
		return nil, err
	}
	return fromProtoPRStatus(pr), nil
}

type terminalService struct{ p *Plugin }

func (s terminalService) List(ctx context.Context) ([]terminal.Info, error) {
	h, err := s.p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Terminals(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]terminal.Info, len(list))
	for i, t := range list {
		out[i] = fromProtoTerminal(t)
	}
	return out, nil
}

func (s terminalService) Create(ctx context.Context, req terminal.CreateRequest) (terminal.Info, error) {
	h, err := s.p.current()
	if err != nil {
		return terminal.Info{}, err
	}
	info, err := h.CreateTerminal(ctx, dto.TerminalCreateRequest{
		Name:      req.Name,
		Directory: req.Directory,
		Shell:     req.Shell,
		Cols:      req.Cols,
		Rows:      req.Rows,
	})
	if err != nil {
		return terminal.Info{}, err
	}
	return fromProtoTerminal(info), nil
}

func (s terminalService) Attach(ctx context.Context, req terminal.AttachRequest) (terminal.Stream, error) {
	h, err := s.p.current()
	if err != nil {
		return nil, err
	}
	info, snap, out, detach, err := h.AttachTerminal(ctx, "desktop", dto.TerminalAttachRequest{
		ID:   req.ID,
		Cols: req.Cols,
		Rows: req.Rows,
	})
	if err != nil {
		return nil, err
	}
	return &terminalStreamAdapter{h: h, info: info, snap: snap, out: out, detach: detach}, nil
}

func (s terminalService) Kill(ctx context.Context, id string) error {
	h, err := s.p.current()
	if err != nil {
		return err
	}
	return h.KillTerminal(ctx, id)
}

type terminalStreamAdapter struct {
	h      *hostpkg.Backend
	info   dto.TerminalInfo
	snap   []byte
	out    <-chan []byte
	detach func()
}

func (a *terminalStreamAdapter) Info() terminal.Info   { return fromProtoTerminal(a.info) }
func (a *terminalStreamAdapter) Snapshot() []byte      { return a.snap }
func (a *terminalStreamAdapter) Output() <-chan []byte { return a.out }
func (a *terminalStreamAdapter) WriteInput(data []byte) error {
	return a.h.TerminalInput(context.Background(), a.info.ID, data)
}
func (a *terminalStreamAdapter) Resize(cols, rows int) error {
	return a.h.TerminalResize(context.Background(), a.info.ID, cols, rows)
}
func (a *terminalStreamAdapter) Close() error {
	if a.detach != nil {
		a.detach()
	}
	return nil
}

// ---- agent.Workspaces

func (p *Plugin) Projects(ctx context.Context, archived bool) ([]agent.Project, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Projects(ctx, archived)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Project, len(list))
	for i, pr := range list {
		out[i] = fromProtoProject(pr)
	}
	return out, nil
}

func (p *Plugin) Workspaces(ctx context.Context, archived bool) ([]agent.Workspace, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.Workspaces(ctx, dto.WorkspacesListRequest{Archived: archived})
	if err != nil {
		return nil, err
	}
	out := make([]agent.Workspace, len(list))
	for i, w := range list {
		out[i] = fromProtoWorkspace(w)
	}
	return out, nil
}

func (p *Plugin) ProjectFolders(ctx context.Context, prefix string) ([]string, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	return h.ProjectFolders(ctx, prefix)
}

func (p *Plugin) AddProject(ctx context.Context, root string) (agent.Project, agent.Workspace, error) {
	h, err := p.current()
	if err != nil {
		return agent.Project{}, agent.Workspace{}, err
	}
	resp, err := h.AddProject(ctx, root)
	if err != nil {
		return agent.Project{}, agent.Workspace{}, err
	}
	return fromProtoProject(resp.Project), fromProtoWorkspace(resp.Workspace), nil
}

func (p *Plugin) RenameProject(ctx context.Context, id agent.ProjectID, name string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.RenameProject(ctx, string(id), name)
}

func (p *Plugin) ArchiveProject(ctx context.Context, id agent.ProjectID) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.ArchiveProject(ctx, string(id))
}

func (p *Plugin) RenameWorkspace(ctx context.Context, id agent.WorkspaceID, title string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.RenameWorkspace(ctx, string(id), title)
}

func (p *Plugin) CreateWorkspace(ctx context.Context, req agent.CreateWorkspace) (agent.Workspace, error) {
	h, err := p.current()
	if err != nil {
		return agent.Workspace{}, err
	}
	w, err := h.CreateWorkspace(ctx, dto.WorkspaceCreateRequest{
		IdempotencyKey: uuid.NewString(),
		Project:        string(req.Project),
		Isolation:      toProtoIsolation(req.Isolation),
		Mode:           toProtoStartMode(req.Mode),
		From:           req.From,
		PR:             req.PR,
		Path:           req.Path,
		Slug:           req.Slug,
		Title:          req.Title,
	})
	if err != nil {
		return agent.Workspace{}, err
	}
	return fromProtoWorkspace(w), nil
}

func (p *Plugin) ArchiveWorkspace(ctx context.Context, id agent.WorkspaceID, force bool) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	err = h.ArchiveWorkspace(ctx, string(id), force)
	return rewrapError(err, hostpkg.ErrWorkUnsaved, agent.ErrWorkUnsaved)
}

func (p *Plugin) RestoreWorkspace(ctx context.Context, id agent.WorkspaceID) (agent.Workspace, error) {
	h, err := p.current()
	if err != nil {
		return agent.Workspace{}, err
	}
	w, err := h.RestoreWorkspace(ctx, string(id))
	if err != nil {
		return agent.Workspace{}, err
	}
	return fromProtoWorkspace(w), nil
}

func (p *Plugin) Refs(ctx context.Context, project agent.ProjectID) (agent.Refs, error) {
	h, err := p.current()
	if err != nil {
		return agent.Refs{}, err
	}
	r, err := h.WorkspaceRefs(ctx, string(project))
	if err != nil {
		return agent.Refs{}, err
	}
	out := agent.Refs{Default: r.Default, Branches: r.Branches, Remotes: r.Remotes}
	for _, pr := range r.PRs {
		out.PRs = append(out.PRs, agent.PullRequest{Number: pr.Number, Title: pr.Title, Branch: pr.Branch, Fork: pr.Fork})
	}
	for _, wt := range r.Worktrees {
		out.Worktrees = append(out.Worktrees, fromProtoWorktree(wt))
	}
	return out, nil
}

func (p *Plugin) Config(ctx context.Context, id agent.WorkspaceID) (agent.WorkspaceConfig, error) {
	h, err := p.current()
	if err != nil {
		return agent.WorkspaceConfig{}, err
	}
	c, err := h.WorkspaceConfig(ctx, string(id))
	if err != nil {
		return agent.WorkspaceConfig{}, err
	}
	out := agent.WorkspaceConfig{Found: c.Found, Hash: c.Hash, Trusted: c.Trusted, Problem: c.Error, Setup: c.Setup,
		Teardown: c.Teardown,
		SetupRun: fromProtoRun(c.SetupTerminal)}
	for _, s := range c.Services {
		out.Services = append(out.Services, agent.WorkspaceService{Name: s.Name, Command: s.Command, Port: s.Port, Run: fromProtoRun(s.Terminal)})
	}
	return out, nil
}

func fromProtoRun(t *dto.TerminalInfo) *agent.Run {
	if t == nil {
		return nil
	}
	return &agent.Run{Terminal: t.ID, Running: t.Running, ExitCode: t.ExitCode}
}

func (p *Plugin) TrustConfig(ctx context.Context, id agent.WorkspaceID, hash string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.TrustWorkspaceConfig(ctx, string(id), hash)
}

func (p *Plugin) RunSetup(ctx context.Context, id agent.WorkspaceID) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	t, err := h.RunSetup(ctx, string(id))
	return t.ID, rewrapError(err, hostpkg.ErrUntrusted, agent.ErrUntrusted)
}

func (p *Plugin) StartService(ctx context.Context, id agent.WorkspaceID, name string) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	t, err := h.StartService(ctx, string(id), name)
	return t.ID, rewrapError(err, hostpkg.ErrUntrusted, agent.ErrUntrusted)
}

func (p *Plugin) StopService(ctx context.Context, id agent.WorkspaceID, name string) error {
	h, err := p.current()
	if err != nil {
		return err
	}
	return h.StopService(ctx, string(id), name)
}

// rewrapError maps one backend error kind to its contract equivalent while
// keeping the backend's detail.
func rewrapError(err, from, to error) error {
	if err == nil || !errors.Is(err, from) {
		return err
	}
	detail := strings.TrimPrefix(err.Error(), from.Error()+": ")
	if detail == "" || detail == err.Error() {
		return to
	}
	return fmt.Errorf("%w: %s", to, detail)
}

func (p *Plugin) BaseChanges(ctx context.Context, id agent.WorkspaceID) ([]agent.FileChange, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	list, err := h.WorkspaceChanges(ctx, string(id))
	if err != nil {
		return nil, err
	}
	return fromProtoChanges(list), nil
}

func (p *Plugin) DraftCommit(ctx context.Context, id agent.WorkspaceID) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	return h.DraftCommit(ctx, string(id))
}

func (p *Plugin) Commit(ctx context.Context, id agent.WorkspaceID, message string) (string, error) {
	h, err := p.current()
	if err != nil {
		return "", err
	}
	return h.Commit(ctx, string(id), message)
}

func (p *Plugin) DraftPR(ctx context.Context, id agent.WorkspaceID) (string, string, error) {
	h, err := p.current()
	if err != nil {
		return "", "", err
	}
	d, err := h.DraftPR(ctx, string(id))
	return d.Title, d.Body, err
}

func (p *Plugin) CreatePR(ctx context.Context, id agent.WorkspaceID, title, body string, draft bool) (*agent.PRStatus, error) {
	h, err := p.current()
	if err != nil {
		return nil, err
	}
	pr, err := h.CreateWorkspacePR(ctx, dto.WorkspacePRRequest{Workspace: string(id), Title: title, Body: body, Draft: draft})
	if err != nil {
		return nil, err
	}
	return fromProtoPRStatus(pr), nil
}
