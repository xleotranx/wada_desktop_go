package workspaces

import (
	"fmt"
	"path/filepath"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
)

func seedRegistry(b *testing.B, n int) (*Registry, string) {
	b.Helper()
	dir := b.TempDir()
	st, err := store.Open(b.Context(), dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	// Create the inbox first so Open does no write during the benchmark.
	if _, err := Open(b.Context(), st, Options{Inbox: filepath.Join(dir, "workspaces", "inbox")}); err != nil {
		b.Fatal(err)
	}
	var projects []store.ProjectRow
	var workspaces []store.WorkspaceRow
	last := ""
	for i := 0; i < n; i++ {
		pid := fmt.Sprintf("prj_%05d", i)
		wid := fmt.Sprintf("wks_%05d", i)
		root := filepath.Join("/tmp/projects", fmt.Sprintf("p%d", i))
		projects = append(projects, store.ProjectRow{ID: pid, Root: root, Created: int64(i + 1)})
		workspaces = append(workspaces, store.WorkspaceRow{ID: wid, Project: pid, Isolation: dto.IsolationProject, Dir: root, Created: int64(i + 1)})
		last = root
	}
	if err := st.PutProject(b.Context(), projects, workspaces); err != nil {
		b.Fatal(err)
	}
	reg, err := Open(b.Context(), st, Options{Inbox: filepath.Join(dir, "workspaces", "inbox")})
	if err != nil {
		b.Fatal(err)
	}
	return reg, last
}

func BenchmarkRegistryOpen2500(b *testing.B) {
	dir := b.TempDir()
	st, err := store.Open(b.Context(), dir)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	if _, err := Open(b.Context(), st, Options{Inbox: filepath.Join(dir, "workspaces", "inbox")}); err != nil {
		b.Fatal(err)
	}
	var projects []store.ProjectRow
	var workspaces []store.WorkspaceRow
	for i := 0; i < 2500; i++ {
		pid := fmt.Sprintf("prj_%05d", i)
		root := filepath.Join("/tmp/projects", fmt.Sprintf("p%d", i))
		projects = append(projects, store.ProjectRow{ID: pid, Root: root, Created: int64(i + 1)})
		workspaces = append(workspaces, store.WorkspaceRow{ID: fmt.Sprintf("wks_%05d", i), Project: pid, Isolation: dto.IsolationProject, Dir: root, Created: int64(i + 1)})
	}
	if err := st.PutProject(b.Context(), projects, workspaces); err != nil {
		b.Fatal(err)
	}
	inbox := filepath.Join(dir, "workspaces", "inbox")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Open(b.Context(), st, Options{Inbox: inbox}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRegistryAt2500(b *testing.B) {
	reg, last := seedRegistry(b, 2500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := reg.At(last); !ok {
			b.Fatal("not found")
		}
	}
}

func BenchmarkRegistryAdopt2500(b *testing.B) {
	reg, last := seedRegistry(b, 2500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := reg.Adopt(b.Context(), last); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRegistryProjects2500(b *testing.B) {
	reg, _ := seedRegistry(b, 2500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = reg.Projects(false)
	}
}
