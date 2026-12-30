package profiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedProfiles(b *testing.B) (string, string) {
	b.Helper()
	dataDir := b.TempDir()
	dir := b.TempDir()
	var user []string
	for i := 0; i < 40; i++ {
		user = append(user, fmt.Sprintf("%q: {\"description\": \"Profile %d\", \"mode\": \"ask\", \"instructions\": \"Do the thing %d\"}", fmt.Sprintf("user-%02d", i), i, i))
	}
	if err := os.WriteFile(filepath.Join(dataDir, UserFile), []byte("{"+strings.Join(user, ",")+"}"), 0o600); err != nil {
		b.Fatal(err)
	}
	var proj []string
	for i := 0; i < 10; i++ {
		proj = append(proj, fmt.Sprintf("%q: {\"description\": \"Project %d\", \"mode\": \"full\", \"instructions\": \"Project instructions %d\"}", fmt.Sprintf("proj-%02d", i), i, i))
	}
	if err := os.WriteFile(filepath.Join(dir, projectFile), []byte("{\"agents\": {"+strings.Join(proj, ",")+"}}"), 0o600); err != nil {
		b.Fatal(err)
	}
	return dataDir, dir
}

func BenchmarkLoad(b *testing.B) {
	dataDir, dir := seedProfiles(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Load(dataDir, dir); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFind(b *testing.B) {
	dataDir, dir := seedProfiles(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Find(dataDir, dir, "proj-05"); err != nil {
			b.Fatal(err)
		}
	}
}
