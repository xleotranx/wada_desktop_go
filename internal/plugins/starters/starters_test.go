package starters

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wada-desktop-go/internal/contract/chat"
	chatplugin "wada-desktop-go/internal/plugins/chat"
	"wada-desktop-go/internal/plugintest"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/contract/shell"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
)

func start(t *testing.T, extra ...kernel.Factory) (*kerneltest.Harness, *Plugin, *plugintest.Chat) {
	t.Helper()
	ctl := &plugintest.Chat{}
	var p *Plugin
	h := kerneltest.New(t, append([]kernel.Factory{
		ctl.New, kerneltest.Keep(&p, func() *Plugin { return &Plugin{} }),
	}, extra...)...)
	h.Flush()
	return h, p, ctl
}

func write(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAProjectOffersCodeStarters(t *testing.T) {
	h, p, ctl := start(t)
	dir := t.TempDir()
	write(t, dir, "main.go", "go.mod", "notes.md")
	ctl.NewChat(dir)
	h.Flush()
	tt := ui.NewTester(p.view, 700, 500)
	tt.Frame()
	for _, want := range []string{"Explain this project", "Review changes", "Find a bug"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}
	for _, clutter := range []string{"main.go", "go.mod", "What it does"} {
		if tt.HasText(clutter) {
			t.Fatalf("unexpected inline text %q: %q", clutter, tt.Texts())
		}
	}
	if err := tt.Click("Explain this project"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ctl.Draft, "Give me a tour") {
		t.Fatalf("draft %q", ctl.Draft)
	}
}

func TestACodeStarterFillsTheComposer(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "main.go")
	h := kerneltest.New(t, plugintest.NewAgent().New, (&kittest.Host{}).New, chatplugin.New, New)
	ctl, ok := kernel.Use(h, chat.ControllerKey)
	if !ok {
		t.Fatal("chat controller is unavailable")
	}
	ctl.NewChat(dir)
	h.Flush()
	page := kernel.Items(h, shell.Pages)[0]
	tt := ui.NewTester(page.Value.Render, 900, 700)
	tt.Frame()
	if err := tt.Click("Explain this project"); err != nil {
		t.Fatalf("%v in %q", err, tt.Texts())
	}
	h.Flush()
	if !strings.HasPrefix(ctl.DraftText(), "Give me a tour") {
		t.Fatalf("draft %q", ctl.DraftText())
	}
}

func TestAnEmptyFolderOffersScaffoldAndExplore(t *testing.T) {
	h, p, ctl := start(t)
	ctl.NewChat(t.TempDir())
	h.Flush()
	tt := ui.NewTester(p.view, 700, 500)
	tt.Frame()
	if !tt.HasText("Scaffold a project") || !tt.HasText("Explore this folder") {
		t.Fatalf("starters %q", tt.Texts())
	}
}

func TestNoFolderOffersNothing(t *testing.T) {
	_, p, ctl := start(t)
	ctl.NewChat("")
	tt := ui.NewTester(p.view, 700, 500)
	tt.Frame()
	if len(tt.Texts()) != 0 {
		t.Fatalf("starters without a folder: %q", tt.Texts())
	}
}

func TestNonCodeFilesOfferExploreStarters(t *testing.T) {
	h, p, ctl := start(t)
	dir := t.TempDir()
	write(t, dir, "notes.txt")
	ctl.NewChat(dir)
	h.Flush()
	tt := ui.NewTester(p.view, 700, 500)
	tt.Frame()
	if !tt.HasText("Explore this folder") || !tt.HasText("Review changes") {
		t.Fatalf("starters %q", tt.Texts())
	}
}

func TestChangingTheFolderChangesTheStarters(t *testing.T) {
	h, p, ctl := start(t)
	empty := t.TempDir()
	code := t.TempDir()
	write(t, code, "main.go")
	ctl.NewChat(empty)
	h.Flush()
	tt := ui.NewTester(p.view, 700, 500)
	tt.Frame()
	if !tt.HasText("Scaffold a project") {
		t.Fatalf("empty: %q", tt.Texts())
	}
	ctl.SetDirectory(code)
	h.Flush()
	tt.Frame()
	if !tt.HasText("Explain this project") || tt.HasText("Scaffold a project") {
		t.Fatalf("code: %q", tt.Texts())
	}
}

func TestARemoteHostsFolderIsNotReadHere(t *testing.T) {
	for _, file := range []string{"main.go", "README.md", "package.json"} {
		t.Run(fmt.Sprint(file), func(t *testing.T) {
			fake := plugintest.NewAgent()
			fake.State.RemoteHost = "devbox"
			h, p, ctl := start(t, fake.New)
			dir := t.TempDir() // exists here too, as the same path can on two machines
			write(t, dir, file)
			ctl.NewChat(dir)
			h.Flush()
			tt := ui.NewTester(p.view, 700, 500)
			tt.Frame()
			if len(tt.Texts()) != 0 {
				t.Fatalf("starters for a remote folder: %q", tt.Texts())
			}
		})
	}
}
