package harness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterCustomACPHarnesses(t *testing.T) {
	dataDir := t.TempDir()
	raw := `{
		"my-acp": {
			"name": "My ACP Agent",
			"binary": "sh",
			"args": ["-c", "echo acp"],
			"env": {"CUSTOM_FLAG": "1"},
			"description": "Custom ACP agent"
		}
	}`
	if err := os.WriteFile(filepath.Join(dataDir, CustomHarnessesFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := DefaultRegistry()
	if err := RegisterCustom(reg, dataDir); err != nil {
		t.Fatal(err)
	}
	p, ok := reg.Get("my-acp")
	if !ok {
		t.Fatal("custom harness my-acp not registered")
	}
	info := p.Info()
	if info.Name != "My ACP Agent" || info.Binary != "sh" {
		t.Fatalf("unexpected info: %+v", info)
	}

	cfg, err := SaveCustom(dataDir, "second-acp", CustomHarnessEntry{Name: "Second", Binary: "sh", Args: []string{"-c", "true"}})
	if err != nil || cfg.ID != "second-acp" {
		t.Fatalf("SaveCustom = %+v, err=%v", cfg, err)
	}
	if err := DeleteCustom(dataDir, "second-acp"); err != nil {
		t.Fatalf("DeleteCustom = %v", err)
	}
}
