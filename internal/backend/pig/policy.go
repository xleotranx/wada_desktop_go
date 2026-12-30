package pig

import (
	"slices"
	"wada-desktop-go/internal/backend/dto"
)

const (
	modeAsk  = "ask"
	modeFull = "full"
)

type permission uint8

const (
	ask permission = iota
	permit
	deny
)

func permissionFor(mode string, policy *dto.ToolPolicy, kind dto.ToolKind) permission {
	if policy != nil {
		if slices.Contains(policy.Deny, kind) {
			return deny
		}
		if slices.Contains(policy.Allow, kind) {
			return permit
		}
		return ask
	}
	if mode == modeFull || kind == dto.ToolRead || kind == dto.ToolSearch {
		return permit
	}
	return ask
}

// displayKind is what a call is shown as. PiG's coding tools show their kind;
// the Chief tools and any others show their own name, since their permission
// kind says what they may do ("edit" for create_workspace), not what they are.
func displayKind(name string) dto.ToolKind {
	switch name {
	case "bash", "shell", "read", "grep", "find", "ls", "write", "edit", "apply_patch", "fetch", "web", "web_search":
		return toolKind(name)
	default:
		return dto.ToolOther
	}
}

// toolKind is the kind a call's permission is decided by.
func toolKind(name string) dto.ToolKind {
	switch name {
	case "bash", "shell":
		return dto.ToolShell
	case "read", "codemode":
		return dto.ToolRead
	case "grep", "find", "ls":
		return dto.ToolSearch
	// archive_workspace can force-remove a worktree and its uncommitted work.
	case "write", "edit", "apply_patch", "create_workspace", "archive_workspace", "stop_agent",
		"commit_workspace", "create_pr", "merge_workspace", "app_create", "app_update":
		return dto.ToolEdit
	case "fetch", "web", "web_search":
		return dto.ToolFetch
	case "list_profiles", "list_workspaces", "list_agents", "read_agent_output", "wait_agent", "inspect_agent_diff",
		"app_list", "app_get", "app_open",
		"history_search", "history_read", "ports_list":
		return dto.ToolRead
	case "spawn_agent", "send_agent":
		return dto.ToolOther
	default:
		return dto.ToolOther
	}
}
