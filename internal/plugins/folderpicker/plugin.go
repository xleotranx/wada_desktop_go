// Package folderpicker lets the user choose where a chat works: "Add
// Project…" and the workspace picker in a new chat's composer. The workspaces
// come from the workspace record, which knows nothing of the chat.
package folderpicker

import (
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/chat"
	"wada-desktop-go/internal/contract/workspace"

	"github.com/xleotranx/wada-kit/kernel"
	onechat "wada-desktop-go/internal/chatui"
)

// Plugin is the folder picker.
type Plugin struct {
	ctx       *kernel.Context
	chat      chat.Controller
	workspace workspace.Service
	picker    onechat.PickerState

	// options caches the picker's workspace choices until the record changes.
	options      []onechat.Option
	inboxDir     string
	optionsReady bool
}

// New makes the plugin; the kernel makes one for each activation.
func New() kernel.Plugin { return &Plugin{} }

func (*Plugin) Manifest() kernel.Manifest {
	return kernel.Manifest{
		ID: "folderpicker", Title: "Workspace picker",
		Description: "Add Project… and the composer's workspace picker for a new chat.",
		Requires:    []kernel.Named{chat.ControllerKey, workspace.ServiceKey},
	}
}

func (p *Plugin) Setup(c *kernel.Context) error {
	p.ctx = c
	p.chat = kernel.Require(c, chat.ControllerKey)
	p.workspace = kernel.Require(c, workspace.ServiceKey)
	kernel.On(c, workspace.Changed, func(struct{}) { p.optionsReady = false })
	kernel.Contribute(c, kernel.Commands, "folderpicker.open-folder", 1, kernel.Command{
		Title: "Add Project…", Menu: "File", Keys: []string{"cmd+o"},
		Run: func() { p.workspace.ChooseProject(func(w agent.Workspace) { p.chat.NewChat(w.Directory) }) }})
	return kernel.Contribute(c, chat.ComposerOptions, "folderpicker.folder", -20, chat.ComposerOption{
		Title:  "Workspace",
		Shown:  p.shown,
		Render: p.chip,
	})
}

func (p *Plugin) shown() bool {
	conv := p.chat.Current()
	return conv.Session == "" && !conv.Starting
}
