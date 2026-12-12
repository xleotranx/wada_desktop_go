package workspace

import (
	"fmt"
	"testing"
	"wada-desktop-go/internal/contract/agent"
)

func BenchmarkWorkspaceAt(b *testing.B) {
	p := Plugin{projects: []agent.Project{{ID: "p"}}}
	for i := range 2500 {
		dir := fmt.Sprintf("/project/%04d", i)
		p.workspaces = append(p.workspaces, agent.Workspace{ID: agent.WorkspaceID(dir), Directory: dir, Project: "p"})
	}
	p.order()
	for b.Loop() {
		if _, ok := p.At("/project/2499"); !ok {
			b.Fatal("missing workspace")
		}
	}
}

func FuzzWorkspaceIndex(f *testing.F) {
	f.Add([]byte{1, 2, 3, 9, 17, 33, 2})
	f.Fuzz(func(t *testing.T, ops []byte) {
		var p Plugin
		for _, op := range ops[:min(len(ops), 80)] {
			id := agent.ProjectID(fmt.Sprintf("p%d", op%4))
			dir := fmt.Sprintf("/w/%d", op%8)
			pr := agent.Project{ID: id, Name: string(id), Archived: int64(op & 16)}
			w := agent.Workspace{ID: agent.WorkspaceID(dir), Directory: dir, Project: id, Archived: int64(op & 8)}
			p.apply(agent.WorkspaceUpdate{Project: &pr, Workspace: &w})
			p.order()
			for i := range 8 {
				path := fmt.Sprintf("/w/%d", i)
				var want agent.Workspace
				for _, entry := range p.workspaces {
					if entry.Directory == path {
						want = entry
						break
					}
				}
				got, ok := p.At(path + "/.")
				if ok != (want.ID != "") || got.ID != want.ID {
					t.Fatalf("stale index %q", path)
				}
				if ok {
					project, found := p.Project(got.Project)
					if !found || project.ID != got.Project || project.Archived != 0 {
						t.Fatal("inactive project")
					}
				}
			}
		}
	})
}
