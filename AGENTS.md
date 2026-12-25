# AGENTS.md — wada_desktop_go

Wada is a native MyGo desktop workspace for developing with coding agents. The
agent works beside the chat that started it, and its work is reviewed in the
conversation.

- Everything is a plugin on a small kernel.
- All UI is Go, built with MyGo and `wada-kit/native`.
- PiG is the embedded agent backend. Use PiG's pinned public Go SDK and keep its
  types inside `internal/daemon/pig`.
- This is development software with no users: replace internal APIs directly and
  remove obsolete paths.

## Before you start

- Start from the latest `main`: `git fetch origin main` and base your work on
  `origin/main`. Fetch again before pushing, and if `main` has moved, merge or
  rebase onto it and rerun the checks rather than force-pushing.
- Before nontrivial UI work, read
  [.agents/skills/mygo-maintenance/SKILL.md](.agents/skills/mygo-maintenance/SKILL.md).
- Check MyGo APIs against the pinned module, particularly `ui/doc.go`:
  `go list -m -f '{{.Dir}}' github.com/egoist/mygo`.
- Design notes, which must stay in step with the code:
  [kernel API](https://github.com/xleotranx/wada-kit/blob/v0.6.1/docs/kernel-api.md),
  [kit shell](https://github.com/xleotranx/wada-kit/blob/v0.6.1/docs/shell.md),
  [agent contract](docs/design/agent-contract.md),
  [shell and built-in plugins](docs/design/shell-and-plugins.md),
  [kit dependency maintenance](docs/design/kit-dependency.md).

## Rules

1. **Add features as plugins.** A plugin implements `kernel.Plugin`, declares
   what it `Provides` and `Requires` in its manifest, and registers everything in
   `Setup` through its `*kernel.Context`. Its package's `New` is the factory
   `main.go` installs. The kernel makes a new plugin for each activation, so
   `Setup` starts from zero values and never resets fields. A plugin never
   imports another plugin; shared names go in a contract package. Built-in
   plugins get no private access to the shell.
2. **Register, don't wire.** Use `Contribute` for commands, slots and sections;
   `On`/`Emit` for events; `Transform`/`Run` for pipelines; and
   `Provide`/`Require`/`Use` for services. Everything a plugin registers is undone
   when it's disposed.
3. **Threading.** Plugin state belongs to the UI thread. Background work goes
   through `kernel.Go` (replaceable, stale results dropped) or `Scope.Spawn`,
   never a `go` statement (a guard test enforces this). Workers return values or
   `Post` closures and never touch plugin state. Tie navigation-dependent work to
   a child `Scope` and dispose it when navigation changes.
4. **Rendering performs no I/O and no kernel mutation.** Make changes in
   `OnClick` and other handlers. The shell renders contributions through
   `kernel.Invoke`, so a panic fails only that plugin.
5. **Backends never retry mutations.** A failed create, send, reply, rename or
   delete has an unknown outcome: report it and let the user decide.
6. **Every color comes from `native.PaletteFor`.** A guard test enforces this.
7. **Keep MyGo identity stable:** keys before stateful widgets, `ItemKey` on
   lists, and persistent `ListState` and handles in plugin state.
8. **Docs describe the code as it is.** No history, plans or examples of APIs
   that don't exist. Update the design note in the same change as the code;
   delete a doc rather than leave it stale.

Depguard enforces the import boundaries; `exhaustive` covers enum switches.

## Source map

### The kit (external)

`github.com/xleotranx/wada-kit` is an independently released Go module, pinned
in `go.mod` ([repository](https://github.com/xleotranx/wada-kit)). It owns
`kernel`, `contract/shell`, `contract/settings`, `shell`, `native`, the built-in
settings and inspector plugins, `kernel/kerneltest` and `kittest`. It never
imports Wada.

Its source is in the Go module cache
(`go list -m -f '{{.Dir}}' github.com/xleotranx/wada-kit`) or a separate
checkout. Do not edit cached dependencies or add a permanent local `replace`.

### Binaries

- `main.go`: composition only. Wada's `shell.App`, `--daemon` and
  `--terminal-worker` subprocess dispatch, and the plugins this build installs.
- `cmd/wadad`: the standalone headless daemon, with `--stdio-bridge` for
  `ssh://` hosts.
- `cmd/wadad-term`: the detached PTY worker.
- `cmd/wada-relay`: the zero-knowledge Noise NK relay server.
- `cmd/wada`: the CLI client: `ls`, `run` (with `--workspace` or
  `--new-worktree`, and `--profile`), `logs`, `abort`, `delete`, `project`,
  `workspace` (including `config|trust|setup|start|stop` for `wada.json`, and
  `commit|pr` with model-written text), `providers`, `profiles`, `schedule`,
  `workers`, `pr`, `terminal`, `config`, `ports`, `daemon status|pair|set-password|stop`, and
  `host`.

### Wire and transport

- `internal/protocol`: append-only WebSocket JSON wire envelopes, dotted RPC
  schemas, normalized events, and binary codecs.
- `internal/relay`: the `Noise_NK_25519_ChaChaPoly_SHA256` cipher and handshake,
  `daemon-keypair.json`, the `#offer=` pairing codec, the outbound relay
  connector, and the stateless WebSocket relay router.
- `internal/client`: the Go WebSocket client SDK (`Dial`, `DialLocal`,
  `DialRelay`, `DialOffer`, `DialHost`, `DialSSH` with `ServeStdioBridge` for
  `wadad --stdio-bridge`, `ConnectOrStartLocal`), the saved `hosts.json`
  registry, binary terminal streams, and platform detached-spawn helpers.

### Daemon (`internal/daemon/*`)

- `server`: the headless `wadad` server.
- `store`: the `wadad.db` receipt, timeline and project store.
- `workspaces`: the projects and workspaces registry.
- `runner`: the shared CLI runner.
- `worktree`: the Git worktree and Forge PR manager.
- `harness`: external CLI harness adapters (ACP, Claude Code, Codex, Pi).
- `terminal`: the detached PTY/ConPTY terminal worker and supervisor.
- `orchestrator`: the multi-provider orchestrator.
- `mcp`: the loopback MCP server that gives external workers the Chief tools.
- `preview`: the local desktop approval broker for workspace browser requests.
- `profiles`: agent profiles.
- `schedules`: schedules and heartbeats.
- `miniapps`: headless Hako OpenUI Lang validation and merging.
- `search`: derived SQLite FTS5 message search index (`search.sqlite`).
- `config`: 4-level scoped config cascade (`global` → `project` → `workspace` → `session`).
- `ports`: authorized localhost port-forward manager for E2EE previews.
- `pig`: the embedded PiG runtime (with QuickJS-WASM `durable/codemode`, session inspection, and dynamic scoped config).

### Contracts (`internal/contract/*`)

Wada's declarations shared between plugins: types, interfaces, keys, topics,
pipelines and points. No implementation and no state.

- `agent`: the backend seam.
- `chat`: the open conversation, the outgoing pipeline, composer slots and
  strip, work panel sections and hiding the panel, drawers, selection actions,
  file drops, completions, starters and requirements.
- `tabs`: the open tabs, the pane kinds other plugins contribute, and the
  buttons at the strip's end.
- `workspace`: the backend's projects and workspaces, and the conversations in
  them.
- `attachments`: images waiting in the composer, their actions and replacement.
- `terminal`: detached PTY terminal management and stream lifecycle.
- `browser`: the in-app browser's tab kind and the local preview request
  service.
- `miniapps`: native Hako OpenUI Lang mini-apps persisted in `wadad` and shown
  beside chat.
- `sessiondebug`: read-only session inspection and FTS5 message search.
- `ports`: authorized localhost port-forward management and local loopback
  forwarding for remote workspace service previews.

### Plugins (`internal/plugins/*`)

Every feature lives here.

- `daemon`: connects to a local or remote `wadad` over WebSocket RPC via
  `hosts.json`, auto-spawns a local `wadad`, provides `agent.*`,
  `terminal.ServiceKey`, and `ports.ServiceKey`, and hosts Settings → Daemon
  (pairing, password, host switcher), Settings → Agent Defaults (scoped config
  cascade), and first-run and settings provider auth.
- `chat`: the conversation page, which asks for a project before the composer.
- `starters`: the new chat's folder starters.
- `models`: the composer's model and effort.
- `modes`: the composer's mode.
- `usage`: cost and context in the work panel or the composer.
- `filechanges`: session, uncommitted and since-the-base Git changes and diffs
  below Context in the work panel, and a workspace's Changes tab.
- `attachments`: files sent with a message.
- `mentions`: `@file` and `@folder` in the composer.
- `skills`: `/skill` in the composer.
- `markup`: screen capture, and numbered boxes, arrows, pins, lines and
  highlights with notes, and hidden areas, on a pending screenshot.
- `explore`: read-only side chats in a drawer, started from selected transcript
  text, whose answers can join the main draft.
- `workspace`: the app's copy of the daemon's projects, workspaces and their
  conversations; needs no chat.
- `workers`: the harness and agent profile picker, live supervised workers in
  the work panel and a strip above the composer, and the Worker Inspector
  drawer.
- `worktrees`: New Workspace… in a Git worktree from a branch or pull request;
  Archive and Restore Workspace…; the work panel's Workspace section with
  branch, base and PR; Commit… and Create Pull Request… with model-written
  drafts; and the workspace's trusted `wada.json` setup and services.
- `terminal`: interactive PTY terminals as tabs in each workspace (⌘J / ⇧⌘J).
- `folderpicker`: Add Project… and the new chat's workspace in the composer.
- `tabs`: open chats, terminals, changes and pages as tabs across the title
  strip, with a workspace switcher and a chat split with one companion pane.
- `palette`: All chats (⌘K).
- `schedules`: a conversation's heartbeat in the work panel, and the Schedules
  tab and dialog.
- `editor`: the workspace Files tab with revision-checked saves (⇧⌘E).
- `browser`: web pages as tabs (⇧⌘L), and desktop approval for agent actions in
  local workspace previews.
- `miniapps`: native Hako OpenUI Lang mini-apps authored by agents and opened
  beside chat, with persisted state and `@ToAssistant` replies.
- `sessiondebug`: read-only Session Info pane (⇧⌘I) showing prompt, context
  breakdown, tools, config provenance, and live durable tasks.
- `voice`: dictation into the composer (⇧⌘M).
- `notifications`: desktop notices for background conversations.
- `replay`: synthetic agent events for measurements. Only builds tagged
  `wadareplay` install it, through `replay.go`.

### Tests and other clients

- `internal/plugintest`: a fake agent (scriptable with `OnSend`, `Emit`,
  `Respond`), chat controller, workspace, files and skills for plugin tests. The
  host fake is `kittest.Host`.
- `web/`: the responsive React 19 + TypeScript PWA client. It has Noise NK E2EE
  relay transport (cross-tested against Go golden vectors) and a direct
  LAN/Tailscale WebSocket client. Its features are sessions grouped by project
  and workspace, project registration with host folder suggestions, a Workspace
  tab (create, adopt, archive and restore worktrees, trust `wada.json`, run
  setup, start and stop services), a Files editor that can show chat alongside
  it, read-only Mini-Apps (`Apps`), Session Info (`Info`), and E2EE service
  preview (`Previews`) tabs, sidebar message search, an editable Schedules tab,
  agent profiles on new chats, steer/queue/interrupt during a turn, dictation
  where the browser has speech recognition, and chat, approvals, diffs and
  terminal views. It ships a build-generated service worker (`web/sw/sw.js`,
  emitted by `vite.config.ts`) with an update banner and a
  `/_preview/<forwardId>/*` E2EE proxy bridge, and `wadad --web-dir` serves it
  statically.
- `docker/`: the self-hosted `wada-relay` + Caddy TLS and `wadad` Dockerfiles
  and Compose stack (see [self-hosting](docs/self-hosting.md)).

## Commands

| Command | What it does |
| --- | --- |
| `go run .` | Run the app. |
| `go tool mygo dev .` | Live reload; q + Enter or Ctrl+C quits, r rebuilds. |
| `GOWORK=off make check` | The CI gate for Wada: MyGo lifetime vet, pinned lint, license inventory, race tests and no-cgo tests. The kit runs its own gate. |
| `go test ./...` | All Go tests. Focused: `go test -run TestFirstMessage ./internal/plugins/chat`. |
| `make web-test`, `make web-build` | Vitest and TypeScript typecheck, and the Vite production build, for `web/`. |
| `make licenses` | Refresh third-party notices after dependency or Go changes. |
| `make audit`, `make secrets` | Vulnerability scan, and a secret scan of committed history. |
| `make package` | Check license notices and run `go tool mygo build`. |
| `go tool mygo build` | Production app and DMG in the gitignored `build/`. |
| `make demo` | The app on throwaway data from `scripts/seed.py` (many folders, chats, long conversations and open tabs), loaded by `wadad`'s embedded PiG runtime from a temporary folder. `seed.py --heavy` adds change baselines, images, large tool outputs and a 200 MB project. |
| `go test -run NONE -bench . -benchtime 30x .` | Draw and time whole-app frames on `ui.Tester` (see [performance](docs/performance.md) for the readings and the real-window recipe). |
| `python3 -I scripts/measure.py [--heavy] text\|working\|background` | CPU, frames and footprint of the real window under a replayed workload. |
| `go run ./examples/notes` | The kit's reference app; run it in a separate kit checkout. |

## Running and debugging

Always use a temporary `WADA_DATA_DIR` for captures and experiments; never
reset developer data during verification.

- `WADA_CAPTURE=/path/window.png go run .` captures the window and exits.
  `WADA_CAPTURE_WAIT=12s` waits longer, for example for the model catalog.
- `WADA_APPEARANCE=system|light|dark` fixes the palette without saving it.
- `WADA_STRICT=1` re-panics plugin failures.
- F12 or Alt+Cmd+I opens the inspector; Shift+Cmd+C picks an element.
- Window frame restoration uses `StateKey: "main"`.

## Where data lives

The data directory is `$WADA_DATA_DIR`, or else
`~/Library/Application Support/wada-desktop-go/` for a `mygo build` app and
`wada-desktop-go-dev/` beside it for `go run` and `mygo dev`.

- `settings.db`: settings (schema 1, via `wada-kit`).
- `wadad.db`: daemon server identity, epoch counters, idempotent creation and
  delivery receipts, sequenced timeline events, projects and their workspaces,
  schedules, `mini_apps`, and `scoped_config`. Pure-Go SQLite with numbered
  schema migrations, now at schema 9. Future unsupported schemas are refused.
- `search.sqlite`: derived, rebuildable SQLite FTS5 index of committed user and
  assistant messages.
- `pig/durable.sqlite`: conversations' transcripts, metadata, and durable
  approval and task state (via `PiG/durable`).
- `pig/baselines/`: lazy session diff baselines.
- `pig/agent/`: provider credentials and configuration.
- `agents.json`: the user's agent profiles.
- Runtime, pairing and isolation state: `wadad.pid`, `wadad.lock`,
  `local-credential`, `wadad.log`, `daemon-keypair.json`, `remote-token`,
  `password.hash`, `hosts.json`, `worktrees/` and `terminal-worker/`.
