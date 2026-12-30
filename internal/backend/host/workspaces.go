package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/workspaces"
)

// Projects lists the active projects, or all projects with the archived ones.
func (h *Backend) Projects(ctx context.Context, archived bool) ([]dto.ProjectInfo, error) {
	return h.workspaces.Projects(archived), nil
}

// Workspaces lists an active project's workspaces, or every project's.
func (h *Backend) Workspaces(ctx context.Context, req dto.WorkspacesListRequest) ([]dto.WorkspaceInfo, error) {
	return h.workspaces.Workspaces(req.Project, req.Archived), nil
}

// ProjectFolders suggests absolute directory paths on the host.
func (h *Backend) ProjectFolders(ctx context.Context, prefix string) ([]string, error) {
	// On Windows a volume other than a drive letter can name a network
	// share or device namespace. Typing a path must not connect to it.
	if len(prefix) > 4096 || strings.ContainsRune(prefix, 0) ||
		!filepath.IsAbs(prefix) || len(filepath.VolumeName(prefix)) > 2 {
		return nil, errors.New("enter an absolute folder path on the host")
	}
	parent, name := filepath.Split(prefix)
	folders := []string{}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return folders, nil
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return folders, nil
	}
	defer dir.Close()

	const maxScanned = 8192
	const batchSize = 256
	for scanned := 0; scanned < maxScanned; scanned += batchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(batchSize)
		for _, entry := range entries {
			label := entry.Name()
			if entry.IsDir() && strings.HasPrefix(label, name) && label != name &&
				(!strings.HasPrefix(label, ".") || strings.HasPrefix(name, ".")) {
				folders = append(folders, filepath.Join(parent, label))
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return []string{}, nil
			}
			break
		}
	}
	slices.Sort(folders)
	return folders[:min(len(folders), 8)], nil
}

// AddProject adds the existing absolute folder at root and returns its project
// and project-directory workspace.
func (h *Backend) AddProject(ctx context.Context, root string) (dto.ProjectAddResponse, error) {
	if !filepath.IsAbs(root) {
		return dto.ProjectAddResponse{}, errors.New("enter an absolute project folder path")
	}
	info, err := os.Stat(filepath.Clean(root))
	if err != nil {
		return dto.ProjectAddResponse{}, err
	}
	if !info.IsDir() {
		return dto.ProjectAddResponse{}, fmt.Errorf("%q is not a folder", root)
	}
	p, w, err := h.workspaces.AddProject(ctx, root)
	if err != nil {
		return dto.ProjectAddResponse{}, workspaceErr(err)
	}
	return dto.ProjectAddResponse{Project: p, Workspace: w}, nil
}

// RenameProject sets an active project's name.
func (h *Backend) RenameProject(ctx context.Context, id, name string) error {
	return workspaceErr(h.workspaces.RenameProject(ctx, id, name))
}

// ArchiveProject archives an active project and its active workspaces.
func (h *Backend) ArchiveProject(ctx context.Context, id string) error {
	return workspaceErr(h.workspaces.ArchiveProject(ctx, id))
}

// RenameWorkspace sets an active workspace's title.
func (h *Backend) RenameWorkspace(ctx context.Context, id, title string) error {
	return workspaceErr(h.workspaces.RenameWorkspace(ctx, id, title))
}

// CreateWorkspace makes a worktree workspace in an active project.
func (h *Backend) CreateWorkspace(ctx context.Context, req dto.WorkspaceCreateRequest) (dto.WorkspaceInfo, error) {
	w, err := h.workspaces.Create(ctx, req)
	if err != nil {
		return dto.WorkspaceInfo{}, workspaceErr(err)
	}
	return w, nil
}

// ArchiveWorkspace archives a workspace other than a project's own directory.
func (h *Backend) ArchiveWorkspace(ctx context.Context, id string, force bool) error {
	return workspaceErr(h.workspaces.Archive(ctx, id, force))
}

// RestoreWorkspace makes an archived workspace active again.
func (h *Backend) RestoreWorkspace(ctx context.Context, id string) (dto.WorkspaceInfo, error) {
	w, err := h.workspaces.Restore(ctx, id)
	if err != nil {
		return dto.WorkspaceInfo{}, workspaceErr(err)
	}
	return w, nil
}

// WorkspaceRefs lists what an active project's repository offers a new workspace.
func (h *Backend) WorkspaceRefs(ctx context.Context, project string) (dto.WorkspaceRefs, error) {
	refs, err := h.workspaces.Refs(ctx, project)
	if err != nil {
		return dto.WorkspaceRefs{}, workspaceErr(err)
	}
	return refs, nil
}

// WorkspaceChanges lists a workspace's changes since it left its base.
func (h *Backend) WorkspaceChanges(ctx context.Context, id string) ([]dto.FileChange, error) {
	changes, err := h.workspaces.Changes(ctx, id)
	if err != nil {
		return nil, workspaceErr(err)
	}
	return changes, nil
}

// WorkspaceConfig reads a workspace's wada.json, its setup and its services.
func (h *Backend) WorkspaceConfig(ctx context.Context, id string) (dto.WorkspaceConfig, error) {
	l, err := h.workspaces.LoadConfig(ctx, id)
	if err != nil {
		return dto.WorkspaceConfig{}, workspaceErr(err)
	}
	out := dto.WorkspaceConfig{Found: l.Found, Hash: l.Hash, Trusted: l.Trusted,
		Setup: l.Config.Setup, Teardown: l.Config.Teardown}
	if l.Err != nil {
		out.Error = l.Err.Error()
	}
	if !l.Found || l.Err != nil {
		return out, nil
	}
	running, _ := h.roleTerminals(ctx, l.Workspace.Directory)
	out.SetupTerminal = running[workspaces.SetupRole]
	for i, def := range l.Config.Services {
		out.Services = append(out.Services, dto.ServiceStatus{Name: def.Name, Command: def.Command,
			Port: l.PortBase + i, Terminal: running[workspaces.ServiceRole(def.Name)]})
	}
	return out, nil
}

// TrustWorkspaceConfig allows the wada.json with this hash to run in the workspace.
func (h *Backend) TrustWorkspaceConfig(ctx context.Context, id, hash string) error {
	return workspaceErr(h.workspaces.Trust(ctx, id, hash))
}

// RunSetup starts the workspace's setup, or returns the one running.
func (h *Backend) RunSetup(ctx context.Context, id string) (dto.TerminalInfo, error) {
	var (
		info dto.TerminalInfo
		err  error
	)
	h.workspaces.WithRun(func() { info, err = h.runSetup(ctx, id) })
	return info, err
}

// StartService starts a service of the workspace, or returns it running.
func (h *Backend) StartService(ctx context.Context, id, name string) (dto.TerminalInfo, error) {
	var (
		info dto.TerminalInfo
		err  error
	)
	h.workspaces.WithRun(func() { info, err = h.startService(ctx, id, name) })
	return info, err
}

// StopService ends a running service of the workspace.
func (h *Backend) StopService(ctx context.Context, id, name string) error {
	var err error
	h.workspaces.WithRun(func() { err = h.stopService(ctx, id, name) })
	return err
}

// DraftCommit writes a commit message for everything changed in a workspace.
func (h *Backend) DraftCommit(ctx context.Context, id string) (string, error) {
	msg, err := h.workspaces.DraftCommit(ctx, id, h.workspaceGenerator(ctx, id))
	if err != nil {
		return "", workspaceErr(err)
	}
	return msg, nil
}

// Commit commits everything changed in a workspace.
func (h *Backend) Commit(ctx context.Context, id, message string) (string, error) {
	sha, err := h.workspaces.Commit(ctx, id, message)
	if err != nil {
		return "", workspaceErr(err)
	}
	return sha, nil
}

// DraftPR writes a pull request's title and body for the workspace's commits.
func (h *Backend) DraftPR(ctx context.Context, id string) (dto.PRDraft, error) {
	title, body, err := h.workspaces.DraftPR(ctx, id, h.workspaceGenerator(ctx, id))
	if err != nil {
		return dto.PRDraft{}, workspaceErr(err)
	}
	return dto.PRDraft{Title: title, Body: body}, nil
}

// CreateWorkspacePR pushes a workspace's branch and opens a pull request.
func (h *Backend) CreateWorkspacePR(ctx context.Context, req dto.WorkspacePRRequest) (*dto.PRStatus, error) {
	pr, err := h.workspaces.CreatePR(ctx, req.Workspace, req.Title, req.Body, req.Draft)
	if err != nil {
		return nil, workspaceErr(err)
	}
	return pr, nil
}

// roleTerminals returns the latest running terminal for each role in a
// directory, or its most recent completed terminal when none is running.
func (h *Backend) roleTerminals(ctx context.Context, dir string) (map[string]*dto.TerminalInfo, error) {
	list, err := h.orch.ListTerminals(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*dto.TerminalInfo{}
	for _, t := range list {
		if t.Role == "" || t.Directory != dir {
			continue
		}
		cur := out[t.Role]
		if cur == nil || t.Running && !cur.Running || t.Running == cur.Running && t.CreatedAt >= cur.CreatedAt {
			placed := h.placeTerminal(t)
			out[t.Role] = &placed
		}
	}
	return out, nil
}

// runSetup starts the workspace's setup in a terminal of its own, or returns
// the one running. Setup is not retried: a failed start is reported, and
// running it again is the user's call.
func (h *Backend) runSetup(ctx context.Context, id string) (dto.TerminalInfo, error) {
	l, err := h.workspaces.LoadConfig(ctx, id)
	if err == nil {
		err = l.Runnable()
	}
	if err != nil {
		return dto.TerminalInfo{}, workspaceErr(err)
	}
	if len(l.Config.Setup) == 0 {
		return dto.TerminalInfo{}, errors.New("wada.json has no setup")
	}
	return h.startRun(ctx, dto.TerminalCreateRequest{Name: "Setup", Directory: l.Workspace.Directory,
		Command: l.SetupCommand(), Env: l.Env(""), Role: workspaces.SetupRole})
}

// startRun reuses a running terminal for the directory and role. Its caller
// holds the workspace service lock through lookup and creation.
func (h *Backend) startRun(ctx context.Context, req dto.TerminalCreateRequest) (dto.TerminalInfo, error) {
	running, err := h.roleTerminals(ctx, req.Directory)
	if err != nil {
		return dto.TerminalInfo{}, err
	}
	if t := running[req.Role]; t != nil && t.Running {
		return *t, nil
	}
	info, err := h.orch.CreateTerminal(ctx, req)
	if err != nil {
		return dto.TerminalInfo{}, err
	}
	return h.placeTerminal(info), nil
}

// startService starts a service in a terminal of its own, or returns the one
// it runs in.
func (h *Backend) startService(ctx context.Context, id, name string) (dto.TerminalInfo, error) {
	l, err := h.workspaces.LoadConfig(ctx, id)
	if err == nil {
		err = l.Runnable()
	}
	if err != nil {
		return dto.TerminalInfo{}, workspaceErr(err)
	}
	def, _, ok := l.Service(name)
	if !ok {
		return dto.TerminalInfo{}, errors.New("wada.json has no service " + name)
	}
	return h.startRun(ctx, dto.TerminalCreateRequest{Name: def.Name, Directory: l.Workspace.Directory,
		Command: def.Command, Env: l.Env(def.Name), Role: workspaces.ServiceRole(def.Name)})
}

// stopService ends a running service's terminal.
func (h *Backend) stopService(ctx context.Context, id, name string) error {
	dir, err := h.workspaceDir(id, "")
	if err != nil {
		return err
	}
	running, err := h.roleTerminals(ctx, dir)
	if err != nil {
		return err
	}
	t := running[workspaces.ServiceRole(name)]
	if t == nil || !t.Running {
		return nil
	}
	return h.orch.KillTerminal(ctx, t.ID)
}
