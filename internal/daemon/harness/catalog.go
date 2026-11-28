package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CustomHarnessesFile is the optional user-defined ACP harness catalog under DataDir.
const CustomHarnessesFile = "harnesses.json"

// CustomHarnessEntry describes one user-configured ACP CLI harness in harnesses.json.
type CustomHarnessEntry struct {
	Name        string            `json:"name,omitempty"`
	Binary      string            `json:"binary"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Description string            `json:"description,omitempty"`
}

// LoadCustom reads user-defined ACP harnesses from <dataDir>/harnesses.json.
// A missing file returns an empty map without error.
func LoadCustom(dataDir string) (map[string]ACPConfig, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, nil
	}
	path := filepath.Join(dataDir, CustomHarnessesFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raw map[string]CustomHarnessEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make(map[string]ACPConfig, len(raw))
	for id, entry := range raw {
		id = strings.TrimSpace(id)
		if id == "" || id == "pig" {
			return nil, fmt.Errorf("%s: invalid harness id %q", path, id)
		}
		bin := strings.TrimSpace(entry.Binary)
		if bin == "" {
			return nil, fmt.Errorf("%s: harness %q requires a binary", path, id)
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = id
		}
		var env []string
		if len(entry.Env) > 0 {
			keys := make([]string, 0, len(entry.Env))
			for k := range entry.Env {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				env = append(env, k+"="+entry.Env[k])
			}
		}
		out[id] = ACPConfig{
			ID:          id,
			Name:        name,
			Binary:      bin,
			Args:        slices.Clone(entry.Args),
			Env:         env,
			Description: entry.Description,
		}
	}
	return out, nil
}

// RegisterCustom loads <dataDir>/harnesses.json and registers each ACP harness in r.
func RegisterCustom(r *Registry, dataDir string) error {
	if r == nil || strings.TrimSpace(dataDir) == "" {
		return nil
	}
	configs, err := LoadCustom(dataDir)
	if err != nil {
		return err
	}
	for _, cfg := range configs {
		r.Register(NewACPProvider(cfg))
	}
	return nil
}

// SaveCustom adds or updates a custom ACP harness entry in <dataDir>/harnesses.json
// and returns the parsed ACPConfig ready for Registry.Register.
func SaveCustom(dataDir, id string, entry CustomHarnessEntry) (ACPConfig, error) {
	id = strings.TrimSpace(id)
	if id == "" || id == "pig" {
		return ACPConfig{}, fmt.Errorf("invalid harness id %q", id)
	}
	entry.Binary = strings.TrimSpace(entry.Binary)
	if entry.Binary == "" {
		return ACPConfig{}, fmt.Errorf("harness %q requires a binary", id)
	}
	entry.Name = strings.TrimSpace(entry.Name)
	if entry.Name == "" {
		entry.Name = id
	}
	path := filepath.Join(dataDir, CustomHarnessesFile)
	m, err := readCustomMap(path)
	if err != nil {
		return ACPConfig{}, err
	}
	m[id] = entry
	if err := writeCustomMap(path, m); err != nil {
		return ACPConfig{}, err
	}
	var env []string
	if len(entry.Env) > 0 {
		keys := make([]string, 0, len(entry.Env))
		for k := range entry.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			env = append(env, k+"="+entry.Env[k])
		}
	}
	return ACPConfig{
		ID:          id,
		Name:        entry.Name,
		Binary:      entry.Binary,
		Args:        slices.Clone(entry.Args),
		Env:         env,
		Description: entry.Description,
	}, nil
}

// DeleteCustom removes a custom ACP harness entry from <dataDir>/harnesses.json.
func DeleteCustom(dataDir, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("a harness id is required")
	}
	path := filepath.Join(dataDir, CustomHarnessesFile)
	m, err := readCustomMap(path)
	if err != nil {
		return err
	}
	if _, ok := m[id]; !ok {
		return fmt.Errorf("no custom harness %q", id)
	}
	delete(m, id)
	return writeCustomMap(path, m)
}

func readCustomMap(path string) (map[string]CustomHarnessEntry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]CustomHarnessEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]CustomHarnessEntry
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if m == nil {
		m = map[string]CustomHarnessEntry{}
	}
	return m, nil
}

func writeCustomMap(path string, m map[string]CustomHarnessEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".harnesses-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
