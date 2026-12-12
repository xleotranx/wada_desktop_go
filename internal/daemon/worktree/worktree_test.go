package worktree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	gitpatch "wada-desktop-go/internal/daemon/patch"
	"wada-desktop-go/internal/protocol"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "wada@example.com")
	runGit(t, dir, "config", "user.name", "Wada Test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "main.go")
	runGit(t, dir, "commit", "-m", "init")
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestWorktreeIsolationIncludeDiffListAndRemove(t *testing.T) {
	for _, ref := range []string{"--detach", "-b", "--force"} {
		t.Run(fmt.Sprint(ref), func(t *testing.T) { checkWorktreeIsolationIncludeDiffListAndRemove(t, ref) })
	}
}

func checkWorktreeIsolationIncludeDiffListAndRemove(t *testing.T, ref string) {
	repo := initTestRepo(t)
	outside := t.TempDir()
	secretOutside := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretOutside, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Gitignored local env + .worktreeinclude with an invalid escape rule that must be ignored.
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env.local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env.local"), []byte("LOCAL=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktreeinclude"), []byte("# comment\n.env.local\n../escape\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".gitignore", ".worktreeinclude")
	runGit(t, repo, "commit", "-m", "add include")

	mgr := New(t.TempDir())
	wtA, err := mgr.Add(t.Context(), repo, AddOptions{Slug: "feature-a"})
	if err != nil {
		t.Fatal(err)
	}
	wtB, err := mgr.Add(t.Context(), repo, AddOptions{Slug: "feature-b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Add(t.Context(), repo, AddOptions{Slug: "feature-c", From: ref}); err == nil {
		t.Fatal("a base ref that reads as an option was accepted")
	}

	if envBytes, err := os.ReadFile(filepath.Join(wtA.Path, ".env.local")); err != nil || string(envBytes) != "LOCAL=1\n" {
		t.Fatalf("expected .env.local copied into worktree A, got %q err=%v", string(envBytes), err)
	}

	if err := os.WriteFile(filepath.Join(wtA.Path, "main.go"), []byte("package main\n\nfunc main() { println(\"A\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtB.Path, "b_only.txt"), []byte("hello B\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	diffA, err := mgr.Diff(t.Context(), wtA.Path)
	if err != nil || len(diffA) != 1 || diffA[0].Path != "main.go" || diffA[0].Status != protocol.FileModified {
		t.Fatalf("diffA = %+v, err=%v", diffA, err)
	}
	diffB, err := mgr.Diff(t.Context(), wtB.Path)
	if err != nil || len(diffB) != 1 || diffB[0].Path != "b_only.txt" || diffB[0].Status != protocol.FileAdded || !strings.Contains(diffB[0].Patch, "+hello B") {
		t.Fatalf("diffB = %+v, err=%v", diffB, err)
	}

	list, err := mgr.List(t.Context(), repo)
	if err != nil || len(list) != 3 {
		t.Fatalf("expected 3 worktrees, got %+v, err=%v", list, err)
	}

	if err := mgr.Remove(t.Context(), repo, repo, true); err == nil {
		t.Fatal("expected main checkout removal to be refused")
	}
	if err := mgr.Remove(t.Context(), repo, wtA.Path, true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Remove(t.Context(), repo, wtB.Path, true); err != nil {
		t.Fatal(err)
	}
	listAfter, err := mgr.List(t.Context(), repo)
	if err != nil || len(listAfter) != 1 {
		t.Fatalf("expected only main worktree after removals, got %+v, err=%v", listAfter, err)
	}
}

func TestBranchPrefixAppliesToNewBranchesAndPullRequestCopies(t *testing.T) {
	root := initTestRepo(t)
	upstream := initTestRepo(t)
	runGit(t, upstream, "update-ref", "refs/pull/42/head", "HEAD")
	runGit(t, root, "remote", "add", "origin", upstream)
	runGit(t, root, "branch", "existing")
	manager, err := NewAt(t.Context(), t.TempDir(), "team/agents")
	if err != nil {
		t.Fatal(err)
	}
	normal, err := manager.Add(t.Context(), root, AddOptions{Slug: "parser"})
	if err != nil || !strings.HasPrefix(normal.Branch, "team/agents/parser-") {
		t.Fatalf("new branch = %q, %v", normal.Branch, err)
	}
	pr, err := manager.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutPR, PR: 42})
	if err != nil || pr.Branch != "team/agents/pr-42" {
		t.Fatalf("PR branch = %q, %v", pr.Branch, err)
	}
	another, err := manager.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutPR, PR: 42})
	if err != nil || !strings.HasPrefix(another.Branch, "team/agents/pr-42-") || !manager.BranchExists(t.Context(), root, pr.Branch) {
		t.Fatalf("second PR copy = %q, %v", another.Branch, err)
	}
	existing, err := manager.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutBranch, From: "existing"})
	if err != nil || existing.Branch != "existing" {
		t.Fatalf("existing branch = %q, %v", existing.Branch, err)
	}
}

func TestRejectsInvalidBranchPrefixes(t *testing.T) {
	for _, prefix := range []string{"-team", "/team", "team//", "team..work", "with space"} {
		if _, err := NewAt(t.Context(), t.TempDir(), prefix); err == nil {
			t.Errorf("accepted invalid prefix %q", prefix)
		}
	}
}

func TestWorktreesCannotBePlacedInsideTheSourceRepository(t *testing.T) {
	repo := initTestRepo(t)
	nested := filepath.Join(repo, "checkouts")
	manager, err := NewAt(t.Context(), nested, DefaultBranchPrefix)
	if err != nil {
		t.Fatal(err)
	}
	_, err = manager.Add(t.Context(), repo, AddOptions{Slug: "feature"})
	if err == nil || !strings.Contains(err.Error(), "inside source repository") {
		t.Fatalf("created a nested worktree or returned an unexpected error: %v", err)
	}
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("created the rejected directory: %v", err)
	}
}

func TestDiffListsFilesInsideNewDirectories(t *testing.T) {
	for _, sub := range []string{"internal", "pkg/deep tree", "a/b/c/d", "modules/日本語"} {
		t.Run(sub, func(t *testing.T) {
			repo := initTestRepo(t)
			pkg := filepath.Join(repo, sub, "newpkg")
			if err := os.MkdirAll(pkg, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{"a.go": "package newpkg\n", "b.go": "package newpkg\n\nvar B = 1\n"} {
				if err := os.WriteFile(filepath.Join(pkg, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			changes, err := New(t.TempDir()).Diff(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]protocol.FileChange{}
			for _, ch := range changes {
				got[ch.Path] = ch
			}
			if len(got) != 2 {
				t.Fatalf("changes = %+v, want the two new files", changes)
			}
			for _, path := range []string{sub + "/newpkg/a.go", sub + "/newpkg/b.go"} {
				ch, ok := got[path]
				if !ok || ch.Status != protocol.FileAdded || ch.Added == 0 || !strings.Contains(ch.Patch, "+package newpkg") {
					t.Fatalf("%s = %+v (present %v)", path, ch, ok)
				}
			}
		})
	}
}

func TestWorktreeIncludeLeavesTrackedFilesToTheCheckout(t *testing.T) {
	for _, directory := range []string{"config", "local config", "settings/sub"} {
		t.Run(fmt.Sprint(directory), func(t *testing.T) { checkWorktreeIncludeLeavesTrackedFilesToTheCheckout(t, directory) })
	}
}

func checkWorktreeIncludeLeavesTrackedFilesToTheCheckout(t *testing.T, directory string) {
	repo := initTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, directory), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(directory+"/app.yaml", "version: main\n")
	write(".gitignore", directory+"/local.env\n")
	write(".worktreeinclude", directory+"/\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", directory)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	write(directory+"/app.yaml", "version: feature\n")
	runGit(t, repo, "commit", "-q", "-am", "feature config")
	runGit(t, repo, "checkout", "-q", "-")
	write(directory+"/local.env", "SECRET=1\n")

	mgr := New(t.TempDir())
	wt, err := mgr.Add(t.Context(), repo, AddOptions{Mode: protocol.StartCheckoutBranch, From: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(wt.Path, directory, "app.yaml")); err != nil || string(got) != "version: feature\n" {
		t.Fatalf("tracked app.yaml = %q, %v; want the branch's version", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(wt.Path, directory, "local.env")); err != nil || string(got) != "SECRET=1\n" {
		t.Fatalf("ignored local.env = %q, %v; want it copied", got, err)
	}
}

func TestCheckoutTracksABranchOfAnyRemote(t *testing.T) {
	for _, remote := range []string{"upstream", "mirror", "team-2"} {
		t.Run(fmt.Sprint(remote), func(t *testing.T) { checkCheckoutTracksABranchOfAnyRemote(t, remote) })
	}
}

func checkCheckoutTracksABranchOfAnyRemote(t *testing.T, remote string) {
	root := initTestRepo(t)
	upstream := initTestRepo(t)
	runGit(t, upstream, "branch", "feature")
	runGit(t, upstream, "branch", "main-line")
	runGit(t, root, "remote", "add", "origin", upstream)
	runGit(t, root, "remote", "add", remote, upstream)
	runGit(t, root, "fetch", "--quiet", remote)
	runGit(t, root, "branch", "main-line") // a local branch already has the name
	mgr := New(t.TempDir())

	got, err := mgr.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutBranch, From: remote + "/feature"})
	if err != nil || got.Branch != "feature" {
		t.Fatalf("upstream/feature = %q, %v", got.Branch, err)
	}
	out, err := gitOut(t.Context(), got.Path, "rev-parse", "--abbrev-ref", "feature@{upstream}")
	if err != nil || strings.TrimSpace(out) != remote+"/feature" {
		t.Fatalf("feature tracks %q, %v", out, err)
	}
	taken, err := mgr.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutBranch, From: remote + "/main-line"})
	if err != nil || taken.Branch != remote+"-main-line" {
		t.Fatalf("upstream/main-line = %q, %v", taken.Branch, err)
	}
	// origin's main-line reuses the local branch of that name.
	fromOrigin, err := mgr.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutBranch, From: "origin/main-line"})
	if err != nil || fromOrigin.Branch != "main-line" {
		t.Fatalf("origin/main-line = %q, %v", fromOrigin.Branch, err)
	}
}

func TestPatchCountsTreatHunkLinesAsContent(t *testing.T) {
	patch := "diff --git a/q.sql b/q.sql\n--- a/q.sql\n+++ b/q.sql\n@@ -1,3 +1,2 @@\n--- old comment\n -- kept\n+++ counter\n" +
		"diff --git a/r.sql b/r.sql\n--- a/r.sql\n+++ b/r.sql\n@@ -1 +1 @@\n-x\n+y\n"
	if added, removed := gitpatch.CountLines(patch); added != 2 || removed != 2 {
		t.Fatalf("counts = +%d -%d, want +2 -2", added, removed)
	}
}

func TestDiscardDeletesOnlyTheBranchAddCreated(t *testing.T) {
	for _, branch := range []string{"existing", "team/feature"} {
		t.Run(fmt.Sprint(branch), func(t *testing.T) { checkDiscardDeletesOnlyTheBranchAddCreated(t, branch) })
	}
}

func checkDiscardDeletesOnlyTheBranchAddCreated(t *testing.T, branch string) {
	root := initTestRepo(t)
	runGit(t, root, "branch", branch)
	mgr := New(t.TempDir())

	fresh, err := mgr.Add(t.Context(), root, AddOptions{Slug: "scratch"})
	if err != nil || !fresh.NewBranch {
		t.Fatalf("branch-off = %+v, %v", fresh, err)
	}
	if err := mgr.Discard(t.Context(), root, fresh); err != nil {
		t.Fatal(err)
	}
	if mgr.BranchExists(t.Context(), root, fresh.Branch) {
		t.Fatalf("branch %s outlived its discarded worktree", fresh.Branch)
	}
	if _, err := os.Stat(fresh.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree still at %s: %v", fresh.Path, err)
	}

	kept, err := mgr.Add(t.Context(), root, AddOptions{Mode: protocol.StartCheckoutBranch, From: branch})
	if err != nil || kept.NewBranch {
		t.Fatalf("checkout of existing = %+v, %v", kept, err)
	}
	if err := mgr.Discard(t.Context(), root, kept); err != nil {
		t.Fatal(err)
	}
	if !mgr.BranchExists(t.Context(), root, branch) {
		t.Fatal("discarding a checkout deleted the branch it checked out")
	}
}

func TestIncludeRejectsSymlinkedDestinationParent(t *testing.T) {
	for _, folder := range []string{"config", "my config", "đường"} {
		t.Run(fmt.Sprint(folder), func(t *testing.T) { checkIncludeRejectsSymlinkedDestinationParent(t, folder) })
	}
}

func checkIncludeRejectsSymlinkedDestinationParent(t *testing.T, folder string) {
	source, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	dest, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	outside := t.TempDir()
	if err := source.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := source.WriteFile(folder+"/settings", []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dest.Name(), folder)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := copyIncludedFile(source, dest, folder+"/settings"); err == nil {
		t.Fatal("include accepted a symlinked parent")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside directory changed: %v %v", entries, err)
	}
}

func BenchmarkUntrackedBinary(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "artifact")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		b.Fatal(err)
	}
	if err := os.Truncate(path, 32<<20); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if patch, _ := untrackedPatch(dir, "artifact"); patch != "Binary file artifact added" {
			b.Fatal(patch)
		}
	}
}

func TestUntrackedPreviewBounds(t *testing.T) {
	dir := t.TempDir()
	for _, size := range []int{0, 1, 8191, 8192, 8193, maxPatchBytes - 1, maxPatchBytes, maxPatchBytes + 1} {
		for _, binary := range []bool{false, true} {
			data := strings.Repeat("x", size)
			if binary {
				data += "\x00"
			}
			if err := os.WriteFile(filepath.Join(dir, "log"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			patch, count := untrackedPatch(dir, "log")
			if binary && size < maxPatchBytes {
				if count != 0 || patch != "Binary file log added" {
					t.Fatalf("binary at %d", size)
				}
				continue
			}
			if (count == 1) != (size > 0) || strings.HasSuffix(patch, "... [truncated]\n") != (len(data) > maxPatchBytes) || strings.Count(patch, "x") != min(size, maxPatchBytes) {
				t.Fatalf("size %d binary %v", size, binary)
			}
		}
	}
}
