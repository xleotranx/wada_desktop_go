package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"strings"
	"testing"

	"wada-desktop-go/internal/protocol"
)

func TestParseInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("host add", flag.ContinueOnError)
	cred := fs.String("credential", "", "")
	pos, err := parseInterspersed(fs, []string{"mac", "--credential", "secret", "my-mac.local", "--", "-x"})
	if err != nil {
		t.Fatal(err)
	}
	if *cred != "secret" || fmt.Sprint(pos) != "[mac my-mac.local -x]" {
		t.Fatalf("credential = %q, positional = %v", *cred, pos)
	}
}

func TestAskInteraction(t *testing.T) {
	ask := func(in protocol.Interaction, typed string) protocol.InteractionAnswer {
		in.ID, in.Session = "q1", "s1"
		return askInteraction(bufio.NewReader(strings.NewReader(typed)), in)
	}
	if a := ask(protocol.Interaction{Kind: protocol.InteractionConfirm}, "yes\n"); !a.Confirmed || a.Cancelled || a.ID != "q1" || a.Session != "s1" {
		t.Fatalf("confirm = %+v", a)
	}
	if a := ask(protocol.Interaction{Kind: protocol.InteractionSelect, Options: []string{"a", "b"}}, "2\n"); a.Value != "b" || a.Cancelled {
		t.Fatalf("select = %+v", a)
	}
	if a := ask(protocol.Interaction{Kind: protocol.InteractionSelect, Options: []string{"a"}}, "\n"); !a.Cancelled {
		t.Fatalf("empty select = %+v, want cancelled", a)
	}
	if a := ask(protocol.Interaction{Kind: protocol.InteractionInput, Prefill: "main"}, "\n"); a.Value != "main" || a.Cancelled {
		t.Fatalf("input with prefill = %+v", a)
	}
	if a := ask(protocol.Interaction{Kind: protocol.InteractionInput}, ""); !a.Cancelled {
		t.Fatalf("input at end of input = %+v, want cancelled", a)
	}
}

func TestWorktreeFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		mode protocol.StartMode
		iso  protocol.Isolation
		from string
		pr   int
		path string
		bad  bool
	}{
		{args: nil, mode: protocol.StartBranchOff, iso: protocol.IsolationWorktree},
		{args: []string{"--base", "origin/dev"}, mode: protocol.StartBranchOff, iso: protocol.IsolationWorktree, from: "origin/dev"},
		{args: []string{"--checkout", "fix"}, mode: protocol.StartCheckoutBranch, iso: protocol.IsolationWorktree, from: "fix"},
		{args: []string{"--pr", "12"}, mode: protocol.StartCheckoutPR, iso: protocol.IsolationWorktree, pr: 12},
		{args: []string{"--existing", "/w/x"}, iso: protocol.IsolationExisting, path: "/w/x"},
		{args: []string{"--pr", "1", "--checkout", "x"}, bad: true},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		f := addWorktreeFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		req, err := f.request("prj_1")
		if tc.bad {
			if err == nil {
				t.Fatalf("%v: accepted", tc.args)
			}
			continue
		}
		if err != nil || req.Project != "prj_1" || req.Mode != tc.mode || req.Isolation != tc.iso || req.From != tc.from ||
			req.PR != tc.pr || req.Path != tc.path || req.IdempotencyKey == "" {
			t.Fatalf("%v: %+v %v", tc.args, req, err)
		}
	}
}

type pagedSessions struct{ queries []protocol.SessionQuery }

func (p *pagedSessions) Sessions(_ context.Context, q protocol.SessionQuery) (protocol.SessionPage, error) {
	p.queries = append(p.queries, q)
	if q.Cursor == "" {
		return protocol.SessionPage{Sessions: []protocol.Session{{ID: "newer"}}, Next: "second"}, nil
	}
	return protocol.SessionPage{Sessions: []protocol.Session{{ID: "older"}}}, nil
}

func TestListPrintsEveryPageWithTheSameFilter(t *testing.T) {
	pages := &pagedSessions{}
	var out strings.Builder
	if err := runList(t.Context(), pages, &out, []string{"--workspace", "project"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "newer\t\t\t\nolder\t\t\t\n" || len(pages.queries) != 2 ||
		pages.queries[1].Workspace != "project" || pages.queries[1].Cursor != "second" {
		t.Fatalf("unexpected output %q or queries %+v", out.String(), pages.queries)
	}
}

// Trusting a wada.json allows every command in it, so the listing shows
// them all, teardown included.
func TestWorkspaceListShowsTitles(t *testing.T) {
	var out strings.Builder
	if err := printWorkspacesTo(&out, []protocol.WorkspaceInfo{
		{ID: "wks_1", Project: "prj_1", Directory: "/w/app", Isolation: protocol.IsolationWorktree, Branch: "wada/fix", Title: "Fix the remove guard"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"wks_1", "wada/fix", "/w/app", "worktree", "Fix the remove guard"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q", want, out.String())
		}
	}
}

func TestConfigListsEveryCommand(t *testing.T) {
	var out strings.Builder
	printConfigTo(&out, protocol.WorkspaceConfig{Found: true, Setup: []string{"npm ci"},
		Services: []protocol.ServiceStatus{{Name: "web", Command: "npm run dev", Port: 41000}},
		Teardown: []string{"docker compose down"}})
	for _, want := range []string{"not trusted", "npm ci", "npm run dev", ":41000", "teardown", "docker compose down"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("%q is missing from:\n%s", want, out.String())
		}
	}
}

func TestFlagsRefuseAStrayArgument(t *testing.T) {
	fs := flag.NewFlagSet("workspace create", flag.ContinueOnError)
	fs.String("slug", "", "")
	if err := parseFlags(fs, []string{"prj_1", "--slug", "fix"}); err == nil || !strings.Contains(err.Error(), `"prj_1"`) {
		t.Fatalf("a stray argument = %v", err)
	}
	fs = flag.NewFlagSet("workspace create", flag.ContinueOnError)
	slug := fs.String("slug", "", "")
	if err := parseFlags(fs, []string{"--slug", "fix"}); err != nil || *slug != "fix" {
		t.Fatalf("flags only: %v, slug %q", err, *slug)
	}
}
