package pig

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"wada-desktop-go/internal/backend/dto"
)

// This is a suggestion index only. Reads, diffs and baselines always inspect
// the filesystem. A short lease covers a typing burst without a watcher per
// directory (expensive on platforms that use kqueue).
const searchLease = time.Second

type fileIndex struct {
	mu    sync.Mutex
	roots []*searchRoot
}

type searchRoot struct {
	path     string
	mu       sync.Mutex
	expires  time.Time
	modified time.Time
	files    []string
	entries  []searchEntry
}

type searchEntry struct {
	dto.FileEntry
	lower string
}

func (idx *fileIndex) root(path string) *searchRoot {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	var root *searchRoot
	if i := slices.IndexFunc(idx.roots, func(r *searchRoot) bool { return r.path == path }); i >= 0 {
		root = idx.roots[i]
		if i == 0 {
			return root
		}
		idx.roots = slices.Delete(idx.roots, i, i+1)
	} else {
		root = &searchRoot{path: path}
		if len(idx.roots) == 4 {
			idx.roots = slices.Delete(idx.roots, 3, 4)
		}
	}
	idx.roots = slices.Insert(idx.roots, 0, root)
	return root
}

func (r *searchRoot) snapshot(ctx context.Context) ([]searchEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(r.path)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if now.Before(r.expires) && info.ModTime().Equal(r.modified) {
		return r.entries, nil
	}
	files, _, err := projectFiles(ctx, r.path)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(files, r.files) {
		entries, err := indexPaths(ctx, files, r.entries)
		if err != nil {
			return nil, err
		}
		r.files, r.entries = files, entries
	}
	r.modified, r.expires = info.ModTime(), now.Add(searchLease)
	return r.entries, nil
}

// Reuse normalized keys for surviving paths, even across renames elsewhere.
// Entries are sorted once so each query can stop at the requested limit.
func indexPaths(ctx context.Context, files []string, previous []searchEntry) ([]searchEntry, error) {
	paths := make(map[string]bool, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		paths[file] = false
		for i := strings.LastIndexByte(file, '/'); i > 0; i = strings.LastIndexByte(file, '/') {
			file = file[:i]
			if _, ok := paths[file]; ok {
				break
			}
			paths[file] = true
		}
	}
	out := make([]searchEntry, 0, len(paths))
	for _, old := range previous {
		if dir, ok := paths[old.Path]; ok && dir == old.IsDir {
			out = append(out, old)
			delete(paths, old.Path)
		}
	}
	for path, dir := range paths {
		out = append(out, searchEntry{dto.FileEntry{Path: path, IsDir: dir}, strings.ToLower(path)})
	}
	slices.SortFunc(out, func(a, b searchEntry) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (idx *fileIndex) find(ctx context.Context, root, query string, limit int) ([]dto.FileEntry, error) {
	entries, err := idx.root(root).snapshot(ctx)
	if err != nil {
		return nil, err
	}
	resolved, err := directory(root)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	out := []dto.FileEntry{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !strings.Contains(entry.lower, query) {
			continue
		}
		if _, err := containedResolved(resolved, entry.Path); err == nil {
			out = append(out, entry.FileEntry)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}
