package host

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorHelpersGuardPathsAndPreserveCRLF(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	name := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(name, []byte("first\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, base, err := editorParent(root, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	data, mode, err := editorRead(dir, base)
	if err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(data)
	if before.Text != "first\n" || before.Revision == "" {
		t.Fatalf("snapshot = %+v", before)
	}
	if _, err := editorSave(ctx, dir, base, data, mode, "second\n"); err != nil {
		t.Fatal(err)
	}
	if disk, err := os.ReadFile(name); err != nil || string(disk) != "second\r\n" {
		t.Fatalf("disk = %q, %v", disk, err)
	}
	if _, err := editorSave(ctx, dir, base, data, mode, "stale"); !errors.Is(err, errEditorConflict) {
		t.Fatalf("stale save = %v", err)
	}
	for _, bad := range []string{"../notes.txt", ".git/config", filepath.Join(root, "notes.txt")} {
		if _, _, err := editorParent(root, bad); err == nil {
			t.Fatalf("editorParent(%q) accepted", bad)
		}
	}
	if err := os.Chmod(name, 0o400); err == nil {
		defer os.Chmod(name, 0o600)
		current, currentMode, err := editorRead(dir, base)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := editorSave(ctx, dir, base, current, currentMode, "read-only\n"); err == nil {
			t.Fatal("saved a read-only file")
		}
	}
}
