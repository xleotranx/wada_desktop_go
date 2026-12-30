package host

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wada-desktop-go/internal/backend/workspaces"
)

func TestProjectFoldersSuggestsDirectories(t *testing.T) {
	h := &Backend{}
	root := t.TempDir()
	for _, name := range []string{"demo-b", ".local", "demo-a"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "demo-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		prefix string
		want   []string
	}{
		{filepath.Join(root, "demo"), []string{filepath.Join(root, "demo-a"), filepath.Join(root, "demo-b")}},
		{root + string(os.PathSeparator), []string{filepath.Join(root, "demo-a"), filepath.Join(root, "demo-b")}},
		{filepath.Join(root, ".l"), []string{filepath.Join(root, ".local")}},
		{filepath.Join(root, "absent") + string(os.PathSeparator), nil},
		{filepath.Join(root, "demo-file") + string(os.PathSeparator), nil},
	} {
		got, err := h.ProjectFolders(t.Context(), tc.prefix)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("folders for %q = %v, %v; want %v", tc.prefix, got, err, tc.want)
		}
	}
	if _, err := h.ProjectFolders(t.Context(), "relative"); err == nil {
		t.Fatal("relative prefix was accepted")
	}
}

func TestWorkspaceErrWrapsKind(t *testing.T) {
	for _, err := range []error{
		&workspaces.PendingError{Files: 2},
		&workspaces.TeardownError{Err: errors.New("boom")},
	} {
		if got := workspaceErr(err); !errors.Is(got, ErrWorkUnsaved) {
			t.Fatalf("workspaceErr(%T) = %v, want ErrWorkUnsaved", err, got)
		}
	}
	if got := workspaceErr(workspaces.ErrUntrusted); !errors.Is(got, ErrUntrusted) {
		t.Fatalf("workspaceErr(untrusted) = %v, want ErrUntrusted", got)
	}
}
