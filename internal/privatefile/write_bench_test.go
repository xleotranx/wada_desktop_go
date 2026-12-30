package privatefile

import (
	"path/filepath"
	"testing"
)

func BenchmarkWrite(b *testing.B) {
	path := filepath.Join(b.TempDir(), "state")
	data := []byte(`{"token":"0123456789abcdef","endpoint":"/tmp/worker.sock"}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := Write(path, data); err != nil {
			b.Fatal(err)
		}
	}
}
