package workspaces

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/daemon/worktree"
	"wada-desktop-go/internal/protocol"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// repo makes a repository on main with app/main.go and a branch "feature".
func repo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-b", "main")
	git(t, dir, "config", "user.email", "wada@example.com")
	git(t, dir, "config", "user.name", "Wada Test")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "init")
	git(t, dir, "branch", "feature")
	return dir
}

func service(t *testing.T) *Service {
	t.Helper()
	data := t.TempDir()
	return NewService(open(t, data, nil), worktree.New(data))
}

func TestWorktreeWorkspacesOfASubproject(t *testing.T) {
	for _, filename := range []string{"new.go", "some file.go", "đổi.go"} {
		t.Run(fmt.Sprint(filename), func(t *testing.T) { checkWorktreeWorkspacesOfASubproject(t, filename) })
	}
}

func checkWorktreeWorkspacesOfASubproject(t *testing.T, filename string) {
	s, root := service(t), repo(t)
	p, _, err := s.AddProject(t.Context(), filepath.Join(root, "app"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationWorktree, Slug: "fix"})
	if err != nil {
		t.Fatal(err)
	}
	if w.Directory != filepath.Join(w.WorktreeRoot, "app") || !w.Owned || w.BaseRef != "main" || w.Branch == "" {
		t.Fatalf("workspace %+v", w)
	}
	if _, err := os.Stat(filepath.Join(w.Directory, "main.go")); err != nil {
		t.Fatal(err)
	}
	// Uncommitted files are work archiving would lose; a commit stays on the
	// branch, so the workspace archives and restores with it.
	if err := os.WriteFile(filepath.Join(w.Directory, filename), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changes, err := s.Changes(t.Context(), w.ID)
	if err != nil || len(changes) != 1 || changes[0].Path != filename {
		t.Fatalf("changes %+v %v", changes, err)
	}
	var pending *PendingError
	if err := s.Archive(t.Context(), w.ID, false); !errors.As(err, &pending) || pending.Files != 1 {
		t.Fatalf("archive = %v, want one uncommitted file", err)
	}
	git(t, w.Directory, "add", ".")
	git(t, w.Directory, "commit", "-m", "work")
	if err := s.Archive(t.Context(), w.ID, false); err != nil {
		t.Fatalf("archiving a committed workspace = %v", err)
	}
	if _, err := os.Stat(w.WorktreeRoot); !os.IsNotExist(err) {
		t.Fatal("the worktree was not removed")
	}
	back, err := s.Restore(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(back.Directory, filename)); err != nil {
		t.Fatalf("the restored worktree lost its branch's commit: %v", err)
	}
}

func TestArchiveAndRestoreKeepTheOriginalWorktreeLocation(t *testing.T) {
	root := repo(t)
	data := t.TempDir()
	storage := filepath.Join(t.TempDir(), "Wada checkouts ü")
	reg := open(t, data, nil)
	manager, err := worktree.NewAt(t.Context(), storage, worktree.DefaultBranchPrefix)
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(reg, manager)
	p, _, err := s.AddProject(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{
		Project: p.ID, Isolation: protocol.IsolationWorktree, Slug: "outside",
	})
	if err != nil {
		t.Fatal(err)
	}
	storage, err = filepath.EvalSymlinks(storage)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Dir(filepath.Dir(w.WorktreeRoot)); got != storage {
		t.Fatalf("worktree root %q, want a checkout under %q", w.WorktreeRoot, storage)
	}

	// Changing the storage directory affects creation, not existing
	// workspace paths or ownership.
	s = NewService(reg, worktree.New(data))
	if err := s.Archive(t.Context(), w.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.WorktreeRoot); !os.IsNotExist(err) {
		t.Fatalf("archive left %q on disk: %v", w.WorktreeRoot, err)
	}
	restored, err := s.Restore(t.Context(), w.ID)
	if err != nil || restored.WorktreeRoot != w.WorktreeRoot {
		t.Fatalf("restore = %+v, %v; want original path %q", restored, err, w.WorktreeRoot)
	}
}

func TestCheckoutBranchAndExistingWorktrees(t *testing.T) {
	s, root := service(t), repo(t)
	p, _, err := s.AddProject(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationWorktree,
		Mode: protocol.StartCheckoutBranch, From: "feature"})
	if err != nil || w.Branch != "feature" {
		t.Fatalf("checkout = %+v %v", w, err)
	}
	if _, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationWorktree,
		Mode: protocol.StartCheckoutBranch, From: "feature"}); err == nil {
		t.Fatal("checked out a branch a worktree already has")
	}
	// A worktree made outside wadad becomes a workspace it doesn't own.
	outside := filepath.Join(t.TempDir(), "mine")
	git(t, root, "worktree", "add", "-b", "mine", outside)
	e, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationExisting, Path: outside})
	if err != nil || e.Owned || e.Branch != "mine" {
		t.Fatalf("existing = %+v %v", e, err)
	}
	if _, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationExisting, Path: outside}); err == nil {
		t.Fatal("two workspaces share a directory")
	}
	if err := s.Archive(t.Context(), e.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("archiving removed a worktree wadad didn't make")
	}
	if _, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationExisting, Path: t.TempDir()}); err == nil {
		t.Fatal("a folder that is no worktree became a workspace")
	}
	project, _ := s.Active(root)
	if err := s.Archive(t.Context(), project.ID, false); err == nil {
		t.Fatal("archived a project's own directory")
	}
	refs, err := s.Refs(t.Context(), p.ID)
	if err != nil || refs.Default != "main" || len(refs.Branches) < 3 || len(refs.Worktrees) != 3 {
		t.Fatalf("refs %+v %v", refs, err)
	}
}

type unavailableWorkspaceStore struct{ Store }

func (unavailableWorkspaceStore) PutProject(context.Context, []store.ProjectRow, []store.WorkspaceRow) error {
	return errors.New("store offline")
}

func TestArchiveAndRestoreFailureBoundaries(t *testing.T) {
	for _, n := range []int{1, 3} {
		s, root := service(t), repo(t)
		p, _, err := s.AddProject(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.Create(t.Context(), protocol.WorkspaceCreateRequest{Project: p.ID, Isolation: protocol.IsolationWorktree, Slug: "fix"})
		if err != nil {
			t.Fatal(err)
		}
		s.SetStopWork(func(context.Context, protocol.WorkspaceInfo) error {
			for i := range n {
				if err := os.WriteFile(filepath.Join(w.Directory, fmt.Sprint(i)), []byte("unsaved"), 0600); err != nil {
					return err
				}
			}
			return nil
		})
		var pending *PendingError
		if err := s.Archive(t.Context(), w.ID, false); !errors.As(err, &pending) || !pending.Stopped || pending.Files != n || !strings.Contains(err.Error(), "already stopped") {
			t.Fatalf("archive after stopping: %v", err)
		}
		s.SetStopWork(nil)
		if err := s.Archive(t.Context(), w.ID, true); err != nil {
			t.Fatal(err)
		}
		original := s.st
		s.st = unavailableWorkspaceStore{original}
		if _, err := s.Restore(t.Context(), w.ID); err == nil || !strings.Contains(err.Error(), "store offline") {
			t.Fatalf("restore: %v", err)
		}
		if _, err := os.Stat(w.WorktreeRoot); !os.IsNotExist(err) {
			t.Fatalf("left a worktree: %v", err)
		}
		s.st = original
		if _, err := s.Restore(t.Context(), w.ID); err != nil {
			t.Fatalf("retry restore: %v", err)
		}
	}
}
