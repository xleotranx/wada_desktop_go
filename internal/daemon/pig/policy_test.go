package pig

import (
	"encoding/json"
	"testing"

	"wada-desktop-go/internal/protocol"
)

func TestAccessPolicies(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		policy     *protocol.ToolPolicy
		kind       protocol.ToolKind
		want       permission
	}{
		{"read", modeAsk, nil, protocol.ToolRead, permit},
		{"write", modeAsk, nil, protocol.ToolEdit, ask},
		{"shell", modeAsk, nil, protocol.ToolShell, ask},
		{"web", modeAsk, nil, protocol.ToolFetch, ask},
		{"unknown", modeAsk, nil, protocol.ToolOther, ask},
		{"full", modeFull, nil, protocol.ToolEdit, permit},
		{"child denies full", modeFull, &protocol.ToolPolicy{Deny: []protocol.ToolKind{protocol.ToolEdit}}, protocol.ToolEdit, deny},
		{"child asks full", modeFull, &protocol.ToolPolicy{}, protocol.ToolShell, ask},
		{"deny wins", modeFull, &protocol.ToolPolicy{Allow: []protocol.ToolKind{protocol.ToolRead}, Deny: []protocol.ToolKind{protocol.ToolRead}}, protocol.ToolRead, deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := permissionFor(tc.mode, tc.policy, tc.kind); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChiefToolKinds(t *testing.T) {
	for name, want := range map[string]protocol.ToolKind{
		"wait_agent":         protocol.ToolRead,
		"inspect_agent_diff": protocol.ToolRead,
		"stop_agent":         protocol.ToolEdit,
		"create_workspace":   protocol.ToolEdit,
		"archive_workspace":  protocol.ToolEdit,
		"list_workspaces":    protocol.ToolRead,
		"app_list":           protocol.ToolRead,
		"app_get":            protocol.ToolRead,
		"app_open":           protocol.ToolRead,
		"app_create":         protocol.ToolEdit,
		"app_update":         protocol.ToolEdit,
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
	for name, want := range map[string]protocol.ToolKind{
		"bash":             protocol.ToolShell,
		"read":             protocol.ToolRead,
		"grep":             protocol.ToolSearch,
		"edit":             protocol.ToolEdit,
		"web_search":       protocol.ToolFetch,
		"create_workspace": protocol.ToolOther,
		"list_profiles":    protocol.ToolOther,
		"wait_agent":       protocol.ToolOther,
		"stop_agent":       protocol.ToolOther,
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
