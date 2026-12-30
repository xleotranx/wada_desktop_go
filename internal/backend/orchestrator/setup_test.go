package orchestrator

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
	"wada-desktop-go/internal/backend/workspaces"
	"wada-desktop-go/internal/backend/worktree"
)

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "wada@example.com")
	runGit("config", "user.name", "Wada Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	return dir
}

// create_workspace reports a project without a wada.json, or without setup
// steps, as having no setup, not as a failed one.
func TestNewWorkspaceSetupReportsWhatItDid(t *testing.T) {
	for _, silent := range []bool{false, true} {
		t.Run(fmt.Sprint(silent), func(t *testing.T) { checkNewWorkspaceSetupReportsWhatItDid(t, silent) })
	}
}

func checkNewWorkspaceSetupReportsWhatItDid(t *testing.T, silent bool) {
	dataDir := t.TempDir()
	st, err := store.Open(t.Context(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := workspaces.Open(t.Context(), st, workspaces.Options{Inbox: filepath.Join(dataDir, "inbox")})
	if err != nil {
		t.Fatal(err)
	}
	spaces := workspaces.NewService(reg, worktree.New(dataDir))
	root := initGitRepo(t)
	p, own, err := spaces.AddProject(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	commit := func(cfg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, workspaces.ConfigFile), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "."}, {"commit", "-m", "wada.json"}} {
			if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	setup := func(slug string) string {
		t.Helper()
		w, err := spaces.Create(t.Context(), dto.WorkspaceCreateRequest{Project: p.ID, Isolation: dto.IsolationWorktree, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		return newWorkspaceSetup(t.Context(), spaces, w.ID)
	}

	if got := setup("none"); got != "none: the project has no wada.json" {
		t.Fatalf("without wada.json: setup = %q", got)
	}
	commit(`{"services": {"web": {"command": "true"}}}`)
	if got := setup("nosetup"); got != "none: its wada.json has no setup" {
		t.Fatalf("without setup steps: setup = %q", got)
	}
	want := "ran:\nprepared\n"
	if silent {
		commit(`{"setup":"true"}`)
		want = "ran"
	} else {
		commit(`{"setup": "echo prepared"}`)
	}
	if got := setup("untrusted"); !strings.HasPrefix(got, "not run:") {
		t.Fatalf("untrusted: setup = %q", got)
	}
	l, err := spaces.LoadConfig(t.Context(), own.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := spaces.Trust(t.Context(), own.ID, l.Hash); err != nil {
		t.Fatal(err)
	}
	if got := setup("trusted"); got != want {
		t.Fatalf("trusted: setup = %q", got)
	}
}
