package main

import (
	"log"
	"os"

	"wada-desktop-go/internal/backend/terminal"
	"wada-desktop-go/internal/plugins/attachments"
	desktopbackend "wada-desktop-go/internal/plugins/backend"
	"wada-desktop-go/internal/plugins/browser"
	"wada-desktop-go/internal/plugins/chat"
	"wada-desktop-go/internal/plugins/editor"
	"wada-desktop-go/internal/plugins/explore"
	"wada-desktop-go/internal/plugins/filechanges"
	"wada-desktop-go/internal/plugins/folderpicker"
	"wada-desktop-go/internal/plugins/markup"
	"wada-desktop-go/internal/plugins/mentions"
	"wada-desktop-go/internal/plugins/miniapps"
	"wada-desktop-go/internal/plugins/models"
	"wada-desktop-go/internal/plugins/modes"
	"wada-desktop-go/internal/plugins/notifications"
	"wada-desktop-go/internal/plugins/palette"
	"wada-desktop-go/internal/plugins/schedules"
	"wada-desktop-go/internal/plugins/sessiondebug"
	"wada-desktop-go/internal/plugins/skills"
	"wada-desktop-go/internal/plugins/starters"
	"wada-desktop-go/internal/plugins/tabs"
	terminalplugin "wada-desktop-go/internal/plugins/terminal"
	"wada-desktop-go/internal/plugins/usage"
	"wada-desktop-go/internal/plugins/voice"
	"wada-desktop-go/internal/plugins/workers"
	"wada-desktop-go/internal/plugins/workspace"
	"wada-desktop-go/internal/plugins/worktrees"

	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/plugins/inspector"
	"github.com/xleotranx/wada-kit/plugins/settings"
	"github.com/xleotranx/wada-kit/shell"
)

// wada names the app, its data directory and env prefix (WADA_*), and its window and menus.
var wada = shell.App{
	Name: "Wada", Folder: "wada-desktop-go", Env: "WADA",
	Width: 1400, Height: 900, MinWidth: 900, MinHeight: 600,
	Menus: []string{"File", "Chat", "View", "Agent", "Help"},
}

// main launches the detached PTY terminal worker (--terminal-worker), or the
// desktop shell composed of plugins in order with embedded PiG.
func main() {
	if len(os.Args) > 1 && os.Args[1] == "--terminal-worker" {
		if err := terminal.RunWorkerCLI(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	shell.Run(wada, append(desktopPlugins(desktopbackend.New), measured...)...)
}

func desktopPlugins(backend kernel.Factory) []kernel.Factory {
	return []kernel.Factory{
		backend,
		chat.New,
		models.New,
		modes.New, // the mode for outgoing messages
		usage.New,
		editor.New,
		filechanges.New, // session or local Git changes, below Context in the work panel
		workers.New,     // agent profiles and embedded worker agents
		schedules.New,   // heartbeats in the work panel and the Schedules tab
		sessiondebug.New, // read-only Session Info debugger beside chat
		browser.New,     // web pages as tabs, such as a workspace's service
		miniapps.New,    // native Hako OpenUI Lang mini-apps beside chat
		voice.New,       // dictate into the composer
		terminalplugin.New,
		attachments.New,
		markup.New,       // annotate attached screenshots before sending
		mentions.New,     // files from the conversation folder
		skills.New,       // type / to attach a skill; needs a backend that has them
		workspace.New,    // projects and workspaces, and their conversations
		folderpicker.New, // Add Project… and the new chat's workspace in the composer
		worktrees.New,    // New Workspace…, Archive Workspace… and the Workspace section
		tabs.New,         // open chats and pages as tabs across the title strip
		explore.New,      // read-only side chats in a drawer, from selected text
		starters.New,     // the new chat's folder starters
		palette.New,
		notifications.New,
		inspector.New,
		settings.New,
	}
}
