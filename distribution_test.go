package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestDistributionWorkflows(t *testing.T) {
	pinned := regexp.MustCompile(`^[^@]+@[0-9a-f]{40}$`)
	uses := regexp.MustCompile(`(?m)^\s*-?\s*uses:\s*(\S+)`)
	for _, name := range []string{"check", "release"} {
		data, err := os.ReadFile(".github/workflows/" + name + ".yml")
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, "permissions:\n  contents: read") {
			t.Errorf("%s default permissions are not contents: read", name)
		}
		if strings.Contains(text, "packages: write") {
			t.Errorf("%s grants packages: write", name)
		}
		writes := strings.Count(text, ": write")
		wantWrites := 0
		if name == "release" {
			wantWrites = 1
		}
		if writes != wantWrites {
			t.Errorf("%s has %d write permissions, want %d", name, writes, wantWrites)
		}
		for _, match := range uses.FindAllStringSubmatch(text, -1) {
			if !pinned.MatchString(match[1]) {
				t.Errorf("%s unpinned action %s", name, match[1])
			}
		}
		checkouts := strings.Count(text, "uses: actions/checkout@")
		if strings.Count(text, "persist-credentials: false") != checkouts {
			t.Errorf("%s retains checkout credentials", name)
		}
	}

	release, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(release)
	for _, want := range []string{
		"  desktop-macos:\n",
		"path: build/*.dmg",
		"needs: [desktop-macos]",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("release.yml missing %q", want)
		}
	}
	for _, gone := range []string{"web-bundle:", "headless-archives:", "docker-images:", "linux-headless:"} {
		if strings.Contains(text, gone) {
			t.Errorf("release.yml still has %q", gone)
		}
	}
	check, err := os.ReadFile(".github/workflows/check.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"linux-headless:", "  web:", "pnpm"} {
		if strings.Contains(string(check), gone) {
			t.Errorf("check.yml still has %q", gone)
		}
	}
	if !strings.Contains(string(check), "  check:\n") {
		t.Error("check.yml missing check job")
	}
}
