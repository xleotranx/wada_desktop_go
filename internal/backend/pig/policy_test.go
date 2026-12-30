package pig

import (
	"encoding/json"
	"testing"

	"wada-desktop-go/internal/backend/dto"
)

func TestAccessPolicies(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		policy     *dto.ToolPolicy
		kind       dto.ToolKind
		want       permission
	}{
		{"read", modeAsk, nil, dto.ToolRead, permit},
		{"write", modeAsk, nil, dto.ToolEdit, ask},
		{"shell", modeAsk, nil, dto.ToolShell, ask},
		{"web", modeAsk, nil, dto.ToolFetch, ask},
		{"unknown", modeAsk, nil, dto.ToolOther, ask},
		{"full", modeFull, nil, dto.ToolEdit, permit},
		{"child denies full", modeFull, &dto.ToolPolicy{Deny: []dto.ToolKind{dto.ToolEdit}}, dto.ToolEdit, deny},
		{"child asks full", modeFull, &dto.ToolPolicy{}, dto.ToolShell, ask},
		{"deny wins", modeFull, &dto.ToolPolicy{Allow: []dto.ToolKind{dto.ToolRead}, Deny: []dto.ToolKind{dto.ToolRead}}, dto.ToolRead, deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := permissionFor(tc.mode, tc.policy, tc.kind); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChiefToolKinds(t *testing.T) {
	for name, want := range map[string]dto.ToolKind{
		"wait_agent":         dto.ToolRead,
		"inspect_agent_diff": dto.ToolRead,
		"stop_agent":         dto.ToolEdit,
		"create_workspace":   dto.ToolEdit,
		"archive_workspace":  dto.ToolEdit,
		"list_workspaces":    dto.ToolRead,
		"app_list":           dto.ToolRead,
		"app_get":            dto.ToolRead,
		"app_open":           dto.ToolRead,
		"app_create":         dto.ToolEdit,
		"app_update":         dto.ToolEdit,
	} {
		if got := toolKind(name); got != want {
			t.Errorf("toolKind(%q) = %v, want %v", name, got, want)
		}
	}
	if got := permissionFor(modeAsk, nil, toolKind("stop_agent")); got != ask {
		t.Fatalf("stop_agent permission in ask mode = %v, want ask", got)
	}
	if got := permissionFor(modeAsk, nil, toolKind("app_create")); got != ask {
		t.Fatalf("app_create permission in ask mode = %v, want ask", got)
	}
	if got := permissionFor(modeAsk, nil, toolKind("app_update")); got != ask {
		t.Fatalf("app_update permission in ask mode = %v, want ask", got)
	}
}

// A Chief tool is shown by its name: its permission kind says what it may do,
// not what it is, so create_workspace must not read as "Edited files".
func TestChiefToolsShowTheirName(t *testing.T) {
	for name, want := range map[string]dto.ToolKind{
		"bash":             dto.ToolShell,
		"read":             dto.ToolRead,
		"grep":             dto.ToolSearch,
		"edit":             dto.ToolEdit,
		"web_search":       dto.ToolFetch,
		"create_workspace": dto.ToolOther,
		"list_profiles":    dto.ToolOther,
		"wait_agent":       dto.ToolOther,
		"stop_agent":       dto.ToolOther,
	} {
		if got := displayKind(name); got != want {
			t.Errorf("displayKind(%q) = %v, want %v", name, got, want)
		}
	}
}

// An approval shows the call's command or path as written, and other
// arguments as JSON that keeps & < > readable.
func TestApprovalResourceIsReadable(t *testing.T) {
	for args, want := range map[string]string{
		`{"command":"cd /w && git status"}`: "cd /w && git status",
		`{"path":"main.go","content":"x"}`:  "main.go",
		`{"name":"a<b","n":2}`:              `{"n":2,"name":"a<b"}`,
		`[1]`:                               `[1]`,
	} {
		if got := approvalResource(json.RawMessage(args)); got != want {
			t.Errorf("approvalResource(%s) = %q, want %q", args, got, want)
		}
	}
}
