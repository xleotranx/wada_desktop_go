# Wada

A native desktop coding-agent workspace: explore codebases, edit files, run
commands, and inspect diffs beside the conversation. Built with Go and MyGo,
with PiG embedded in-process as the agent backend. Chat and controls are native.
Wada is a standalone desktop app: there is no separate daemon, CLI, web client,
relay, external agent harness, or MCP support.

![Wada's native desktop chat interface](docs/images/new_dekstop.png)

Wada is development software. macOS is the tested desktop platform. The
repository also includes a Windows cross-build check. Use the source build below
for desktop development.

## Run

Install the Go version in [go.mod](go.mod), Python 3 for repository checks, and
Apple's Command Line Tools (`xcode-select --install`) on macOS. The first run
needs network access to download Go modules and MyGo's native libraries.

```sh
git clone https://github.com/xleotranx/wada_desktop_go.git
cd wada_desktop_go
go mod download
go tool mygo dev .       # live reload; q + Enter quits, r rebuilds
```

`go run .` also runs the app. Connect your own provider in **Settings → Providers**
using an API key or supported OAuth/browser sign-in. Tests use fake or test-faux
providers and need no API credentials. Provider usage is subject to that
provider's pricing and terms.

To build an app and disk image locally:

```sh
make package            # checks notices; output under build/; ad-hoc signing
```

A distributable macOS binary needs the maintainer's signing and notarization
configuration. This repository does not supply those credentials.

The public [wada-kit](https://github.com/xleotranx/wada-kit) module is pinned in
`go.mod` and downloaded through normal Go module resolution. It needs no GitHub
credentials, deploy key, or `GOPRIVATE` configuration.

For local kit work and version upgrades, see
[kit dependency maintenance](docs/design/kit-dependency.md).

## Use Wada

- [Workspace guide](docs/workspaces.md) — register projects, isolate tasks in Git
  worktrees, edit files, run services, review changes, and archive or restore work.
- [Security and permissions](SECURITY.md) — provider access, local data, and tool
  approvals.

Chats stream model output and tool calls, with approvals, image attachments,
screenshot markup, file mentions, and skill completions. Open **All chats** (⌘K)
to find conversations in active workspaces, projects, and commands. Select
transcript text to reply or start a read-only side chat. **Add to main chat**
copies its answer into the original draft. **Dictate** (⇧⌘M) uses web speech
recognition in a hidden web view when available.

The app embeds PiG in-process as the only agent. Chief Agent can create workspace
worktrees and spawn embedded PiG workers, which appear in the work panel and
Worker Inspector. Agent profiles in Settings → Agents (saved in `agents.json`) and
a project's `wada.json` set the model, effort, mode, and opening instructions for
new chats. Schedules and heartbeats run inside the open app; closing Wada stops
active turns and schedules, while detached terminals stay in the terminal worker
process.

## Architecture

Desktop is composed in `main.go` from plugins under `internal/plugins`, with
shared contracts in `internal/contract`. The
[wada-kit](https://github.com/xleotranx/wada-kit) module supplies the kernel, shell,
native palette and controls, settings page, and plugin diagnostics.

`internal/plugins/backend` opens `internal/backend/host` in-process. The host owns
the embedded PiG runtime, local SQLite stores, projects and workspaces, Git
worktrees, schedules, mini-apps, previews, ports, and the terminal supervisor.
Detached PTY terminals run through the desktop binary's `--terminal-worker`
subprocess.

- [Agent contract and backend behavior](docs/design/agent-contract.md)
- [Desktop shell and plugins](docs/design/shell-and-plugins.md)
- [Kit dependency maintenance](docs/design/kit-dependency.md)
- [Performance and measurement](docs/performance.md)

## Extend

Write a type that implements `kernel.Plugin`, register what it adds in `Setup`, and
list its factory in `main.go` (`notes.New`); the kernel makes a new one for each
activation:

```go
type Notes struct{ host shell.Host }

func New() kernel.Plugin { return &Notes{} }

func (*Notes) Manifest() kernel.Manifest {
	return kernel.Manifest{ID: "notes", Title: "Notes", Requires: []kernel.Named{shell.HostKey}}
}

func (n *Notes) Setup(c *kernel.Context) error {
	n.host = kernel.Require(c, shell.HostKey)
	kernel.Contribute(c, shell.Pages, "notes.page", 50, shell.Page{Render: renderNotes})
	kernel.Contribute(c, kernel.Commands, "notes.open", 0, kernel.Command{
		Title: "Open Notes", Menu: "View", Keys: []string{"cmd+shift+n"},
		Run: func() { n.host.ShowPage("notes.page") }})
	return nil // a registration that failed fails the Setup by itself
}
```

A backend is a plugin that provides `agent.ServiceKey` (see the agent contract);
the `backend` plugin is the built-in backend installed by this app, running
embedded PiG in-process.

## Local data and permissions

Production settings and app records live under
`~/Library/Application Support/wada-desktop-go/`; `go run` and `mygo dev` use
`wada-desktop-go-dev/`. Set `WADA_DATA_DIR` to choose another directory.

- `settings.db`: settings; `wada.db`: the local backend store for projects and
  workspaces, schedules, mini-apps, and scoped config.
- `worktrees/`: the default location for new Git worktrees. New branches use the
  `wada/` prefix; set `WADA_BRANCH_PREFIX` to change it, or use an empty value to
  omit it. Restored workspaces use their recorded locations.
- `terminal-worker/`: detached PTY worker IPC endpoint (Unix socket or named
  pipe), `worker.json` endpoint/secret record, log, and closing markers.
- `workspaces/inbox/`: the Inbox project folder for conversations started without
  a folder.
- `pig/durable.sqlite`: durable conversation transcripts, metadata, and
  approval/task state; `pig/baselines/`: lazy on-disk session diff baselines;
  `pig/agent/`: provider credentials, configuration, and agent skills;
  `pig/codemode-cache/`: QuickJS-WASM Code Mode cache.
- `agents.json`: the user's agent profiles; project profiles live under `agents`
  in the project folder's `wada.json`.
- `voice/dictation.html`: the generated local page used for dictation.

Treat these directories as sensitive. Messages, attachments and tool results sent
to a model go to your chosen provider. Do not include credentials or private
conversation content in issues or screenshots. **Ask before changes** is a tool
permission policy, not an operating-system sandbox. See [SECURITY.md](SECURITY.md).

For experiments and captures, isolate the app's data:

```sh
WADA_DATA_DIR="$(mktemp -d)" WADA_CAPTURE=/tmp/wada.png go run .
```

`wada.db` applies numbered SQLite migrations at schema 1, and `settings.db` uses
schema 1; both refuse unsupported schemas. Back up the data directory before
testing a different build.

## Verify and contribute

```sh
GOWORK=off make check   # lifetime vet, lint, notices, race and no-cgo tests
GOWORK=off go build ./...
make audit              # known Go vulnerabilities
make secrets            # committed source history
```

Tests run plugins in `kerneltest` harnesses with fakes from `internal/plugintest`,
the kit's `kittest`, and native views with `ui.NewTester`. `make demo` starts the
app with synthetic, throwaway data. See [CONTRIBUTING.md](CONTRIBUTING.md) for
setup, focused changes and packaging, and [CHANGELOG.md](CHANGELOG.md) for recent
changes.

## License

Wada is [MIT licensed](LICENSE). Dependencies retain their own licenses. The
[third-party inventory and full notices](resources/licenses/README.md) ship in
packaged builds; run `make licenses` after changing dependencies.
