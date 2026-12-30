package host

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
)

func seedHost(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	st, err := store.Open(b.Context(), dir)
	if err != nil {
		b.Fatal(err)
	}
	var projects []store.ProjectRow
	var workspaces []store.WorkspaceRow
	for i := 0; i < 12; i++ {
		pid := fmt.Sprintf("prj_%05d", i)
		root := filepath.Join("/tmp/projects", fmt.Sprintf("p%d", i))
		projects = append(projects, store.ProjectRow{ID: pid, Root: root, Created: int64(i + 1)})
		for j := 0; j < 4; j++ {
			workspaces = append(workspaces, store.WorkspaceRow{
				ID: fmt.Sprintf("wks_%05d_%d", i, j), Project: pid, Isolation: dto.IsolationWorktree,
				Dir: filepath.Join(root, fmt.Sprintf("wt%d", j)), WorktreeRoot: filepath.Join(root, fmt.Sprintf("wt%d", j)),
				Created: int64(i*10 + j + 1),
			})
		}
	}
	if err := st.PutProject(b.Context(), projects, workspaces); err != nil {
		b.Fatal(err)
	}
	if err := st.Close(); err != nil {
		b.Fatal(err)
	}
	return dir
}

func BenchmarkHostOpen(b *testing.B) {
	dir := os.Getenv("WADA_PERF_DATA")
	if dir == "" {
		dir = seedHost(b)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h, err := Open(b.Context(), Options{DataDir: dir})
		if err != nil {
			b.Fatal(err)
		}
		if err := h.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
