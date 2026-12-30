package backend

import (
	"slices"
	"sync"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/host"
	"wada-desktop-go/internal/contract/agent"
)

func TestMergeHistoryCache(t *testing.T) {
	h := new(host.Backend)
	p := &Plugin{host: h}
	const id agent.SessionID = "s1"
	msg := func(name string) []dto.Message {
		return []dto.Message{{ID: name, Role: dto.RoleUser, Text: name}}
	}

	first, rev := p.mergeHistory(h, id, cachedMessages{}, msg("a"), "e1")
	if len(first) != 1 || first[0].ID != "a" || rev != "e1:1" {
		t.Fatalf("first = %+v %q", first, rev)
	}
	if cap(first) != len(first) {
		t.Fatalf("published cap = %d, want %d", cap(first), len(first))
	}

	prev := p.history[0]
	second, rev2 := p.mergeHistory(h, id, prev, msg("b"), "e1")
	if len(second) != 2 || second[1].ID != "b" || rev2 != "e1:2" {
		t.Fatalf("second = %+v %q", second, rev2)
	}
	// Earlier published slices stay stable after the cache grows in place.
	if len(first) != 1 || first[0].ID != "a" || cap(second) != len(second) {
		t.Fatalf("first changed or second not clipped: %+v cap=%d", first, cap(second))
	}
	// Appending to a published slice cannot reach the cache buffer.
	_ = append(first, agent.Message{ID: "bogus"})
	unchanged, rev3 := p.mergeHistory(h, id, p.history[0], nil, "e1")
	if len(unchanged) != 2 || unchanged[1].ID != "b" || rev3 != rev2 {
		t.Fatalf("unchanged = %+v %q", unchanged, rev3)
	}

	// A late result changing the epoch replaces the snapshot.
	replaced, rev4 := p.mergeHistory(h, id, p.history[0], []dto.Message{
		{ID: "a", Role: dto.RoleUser, Text: "a"},
		{ID: "c", Role: dto.RoleUser, Text: "c"},
	}, "e2")
	if len(replaced) != 2 || replaced[1].ID != "c" || rev4 != "e2:2" || len(second) != 2 || second[1].ID != "b" {
		t.Fatalf("replaced = %+v %q old=%+v", replaced, rev4, second)
	}

	// A stale slower refresh neither shrinks nor replaces the newer prefix.
	stale, _ := p.mergeHistory(h, id, prev, msg("b"), "e1")
	if len(stale) != 2 || stale[1].ID != "b" || len(p.history[0].messages) != 2 || p.history[0].epoch != "e2" {
		t.Fatalf("stale = %+v cache=%+v", stale, p.history[0])
	}
}

func TestMergeHistoryConcurrent(t *testing.T) {
	h := new(host.Backend)
	p := &Plugin{host: h}
	const id agent.SessionID = "s1"
	one := []dto.Message{{ID: "a", Role: dto.RoleUser, Text: "a"}}
	base, _ := p.mergeHistory(h, id, cachedMessages{}, one, "e1")
	prev := p.history[0]

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for range 100 {
				if i%2 == 0 {
					out, _ := p.mergeHistory(h, id, prev, []dto.Message{{ID: "b", Role: dto.RoleUser, Text: "b"}}, "e1")
					if len(out) != 2 || out[1].ID != "b" {
						t.Errorf("extend = %+v", out)
						return
					}
				} else {
					out, _ := p.mergeHistory(h, id, prev, []dto.Message{
						{ID: "a", Role: dto.RoleUser, Text: "a"},
						{ID: "c", Role: dto.RoleUser, Text: "c"},
					}, "e2")
					if len(out) != 2 || out[1].ID != "c" {
						t.Errorf("replace = %+v", out)
						return
					}
				}
			}
		}(i)
	}
	wg.Wait()
	if !slices.ContainsFunc(p.history, func(v cachedMessages) bool { return v.id == id }) {
		t.Fatal("cache entry lost")
	}
	if base[0].ID != "a" {
		t.Fatal("base snapshot mutated")
	}
}
