package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"wada-desktop-go/internal/daemon/workspaces"

	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/profiles"
	"wada-desktop-go/internal/protocol"
)

// ChiefTools constructs PiG's Chief Agent orchestration tools bound to the
// calling conversation's session, workspace directory and mode.
func (o *Orchestrator) ChiefTools(getCtx func() pig.ChiefContext) []pig.Tool {
	tools := []pig.Tool{
		{
			Name:        "list_providers",
			Label:       "List coding agent harnesses",
			Description: "List available coding-agent providers/harnesses (embedded PiG, Claude Code, Codex, Pi, ACP CLIs) and their availability.",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return o.Harnesses(ctx)
			},
		},
		{
			Name:  "list_profiles",
			Label: "List agent profiles",
			Description: "List the agent profiles spawn_agent can start: the user's and this project's named agents, each " +
				"with its harness, mode, description and the instructions its first prompt begins with.",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return o.Profiles(ctx, getCtx().Dir)
			},
		},
		{
			Name:  "create_workspace",
			Label: "Create workspace",
			Description: "Create a workspace for parallel work in this conversation's project: a new Git worktree on its own branch " +
				"(isolation \"worktree\"; mode \"branch-off\" from a ref, \"checkout-branch\" for an existing branch, or " +
				"\"checkout-pr\" for a pull request), or an existing worktree (isolation \"existing\" with its path). " +
				"Runs the project's trusted wada.json setup in it before returning. " +
				"Returns the workspace, whose id spawn_agent takes, and what its setup did.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"isolation": map[string]any{"type": "string", "enum": []string{"worktree", "existing"}},
					"mode":      map[string]any{"type": "string", "enum": []string{"branch-off", "checkout-branch", "checkout-pr"}},
					"from":      map[string]any{"type": "string", "description": "branch-off: the ref to start from (default: origin's default branch); checkout-branch: the branch"},
					"pr":        map[string]any{"type": "integer", "description": "checkout-pr: the pull request number"},
					"path":      map[string]any{"type": "string", "description": "existing: the worktree's directory"},
					"slug":      map[string]any{"type": "string", "description": "Short task slug naming the worktree and its new branch"},
					"title":     map[string]any{"type": "string"},
				},
				"required":             []string{"isolation"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Isolation protocol.Isolation `json:"isolation"`
					Mode      protocol.StartMode `json:"mode"`
					From      string             `json:"from"`
					PR        int                `json:"pr"`
					Path      string             `json:"path"`
					Slug      string             `json:"slug"`
					Title     string             `json:"title"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				w, err := o.workspaces.Create(ctx, protocol.WorkspaceCreateRequest{Project: here.Project, Isolation: in.Isolation,
					Mode: in.Mode, From: in.From, PR: in.PR, Path: in.Path, Slug: in.Slug, Title: in.Title})
				if err != nil {
					return nil, err
				}
				return map[string]any{"workspace": w, "setup": newWorkspaceSetup(ctx, o.workspaces, w.ID)}, nil
			},
		},
		{
			Name:        "list_workspaces",
			Label:       "List workspaces",
			Description: "List the active workspaces of this conversation's project, with their directories, branches and bases.",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				return o.workspaces.Workspaces(here.Project, false), nil
			},
		},
		{
			Name:  "archive_workspace",
			Label: "Archive workspace",
			Description: "Archive a worktree workspace of this conversation's project, removing a worktree Wada made. One with " +
				"uncommitted changes is refused unless force, which discards them; its commits stay on its branch.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string"},
					"force":        map[string]any{"type": "boolean"},
				},
				"required":             []string{"workspace_id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkspaceID string `json:"workspace_id"`
					Force       bool   `json:"force"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				if _, err := o.projectWorkspace(getCtx().Dir, in.WorkspaceID); err != nil {
					return nil, err
				}
				if err := o.workspaces.Archive(ctx, in.WorkspaceID, in.Force); err != nil {
					return nil, err
				}
				return map[string]any{"archived": true, "workspaceId": in.WorkspaceID}, nil
			},
		},
		{
			Name:        "spawn_agent",
			Label:       "Spawn worker agent",
			Description: "Spawn a worker session backed by embedded PiG (\"pig\") or an external harness (e.g. claude, codex, opencode, gemini) in this conversation's folder, a folder inside it, or a workspace of its project (workspace_id, from create_workspace). A profile (from list_profiles) gives the harness, mode and the instructions the worker's first prompt begins with; provider and mode override it. Mode \"full\" runs without approvals and applies only when this conversation itself works without approvals.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"profile":      map[string]any{"type": "string", "description": "An agent profile's name"},
					"provider":     map[string]any{"type": "string"},
					"name":         map[string]any{"type": "string"},
					"workspace_id": map[string]any{"type": "string", "description": "A workspace of this conversation's project"},
					"directory":    map[string]any{"type": "string", "description": "A folder inside this conversation's folder"},
					"mode":         map[string]any{"type": "string", "enum": []string{"ask", "full"}},
				},
				"required":             []string{"name"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Profile     string `json:"profile"`
					Provider    string `json:"provider"`
					Name        string `json:"name"`
					WorkspaceID string `json:"workspace_id"`
					Directory   string `json:"directory"`
					Mode        string `json:"mode"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				cc := getCtx()
				var prof *protocol.AgentProfile
				if in.Profile != "" {
					p, err := profiles.Find(o.dataDir, cc.Dir, in.Profile)
					if err != nil {
						return nil, err
					}
					prof = &p
					in.Provider = cmp.Or(in.Provider, p.Provider, "pig")
					in.Mode = cmp.Or(in.Mode, p.Mode)
				}
				if in.Provider == "" {
					return nil, errors.New("spawn_agent needs a provider or a profile")
				}
				// A worker never gets more access than the conversation
				// that spawns it: approvals in ask mode stay approvals.
				mode := in.Mode
				if mode == "" || !cc.FullAccess {
					mode = "ask"
				}
				args := spawnWorkerArgs{ParentSession: cc.SessionID, Provider: in.Provider, Name: in.Name,
					Directory: cc.Dir, Mode: mode, Profile: prof}
				switch {
				case in.WorkspaceID != "":
					w, err := o.projectWorkspace(cc.Dir, in.WorkspaceID)
					if err != nil {
						return nil, err
					}
					args.Directory, args.Branch, args.WorktreePath = w.Directory, w.Branch, w.WorktreeRoot
				case in.Directory != "":
					dir, err := o.workerDir(cc.Dir, in.Directory)
					if err != nil {
						return nil, err
					}
					args.Directory = dir
				}
				return o.spawnWorker(ctx, args)
			},
		},
		{
			Name:        "send_agent",
			Label:       "Send prompt to worker",
			Description: "Send a prompt/task to a spawned worker agent.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"worker_id": map[string]any{"type": "string"},
					"prompt":    map[string]any{"type": "string"},
				},
				"required":             []string{"worker_id", "prompt"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkerID string `json:"worker_id"`
					Prompt   string `json:"prompt"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				parentID := getCtx().SessionID
				w := o.getWorker(in.WorkerID)
				if w == nil || w.snapshot().ParentSession != parentID {
					return nil, fmt.Errorf("worker %q not found under this session", in.WorkerID)
				}
				if _, err := o.Send(ctx, protocol.SendRequest{Session: in.WorkerID, Text: in.Prompt}); err != nil {
					return nil, err
				}
				return map[string]string{"status": "sent", "workerId": in.WorkerID}, nil
			},
		},
		{
			Name:        "wait_agent",
			Label:       "Wait for workers",
			Description: "Wait until specified workers finish their active turn (completed, failed, or stopped), or timeout. Set mode \"any\" to wake as soon as the first worker settles, and return_on_approval true to wake early if a worker pauses waiting for human approval.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"worker_ids":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"mode":               map[string]any{"type": "string", "enum": []string{"all", "any"}},
					"return_on_approval": map[string]any{"type": "boolean"},
					"timeout_seconds":    map[string]any{"type": "integer"},
				},
				"required":             []string{"worker_ids"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkerIDs        []string `json:"worker_ids"`
					Mode             string   `json:"mode"`
					ReturnOnApproval bool     `json:"return_on_approval"`
					TimeoutSeconds   int      `json:"timeout_seconds"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				if len(in.WorkerIDs) == 0 {
					return []protocol.WorkerInfo{}, nil
				}
				parentID := getCtx().SessionID
				timeout := 300 * time.Second
				if in.TimeoutSeconds > 0 {
					timeout = time.Duration(in.TimeoutSeconds) * time.Second
				}
				wctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()

				if in.Mode == "any" {
					info, err := o.waitAnyWorker(wctx, parentID, in.WorkerIDs, in.ReturnOnApproval)
					if err != nil {
						return nil, err
					}
					return []protocol.WorkerInfo{info}, nil
				}

				results := make([]protocol.WorkerInfo, 0, len(in.WorkerIDs))
				for _, wid := range in.WorkerIDs {
					info, err := o.waitOneWorker(wctx, parentID, wid, in.ReturnOnApproval)
					if err != nil {
						return nil, err
					}
					results = append(results, info)
				}
				return results, nil
			},
		},
		{
			Name:        "list_agents",
			Label:       "List worker agents",
			Description: "List worker agents spawned under this conversation (scope \"session\", default) or across all conversations in this project (scope \"project\").",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope": map[string]any{"type": "string", "enum": []string{"session", "project"}},
				},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Scope string `json:"scope"`
				}
				if len(params) > 0 {
					if err := json.Unmarshal(params, &in); err != nil {
						return nil, err
					}
				}
				cc := getCtx()
				if in.Scope != "project" {
					return o.Workers(ctx, cc.SessionID)
				}
				all, err := o.Workers(ctx, "")
				if err != nil {
					return nil, err
				}
				out := make([]protocol.WorkerInfo, 0, len(all))
				for _, w := range all {
					if w.ParentSession == cc.SessionID || o.sameProject(cc.Dir, w.Directory) {
						out = append(out, w)
					}
				}
				return out, nil
			},
		},
		{
			Name:        "read_agent_output",
			Label:       "Read worker output",
			Description: "Read a worker agent's messages and latest assistant output (works for workers spawned by this conversation or read-only for other workers in the same project).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"worker_id": map[string]any{"type": "string"},
					"limit":     map[string]any{"type": "integer", "description": "Maximum number of recent messages to return (default 10)"},
				},
				"required":             []string{"worker_id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkerID string `json:"worker_id"`
					Limit    int    `json:"limit"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				cc := getCtx()
				w := o.getWorker(in.WorkerID)
				if w == nil {
					return nil, fmt.Errorf("worker %q not found", in.WorkerID)
				}
				snap := w.snapshot()
				if snap.ParentSession != cc.SessionID && !o.sameProject(cc.Dir, snap.Directory) {
					return nil, fmt.Errorf("worker %q not found under this session or project", in.WorkerID)
				}
				msgs, err := o.Messages(ctx, in.WorkerID)
				if err != nil {
					return nil, err
				}
				limit := in.Limit
				if limit <= 0 {
					limit = 10
				}
				if len(msgs) > limit {
					msgs = msgs[len(msgs)-limit:]
				}
				latestText := ""
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].Role == protocol.RoleAssistant {
						var b strings.Builder
						for _, p := range msgs[i].Parts {
							if p.Kind == protocol.PartText {
								b.WriteString(p.Text)
							}
						}
						latestText = strings.TrimSpace(b.String())
						break
					}
				}
				return map[string]any{
					"worker":   snap,
					"output":   latestText,
					"messages": msgs,
				}, nil
			},
		},
		{
			Name:        "inspect_agent_diff",
			Label:       "Inspect worker Git diff",
			Description: "Inspect uncommitted file changes produced by a worker in its worktree.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"worker_id": map[string]any{"type": "string"},
				},
				"required":             []string{"worker_id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkerID string `json:"worker_id"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				parentID := getCtx().SessionID
				w := o.getWorker(in.WorkerID)
				if w == nil || w.snapshot().ParentSession != parentID {
					return nil, fmt.Errorf("worker %q not found under this session", in.WorkerID)
				}
				return o.Changes(ctx, in.WorkerID)
			},
		},
		{
			Name:        "stop_agent",
			Label:       "Stop worker",
			Description: "Stop a worker agent: end its turn and its process. The worker and its transcript stay for review, and it takes no more prompts; spawn a new one to continue. Its workspace stays; archive_workspace removes it.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"worker_id": map[string]any{"type": "string"},
				},
				"required":             []string{"worker_id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkerID string `json:"worker_id"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				w := o.getWorker(in.WorkerID)
				if w == nil || w.snapshot().ParentSession != getCtx().SessionID {
					return nil, fmt.Errorf("worker %q not found under this session", in.WorkerID)
				}
				if err := o.stopWorker(ctx, w); err != nil {
					return nil, err
				}
				return map[string]any{"stopped": true, "workerId": in.WorkerID}, nil
			},
		},
		{
			Name:        "commit_workspace",
			Label:       "Commit workspace changes",
			Description: "Stage and commit all working-tree changes in a workspace of this conversation's project.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string"},
					"message":      map[string]any{"type": "string"},
				},
				"required":             []string{"workspace_id", "message"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkspaceID string `json:"workspace_id"`
					Message     string `json:"message"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				if _, err := o.projectWorkspace(getCtx().Dir, in.WorkspaceID); err != nil {
					return nil, err
				}
				hash, err := o.workspaces.Commit(ctx, in.WorkspaceID, in.Message)
				if err != nil {
					return nil, err
				}
				return map[string]any{"committed": true, "workspaceId": in.WorkspaceID, "commit": hash}, nil
			},
		},
		{
			Name:        "create_pr",
			Label:       "Create pull request",
			Description: "Push a workspace's branch and create a pull request via gh.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string"},
					"title":        map[string]any{"type": "string"},
					"body":         map[string]any{"type": "string"},
					"draft":        map[string]any{"type": "boolean"},
				},
				"required":             []string{"workspace_id", "title"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					WorkspaceID string `json:"workspace_id"`
					Title       string `json:"title"`
					Body        string `json:"body"`
					Draft       bool   `json:"draft"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				if _, err := o.projectWorkspace(getCtx().Dir, in.WorkspaceID); err != nil {
					return nil, err
				}
				return o.workspaces.CreatePR(ctx, in.WorkspaceID, in.Title, in.Body, in.Draft)
			},
		},
		{
			Name:        "merge_workspace",
			Label:       "Merge workspace branch",
			Description: "Merge a source workspace's branch into a target workspace of this project (strategy \"merge\" default, or \"squash\"). Refuses if conflicts occur without force-overwriting.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"source_workspace_id": map[string]any{"type": "string"},
					"target_workspace_id": map[string]any{"type": "string"},
					"strategy":            map[string]any{"type": "string", "enum": []string{"merge", "squash"}},
				},
				"required":             []string{"source_workspace_id", "target_workspace_id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					SourceID string `json:"source_workspace_id"`
					TargetID string `json:"target_workspace_id"`
					Strategy string `json:"strategy"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				if in.SourceID == in.TargetID {
					return nil, errors.New("source and target workspaces must be different")
				}
				src, err := o.projectWorkspace(getCtx().Dir, in.SourceID)
				if err != nil {
					return nil, err
				}
				dst, err := o.projectWorkspace(getCtx().Dir, in.TargetID)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(src.Branch) == "" {
					return nil, fmt.Errorf("source workspace %q has no branch to merge", in.SourceID)
				}
				args := []string{"-C", dst.Directory, "merge"}
				if in.Strategy == "squash" {
					args = append(args, "--squash", src.Branch)
				} else {
					args = append(args, "--no-edit", src.Branch)
				}
				out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
				if err != nil {
					return nil, fmt.Errorf("git merge failed: %w\n%s", err, tail(string(out), 2000))
				}
				return map[string]any{
					"merged":   true,
					"source":   src.Branch,
					"target":   dst.Branch,
					"strategy": cmp.Or(in.Strategy, "merge"),
					"output":   strings.TrimSpace(string(out)),
				}, nil
			},
		},
	}
	if o.preview != nil {
		tools = append(tools, o.previewTool(getCtx))
	}
	if o.store != nil && o.workspaces != nil {
		tools = append(tools, o.miniAppTools(getCtx)...)
	}
	if o.search != nil {
		tools = append(tools, o.memoryTools(getCtx)...)
	}
	if o.ports != nil {
		tools = append(tools, o.portTools(getCtx)...)
	}
	return tools
}

// workerDir resolves a requested worker folder, which must exist and, with
// symlinks resolved, be the conversation's folder or inside it.
func (o *Orchestrator) workerDir(parentDir, requested string) (string, error) {
	dir := requested
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(parentDir, dir)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("directory %q: %w", requested, err)
	}
	if root, err := filepath.EvalSymlinks(parentDir); err == nil && within(root, real) {
		return real, nil
	}
	return "", fmt.Errorf("directory %q is not inside this conversation's folder; use a workspace", requested)
}

// workspaceHere is the active workspace the conversation in dir works in.
func (o *Orchestrator) workspaceHere(dir string) (protocol.WorkspaceInfo, error) {
	if o.workspaces == nil {
		return protocol.WorkspaceInfo{}, errors.New("this daemon keeps no workspaces")
	}
	w, ok := o.workspaces.Active(dir)
	if !ok {
		return protocol.WorkspaceInfo{}, errors.New("this conversation's folder is no active workspace")
	}
	if p, _ := o.workspaces.Project(w.Project); p.Inbox {
		return protocol.WorkspaceInfo{}, errors.New("a conversation in the Inbox has no project; start it in a project")
	}
	return w, nil
}

// projectWorkspace is an active workspace of the project the conversation in
// dir works in.
func (o *Orchestrator) projectWorkspace(dir, id string) (protocol.WorkspaceInfo, error) {
	here, err := o.workspaceHere(dir)
	if err != nil {
		return protocol.WorkspaceInfo{}, err
	}
	w, ok := o.workspaces.Workspace(id)
	if !ok || w.Archived != 0 || w.Project != here.Project {
		return protocol.WorkspaceInfo{}, fmt.Errorf("workspace %q is no active workspace of this project", id)
	}
	return w, nil
}

// within reports whether path is root or below it.
func within(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isTerminalWorkerStatus(st protocol.WorkerStatus) bool {
	switch st {
	case protocol.WorkerCompleted, protocol.WorkerFailed, protocol.WorkerStopped:
		return true
	case protocol.WorkerIdle, protocol.WorkerRunning, protocol.WorkerWaitingApproval:
		return false
	}
	return false
}

func (o *Orchestrator) sameProject(dirA, dirB string) bool {
	if o.workspaces == nil || dirA == "" || dirB == "" {
		return false
	}
	wA, okA := o.workspaces.Active(dirA)
	wB, okB := o.workspaces.Active(dirB)
	if !okA || !okB {
		return false
	}
	return wA.Project != "" && wA.Project == wB.Project
}

func isWakeStatus(st protocol.WorkerStatus, returnOnApproval bool) bool {
	if isTerminalWorkerStatus(st) {
		return true
	}
	return returnOnApproval && st == protocol.WorkerWaitingApproval
}

func (o *Orchestrator) waitOneWorker(ctx context.Context, parentID, workerID string, returnOnApproval bool) (protocol.WorkerInfo, error) {
	for {
		w := o.getWorker(workerID)
		if w == nil {
			return protocol.WorkerInfo{}, fmt.Errorf("worker %q not found", workerID)
		}
		info := w.snapshot()
		if info.ParentSession != parentID {
			return protocol.WorkerInfo{}, fmt.Errorf("worker %q does not belong to this session", workerID)
		}
		if isWakeStatus(info.Status, returnOnApproval) {
			return info, nil
		}
		waitCh, unsub := o.subscribeWaiter(workerID)
		// Re-check after registering waiter so we never miss a racing completion.
		info = w.snapshot()
		if isWakeStatus(info.Status, returnOnApproval) {
			unsub()
			return info, nil
		}
		select {
		case <-waitCh:
		case <-ctx.Done():
			unsub()
			return protocol.WorkerInfo{}, errors.New("timed out waiting for worker " + workerID)
		}
	}
}

func (o *Orchestrator) waitAnyWorker(ctx context.Context, parentID string, workerIDs []string, returnOnApproval bool) (protocol.WorkerInfo, error) {
	// Validate ownership and check for an already-settled worker first.
	for _, wid := range workerIDs {
		w := o.getWorker(wid)
		if w == nil {
			return protocol.WorkerInfo{}, fmt.Errorf("worker %q not found", wid)
		}
		info := w.snapshot()
		if info.ParentSession != parentID {
			return protocol.WorkerInfo{}, fmt.Errorf("worker %q does not belong to this session", wid)
		}
		if isWakeStatus(info.Status, returnOnApproval) {
			return info, nil
		}
	}

	type result struct {
		info protocol.WorkerInfo
		err  error
	}
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan result, len(workerIDs))
	for _, wid := range workerIDs {
		go func(id string) {
			info, err := o.waitOneWorker(subCtx, parentID, id, returnOnApproval)
			ch <- result{info: info, err: err}
		}(wid)
	}
	select {
	case r := <-ch:
		return r.info, r.err
	case <-ctx.Done():
		return protocol.WorkerInfo{}, errors.New("timed out waiting for any worker")
	}
}

// tail is the end of s, at most n bytes.
// newWorkspaceSetup runs a new workspace's wada.json setup and says what it
// did. A project without a wada.json, or one without setup steps, has none
// to run: that is not a failure.
func newWorkspaceSetup(ctx context.Context, spaces *workspaces.Service, id string) string {
	l, err := spaces.LoadConfig(ctx, id)
	switch {
	case err != nil:
		return "failed: " + err.Error()
	case !l.Found:
		return "none: the project has no wada.json"
	case l.Err == nil && len(l.Config.Setup) == 0:
		return "none: its wada.json has no setup"
	}
	out, err := spaces.RunSetup(ctx, id)
	switch {
	case errors.Is(err, workspaces.ErrUntrusted):
		return "not run: the project's wada.json isn't trusted yet; the user can trust it in the app"
	case err != nil:
		return "failed: " + err.Error() + "\n" + tail(out, 2000)
	}
	if out == "" {
		return "ran"
	}
	return "ran:\n" + tail(out, 2000)
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
