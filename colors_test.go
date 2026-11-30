package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xleotranx/wada-kit/kittest"
)

// TestColorsStayInThePalette keeps every color of the app's panes in
// native.PaletteFor.
func TestColorsStayInThePalette(t *testing.T) {
	kittest.ColorsStayInThePalette(t, ".")
}

// TestPluginsSpawnTheirGoroutines keeps the app's plugins to goroutines the
// kernel runs, so a panic fails the plugin instead of ending the app.
func TestPluginsSpawnTheirGoroutines(t *testing.T) {
	kittest.PluginsSpawnTheirGoroutines(t, "internal/plugins")
}

// TestNoTextInDangerText keeps problems readable: DangerText is the label of
// a filled Danger background, the dark theme's background color itself, and
// Wada fills none, so its problems are drawn in Danger.
func TestNoTextInDangerText(t *testing.T) {
	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(src), ".DangerText") {
			t.Errorf("%s uses DangerText; draw a problem in Danger", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
