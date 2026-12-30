# AGENTS.md — wada_desktop_go

Wada is a native MyGo desktop workspace for developing with coding agents. The
agent works beside the chat that started it, and its work is reviewed in the
conversation.

- Everything is a plugin on a small kernel.
- All UI is Go, built with MyGo and `wada-kit/native`.
- PiG is the embedded agent and runs in-process. Use PiG's pinned public Go SDK
  and keep its types inside `internal/backend/pig`.
- Wada is a standalone desktop app: it has no separate daemon, CLI, web client,
  relay, SSH transport, MCP support, or external CLI harness support. Workers
  are embedded PiG children.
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

### Binary

- `main.go`: composition only. Wada's `shell.App`, `--terminal-worker`
  subprocess dispatch for the detached PTY worker, and the plugins this build
  installs. `measured.go` / `replay.go` add `internal/plugins/replay` only when
  built with the `wadareplay` tag.

### Backend (`internal/backend/*`)

The in-process backend runs inside the desktop app. `internal/plugins/backend`
opens `internal/backend/host` over the data directory.

- `host`: opens the embedded PiG runtime and owns the local services for one
  data directory: workspace registry, worktrees, store, scoped config, search
  index and background indexing, schedules, mini-apps, workspace editor, ports,
  previews, and the terminal supervisor.
- `pig`: the embedded PiG runtime and durable sessions (tools, policy, providers
  and login, images, file index, event translation, inspection, built-in skills,
  and QuickJS-WASM `durable/codemode`). PiG SDK types stay in this package.
- `orchestrator`: PiG-only orchestration over embedded sessions: Chief Agent
  tools, PiG child workers, profiles, file changes, worktrees, terminals,
  mini-apps, message memory, ports, and preview requests.
- `store`: local SQLite store in `wada.db`: projects and workspaces, schedules,
  mini-apps, and scoped config. Uses `internal/store` with numbered migrations
  at schema 1 and refuses newer schemas.
- `workspaces`: projects and workspaces registry and service, including
  worktree lifecycle, `wada.json` trust/setup/services, automatic naming, commit
  and PR drafts.
- `worktree`: Git worktree manager and Forge PR manager (`gh`), including
  `.worktreeinclude` copying and branch prefixes.
- `terminal`: the detached PTY/ConPTY terminal worker, supervisor, and VT screen
  buffer, run through `main.go --terminal-worker`.
- `preview`: the local desktop approval broker for workspace browser requests.
- `profiles`: user agent profiles from `agents.json` and project profiles from
  `wada.json`.
- `schedules`: cron and interval schedules and heartbeats persisted in `wada.db`.
- `miniapps`: headless Hako OpenUI Lang validation and merging.
- `search`: derived SQLite FTS5 message search index (`search.sqlite`).
- `config`: 4-level scoped config cascade (`global` → `project` → `workspace` → `session`).
- `ports`: authorized localhost port-forward manager for workspace service previews.
- `dto`: backend request, response, and event types shared with the backend
  plugin.

### Contracts (`internal/contract/*`)

Wada's declarations shared between plugins: types, interfaces, keys, topics,
pipelines and points. No implementation and no state.

- `agent`: the backend seam: service and optional capabilities, events, agent
  profiles, schedules, workspaces, and workspace editor.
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
- `miniapps`: native Hako OpenUI Lang mini-apps persisted in the backend and
  shown beside chat.
- `sessiondebug`: read-only session inspection and FTS5 message search.
- `ports`: authorized localhost port-forward management for workspace service
  previews.

### Plugins (`internal/plugins/*`)

Every feature lives here.

- `backend`: opens `internal/backend/host` in-process, provides `agent.ServiceKey`
  and all `agent.*` capabilities plus `terminal.ServiceKey`, `ports.ServiceKey`,
  `browser.PreviewKey`, `miniapps.ServiceKey`, and `sessiondebug.ServiceKey`.
  Hosts Settings → Providers (API key/OAuth login, disconnect, pending login
  prompts), Settings → Agent Defaults (global/project/workspace scoped
  instructions, mode, Code Mode, disabled tools, provenance), first-run provider
  setup, and the Restart Backend command.
- `chat`: the conversation page: transcript, composer, approvals, work panel,
  quote reply, and retry/edit. A new chat asks for a project before the composer.
- `starters`: the new chat's folder starters.
- `models`: the composer's model and effort, plus Settings → Models visibility.
- `modes`: the composer's mode.
- `usage`: cost and context in the work panel or the composer.
- `filechanges`: session, uncommitted and since-the-base Git changes and diffs
  below Context in the work panel, and a workspace's Changes tab.
- `attachments`: files and images sent with a message (picker, drop, and paste).
- `mentions`: `@file` and `@folder` in the composer; mentioned files go with the
  message.
- `skills`: `/skill` in the composer.
- `markup`: screen capture, and numbered boxes, arrows, pins, lines and
  highlights with notes, and hidden areas, on a pending screenshot.
- `explore`: read-only side chats in a drawer, started from selected transcript
  text, whose answers can join the main draft.
- `workspace`: the app's copy of the backend's projects, workspaces and their
  conversations; needs no chat.
- `workers`: the agent profile picker, live embedded PiG workers in the work
  panel and a strip above the composer, the Worker Inspector drawer, and
  Settings → Agents profile list and editing of user profiles in `agents.json`.
- `worktrees`: New Workspace… in a new or existing Git worktree from a branch or
  pull request; Archive and Restore Workspace…; the work panel's Workspace
  section with branch, base and PR; Commit… and Create Pull Request… with
  model-written drafts; and the workspace's trusted `wada.json` setup and
  services.
- `terminal`: interactive PTY terminals as tabs in each workspace (⌘J / ⇧⌘J).
- `folderpicker`: Add Project… and the new chat's workspace in the composer.
- `tabs`: open chats, pane kinds, and pages as tabs across the title strip,
  with a workspace switcher, Tabs settings and project colors, and a chat split
  with one companion pane.
- `palette`: All chats (⌘K): conversations, workspace folders, commands, and
  FTS5 message search.
- `schedules`: a conversation's heartbeat in the work panel, and the Schedules
  tab and dialog.
- `editor`: the workspace Files tab with revision-checked saves (⇧⌘E).
- `browser`: web pages as tabs (⇧⌘L), and desktop approval for agent actions in
  local workspace previews.
- `miniapps`: native Hako OpenUI Lang mini-apps authored by agents and opened
  beside chat, with the workspace Mini-Apps tab (⇧⌘U) and tab-strip button,
  persisted state, and `@ToAssistant` replies.
- `sessiondebug`: read-only Session Info pane (⇧⌘I) showing prompt, context
  breakdown, tools, config provenance, and live durable tasks.
- `voice`: dictation into the composer (⇧⌘M) through a hidden web view's speech
  recognition.
- `notifications`: desktop notices when a background conversation finishes or
  waits for approval/answer, with a Notifications settings section.
- `replay`: synthetic agent events for measurements. Only builds tagged
  `wadareplay` install it, through `replay.go`.

### Shared internals (`internal/*`)

- `agentstream`: posts ordered agent event batches to the UI thread with the
  background or quiet redraw policy.
- `gitdiff`: counts lines inside Git hunks and parses batched
  `git diff --numstat -z --patch` output into per-file counts and patches.
- `chatui`: shared native transcript, composer, picker, and attachment widgets
  built on MyGo and `wada-kit/native`.
- `icons`: Lucide SVG icon wrappers.
- `privatefile`: atomic private file replacement (0600 temporary file, sync, and
  rename).
- `store`: pure-Go SQLite (`modernc.org/sqlite`) opener with WAL, pragmas,
  numbered migrations, and refusal of foreign databases or newer schemas.

### Tests

- Root package tests (`app_test.go`, `bench_test.go`, `colors_test.go`,
  `composer_test.go`, `distribution_test.go`, `momentum_test.go`,
  `momentum_more_test.go`) cover cross-plugin flows, composer and visual
  interactions, palette/goroutine/color guards, distribution workflows, and
  whole-app benchmarks on `ui.Tester`.
- `internal/plugintest`: in-memory fakes for the agent (scriptable with
  `OnSend`, `Emit`, `Respond`), chat controller, workspace and projects, files,
  skills, tabs, images, and new-chat starters, plus `BackendCase` shared backend
  contract checks. The host fake is `kittest.Host`.
- Backend and plugin packages keep their own tests, property/fuzz tests, and
  benchmarks beside the code.

## Commands

| Command | What it does |
| --- | --- |
| `go run .` | Run the app. |
| `go tool mygo dev .` | Live reload; q + Enter or Ctrl+C quits, r rebuilds. |
| `GOWORK=off make check` | The CI gate for Wada: MyGo lifetime vet, pinned lint, license inventory, race tests and no-cgo tests. The kit runs its own gate. |
| `go test ./...` | All Go tests. Focused: `go test -run TestFirstMessage ./internal/plugins/chat`. |
| `make licenses` | Refresh third-party notices after dependency or Go changes. |
| `make audit`, `make secrets` | Vulnerability scan, and a secret scan of committed history. |
| `make package` | Check license notices and run `go tool mygo build`. |
| `go tool mygo build` | Production app and DMG in the gitignored `build/`. |
| `make demo` | The app on throwaway data from `scripts/seed.py` (12 folders, 56 chats, and 24 open tabs), loaded by the embedded PiG runtime from a temporary folder. `seed.py --heavy` adds change baselines, images, large tool outputs, and a 200 MB project. |
| `go test -run NONE -bench . -benchtime 30x .` | Draw and time whole-app frames on `ui.Tester` (see [performance](docs/performance.md) for the readings and the real-window recipe). |
| `python3 -I scripts/measure.py [--heavy] [--keep] [--runs N] text\|working\|background` | CPU, frames, and footprint of the real window under a replayed workload. |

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

- `settings.db`: settings (schema 1, via `wada-kit`; other schemas are refused).
- `wada.db`: local backend store: projects and workspaces, schedules,
  `mini_apps`, and `scoped_config`. Pure-Go SQLite with numbered schema
  migrations at schema 1; future unsupported schemas are refused.
- `search.sqlite`: derived, rebuildable SQLite FTS5 index of committed user and
  assistant messages.
- `pig/durable.sqlite`: conversations' transcripts, metadata, and durable
  approval and task state (via `PiG/durable`).
- `pig/baselines/`: lazy session diff baselines.
- `pig/agent/`: PiG configuration, provider credentials, and agent skills.
- `pig/codemode-cache/`: QuickJS-WASM Code Mode cache.
- `agents.json`: the user's agent profiles; project profiles live under
  `agents` in the project folder's `wada.json`.
- `worktrees/`: the default location for new Git worktrees.
- `terminal-worker/`: detached PTY worker IPC endpoint (Unix socket or named
  pipe), `worker.json` endpoint/secret record, log, and closing markers.
- `workspaces/inbox/`: the Inbox project folder for conversations started
  without a folder.
- `voice/dictation.html`: the generated local page used for dictation.

New worktree branches use the `wada/` prefix by default. Set
`WADA_BRANCH_PREFIX` to change it, or use an empty value to omit it.

Conversations, schedules, and workers run inside the app process while it is
open. Detached terminals continue in the terminal worker process. Treat the data
directory as sensitive: messages, attachments and tool results sent to a model
go to your chosen provider. Do not include credentials or private conversation
content in issues or screenshots. **Ask before changes** is a tool permission
policy, not an operating-system sandbox.
