package profiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wada-desktop-go/internal/backend/dto"
)

func TestLoad(t *testing.T) {
	data, dir := t.TempDir(), t.TempDir()
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(data, UserFile), `{"reviewer":{"instructions":"mine"},"planner":{"instructions":"Plan."}}`)
	write(filepath.Join(dir, "wada.json"), `{"setup":"make","agents":{"reviewer":{"mode":"ask","instructions":"Review."}}}`)

	list, err := Load(data, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "planner" || list[0].Source != dto.ProfileUser ||
		list[1].Name != "reviewer" || list[1].Source != dto.ProfileProject {
		t.Fatalf("profiles = %+v", list)
	}
	if user, _ := Load(data, ""); len(user) != 2 {
		t.Fatalf("the user's only = %+v", user)
	}
	if _, err := Find(data, dir, "nobody"); err == nil {
		t.Fatal("found a missing profile")
	}
	if got := Prompt(list[1], "Look at main.go"); got != "Review.\n\n---\n\nLook at main.go" {
		t.Fatalf("prompt = %q", got)
	}
	if got := Prompt(dto.AgentProfile{}, "as is"); got != "as is" {
		t.Fatalf("prompt without instructions = %q", got)
	}

	write(filepath.Join(dir, "wada.json"), `{"agents":{"x":{"mode":"yolo"}}}`)
	if _, err := Load(data, dir); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("a bad mode loaded: %v", err)
	}
	if list, err := Load(t.TempDir(), t.TempDir()); err != nil || len(list) != 0 {
		t.Fatalf("no files = %+v, %v", list, err)
	}
}

func TestSaveDeleteAndFields(t *testing.T) {
	data := t.TempDir()
	want := dto.AgentProfile{
		Name:         "architect",
		Description:  "High-effort planner",
		Model:        dto.ModelRef{Provider: "anthropic", ID: "claude-opus-4"},
		Effort:       "high",
		Mode:         "ask",
		Instructions: "Design before coding.",
	}
	if err := SaveUser(data, want); err != nil {
		t.Fatal(err)
	}
	got, err := Find(data, "", "architect")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model.Provider != "anthropic" || got.Model.ID != "claude-opus-4" || got.Model.Variant != "high" || got.Effort != "high" {
		t.Fatalf("model/effort = %+v, %q", got.Model, got.Effort)
	}
	if err := DeleteUser(data, "architect"); err != nil {
		t.Fatal(err)
	}
	if list, err := Load(data, ""); err != nil || len(list) != 0 {
		t.Fatalf("after delete = %+v, err=%v", list, err)
	}
}
