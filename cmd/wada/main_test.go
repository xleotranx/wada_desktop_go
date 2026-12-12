package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"slices"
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
	for _, filter := range []string{"project", "space with spaces", "dự-án"} {
		t.Run(fmt.Sprint(filter), func(t *testing.T) {
			pages := &pagedSessions{}
			var out strings.Builder
			if err := runList(t.Context(), pages, &out, []string{"--workspace", filter}); err != nil {
				t.Fatal(err)
			}
			if out.String() != "newer\t\t\t\nolder\t\t\t\n" || len(pages.queries) != 2 ||
				pages.queries[1].Workspace != filter || pages.queries[1].Cursor != "second" {
				t.Fatalf("unexpected output %q or queries %+v", out.String(), pages.queries)
			}
		})
	}
}

// Trusting a wada.json allows every command in it, so the listing shows
// them all, teardown included.
func TestWorkspaceListShowsTitles(t *testing.T) {
	for _, title := range []string{"Fix the remove guard", "dự án", "--option"} {
		t.Run(fmt.Sprint(title), func(t *testing.T) { checkWorkspaceListShowsTitles(t, title) })
	}
}

func checkWorkspaceListShowsTitles(t *testing.T, title string) {
	var out strings.Builder
	if err := printWorkspacesTo(&out, []protocol.WorkspaceInfo{
		{ID: "wks_1", Project: "prj_1", Directory: "/w/app", Isolation: protocol.IsolationWorktree, Branch: "wada/fix", Title: title},
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"wks_1", "wada/fix", "/w/app", "worktree", title} {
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

// c6097f5, 43384d7: flags can move around operands, and -- ends all option parsing.
func FuzzInterspersedFlags(f *testing.F) {
	f.Add("--", "--name", uint8(2))
	f.Add("abc", "--", uint8(0))
	f.Fuzz(func(t *testing.T, value, operand string, position uint8) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		name := fs.String("name", "", "")
		yes := fs.Bool("yes", false, "")
		args := []string{"first", "second"}
		i := int(position % 3)
		args = slices.Insert(args, i, "--yes", "--name", value)
		args = append(args, "--", operand, "--name", "literal")
		got, err := parseInterspersed(fs, args)
		if err != nil || !*yes || *name != value || !slices.Equal(got, []string{"first", "second", operand, "--name", "literal"}) {
			t.Fatalf("args %q got %q, name %q, %v", args, got, *name, err)
		}
		if dir, err := workDir(true, operand); err != nil || dir != operand {
			t.Fatalf("remote directory changed to %q", dir)
		}
	})
}

func TestConfigCommandCoverage(t *testing.T) {
	for n := range 32 {
		cfg := protocol.WorkspaceConfig{Found: true, Trusted: n%2 == 0}
		for i := range n {
			cfg.Setup = append(cfg.Setup, fmt.Sprintf("setup-%02d", i))
			cfg.Teardown = append(cfg.Teardown, fmt.Sprintf("stop-%02d", i))
			cfg.Services = append(cfg.Services, protocol.ServiceStatus{Name: "dev", Command: fmt.Sprintf("run-%02d", i)})
		}
		var out strings.Builder
		printConfigTo(&out, cfg)
		for i := range n {
			for _, cmd := range []string{cfg.Setup[i], cfg.Teardown[i], cfg.Services[i].Command} {
				if strings.Count(out.String(), cmd) != 1 {
					t.Fatalf("missing or repeated %q in %q", cmd, out.String())
				}
			}
		}
	}
}

func FuzzPasswordConfirmation(f *testing.F) {
	f.Add("", "", uint8(0))
	f.Add("one", "two", uint8(0))
	f.Add("same", "same", uint8(0))
	f.Add("same", "same", uint8(2))
	f.Fuzz(func(t *testing.T, first, second string, failure uint8) {
		reads := 0
		got, err := confirmPassword(func(string) (string, error) {
			reads++
			if int(failure) == reads {
				return "", fmt.Errorf("read failed")
			}
			return []string{first, second}[reads-1], nil
		})
		accept := first != "" && first == second && failure != 1 && failure != 2
		if (err == nil) != accept || accept && got != first || !accept && got != "" {
			t.Fatal("unexpected confirmation outcome")
		}
		if (reads == 1) != (first == "" || failure == 1) {
			t.Fatalf("unexpected read count %d", reads)
		}
	})
}

func FuzzRemoteWorkDir(f *testing.F) {
	for _, dir := range []string{"", "../a b", "~/project", "C:\\workspace", "/work/./app"} {
		f.Add(dir)
	}
	f.Fuzz(func(t *testing.T, dir string) {
		if got, err := workDir(true, dir); err != nil || got != dir {
			t.Fatalf("remote path %q changed to %q (%v)", dir, got, err)
		}
	})
}
