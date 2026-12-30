// Package profiles reads agent profiles: named ways to start an embedded PiG
// agent, with its model, mode and the instructions its first prompt begins
// with.
//
// The user's profiles are in <DataDir>/agents.json; a project's are under
// "agents" in the wada.json of the folder an agent starts in, and take the
// place of the user's of the same name. Both map a name to a profile:
//
//	{"reviewer": {"description": "Reviews the diff", "mode": "ask",
//	  "instructions": "Review the uncommitted changes..."}}
package profiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/privatefile"
)

// UserFile is the user's profiles in the data directory.
const UserFile = "agents.json"

// projectFile is the file whose "agents" are a project's profiles.
const projectFile = "wada.json"

// Load is the profiles for an agent starting in dir, sorted by name; dir ""
// gives the user's only. A file that doesn't parse is an error naming it.
func Load(dataDir, dir string) ([]dto.AgentProfile, error) {
	byName := map[string]dto.AgentProfile{}
	user, err := readFile(filepath.Join(dataDir, UserFile), false)
	if err != nil {
		return nil, err
	}
	for _, p := range user {
		p.Source = dto.ProfileUser
		byName[p.Name] = p
	}
	if dir != "" {
		project, err := readFile(filepath.Join(dir, projectFile), true)
		if err != nil {
			return nil, err
		}
		for _, p := range project {
			p.Source = dto.ProfileProject
			byName[p.Name] = p
		}
	}
	out := make([]dto.AgentProfile, 0, len(byName))
	for _, p := range byName {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b dto.AgentProfile) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Find is the named profile for an agent starting in dir.
func Find(dataDir, dir, name string) (dto.AgentProfile, error) {
	list, err := Load(dataDir, dir)
	if err != nil {
		return dto.AgentProfile{}, err
	}
	for _, p := range list {
		if p.Name == name {
			return p, nil
		}
	}
	return dto.AgentProfile{}, fmt.Errorf("no agent profile %q", name)
}

// Prompt is a first prompt as the profile starts it: its instructions, then
// the prompt.
func Prompt(p dto.AgentProfile, prompt string) string {
	ins := strings.TrimSpace(p.Instructions)
	if ins == "" {
		return prompt
	}
	return ins + "\n\n---\n\n" + prompt
}

type entry struct {
	Description  string       `json:"description,omitempty"`
	Model        dto.ModelRef `json:"model,omitempty"`
	Effort       string       `json:"effort,omitempty"`
	Mode         string       `json:"mode,omitempty"`
	Instructions string       `json:"instructions,omitempty"`
}

// SaveUser creates or replaces a user-scoped agent profile in <dataDir>/agents.json.
func SaveUser(dataDir string, p dto.AgentProfile) error {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return errors.New("a profile needs a name")
	}
	switch p.Mode {
	case "", "ask", "full":
	default:
		return fmt.Errorf("profile %q: mode is \"ask\" or \"full\"", name)
	}
	path := filepath.Join(dataDir, UserFile)
	m, err := readUserMap(path)
	if err != nil {
		return err
	}
	m[name] = entry{
		Description:  p.Description,
		Model:        p.Model,
		Effort:       strings.TrimSpace(p.Effort),
		Mode:         p.Mode,
		Instructions: p.Instructions,
	}
	return writeUserMap(path, m)
}

// DeleteUser removes a user-scoped agent profile from <dataDir>/agents.json.
func DeleteUser(dataDir, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("a profile name is required")
	}
	path := filepath.Join(dataDir, UserFile)
	m, err := readUserMap(path)
	if err != nil {
		return err
	}
	if _, ok := m[name]; !ok {
		return fmt.Errorf("no user agent profile %q", name)
	}
	delete(m, name)
	return writeUserMap(path, m)
}

func readUserMap(path string) (map[string]entry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]entry
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if m == nil {
		m = map[string]entry{}
	}
	return m, nil
}

func writeUserMap(path string, m map[string]entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return privatefile.Write(path, append(data, '\n'))
}

// readFile reads a name→profile map, at the top of the file or, with nested,
// under its "agents". A missing file has none.
func readFile(path string, nested bool) ([]dto.AgentProfile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]entry
	if nested {
		var wrap struct {
			Agents map[string]entry `json:"agents"`
		}
		err = json.Unmarshal(data, &wrap)
		m = wrap.Agents
	} else {
		err = json.Unmarshal(data, &m)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make([]dto.AgentProfile, 0, len(m))
	for name, e := range m {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("%s: a profile needs a name", path)
		}
		switch e.Mode {
		case "", "ask", "full":
		default:
			return nil, fmt.Errorf("%s: profile %q: mode is \"ask\" or \"full\"", path, name)
		}
		effort := strings.TrimSpace(e.Effort)
		model := e.Model
		if model.Variant == "" && effort != "" {
			model.Variant = effort
		}
		out = append(out, dto.AgentProfile{
			Name:         name,
			Description:  e.Description,
			Model:        model,
			Effort:       effort,
			Mode:         e.Mode,
			Instructions: e.Instructions,
		})
	}
	return out, nil
}
