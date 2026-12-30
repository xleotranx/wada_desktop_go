# Agent contract

`internal/contract/agent` declares Wada's backend-neutral services and events.
`internal/plugins/backend` implements the desktop side by opening the in-process
host in `internal/backend/host`, which owns embedded PiG v0.9.6 (through its
public Go SDK) and local services. PiG types never leave
`internal/backend/pig`; the kit and UI plugins have no PiG dependency.

Wada is a standalone desktop app: conversations run on embedded PiG only, and
workers are embedded PiG children. There is no separate daemon, RPC client,
relay, remote host, CLI, web client, or external CLI harness support.

## Capabilities

| Key | Purpose |
|---|---|
| `ServiceKey` | List/create/read/send/abort/rename/delete conversations and answer tool approvals |
| `ModelsKey` | Model catalog, default model, per-session model and thinking level |
| `ModesKey` | Ask before changes and Work independently, and a conversation's current mode |
| `ChildrenKey` | Independent conversations under a parent with fixed tool policies |
| `InteractionsKey` | Confirmation, selection, input and editor questions; pending questions can be read again |
| `FileTypesKey` | PNG, JPEG, GIF, WebP and text attachments |
| `ImagesKey` | `Fit(ctx, model, file)` returns the size an image is sent at from its bytes. PiG uses its prompt-image resizer, including the model's dimension, encoded byte and JPEG quality limits (defaults: 2000×2000 and 4.5 MiB of base64); with `images.autoResize` off it returns the original dimensions. Unpreparable images return an error. |
| `FilesKey` | Project file and folder lookup on this computer, plus contained file reads |
| `EditorKey` | Search, open and save UTF-8 text files in an active workspace, using revision checks |
| `SkillsKey` | Skills discovered by PiG for the conversation's project |
| `RewindKey` | Fork before a selected user message, retaining the original conversation and files |
| `ChangesKey` | Session file changes against contents before the agent touched them |
| `ProfilesKey` | Agent profiles for an agent starting in a folder: the user's and the folder's `wada.json` ones |
| `SchedulesKey` | The backend's schedules and heartbeats: list, create, update (pausing is an update), delete and run now; `ScheduleUpdated` carries each change, run and removal |
| `WorkersKey` | Supervised embedded PiG worker metadata and status filtered by parent session |
| `WorktreesKey` | Authenticated `gh` PR status of a directory's branch (`PRStatus`) |
| `WorkspacesKey` | The backend's projects and their workspaces: list, add (restoring an archived one), rename and archive; create, archive and restore worktree workspaces; a project's refs; a workspace's changes against its base; its `wada.json` (`Config`, `TrustConfig`, `RunSetup`, `StartService`, `StopService`). An archive refused for unsaved work fails with `ErrWorkUnsaved`, and running an untrusted `wada.json` with `ErrUntrusted`. |

The backend plugin also provides `terminal.ServiceKey` for detached PTY streams,
`ports.ServiceKey` for authorized localhost port forwarding, and
`browser.PreviewKey` for [local agent preview requests](#agent-preview-requests).

`Events` carries immutable ordered batches on the UI thread. Batches containing
only text starts, deltas and ends use `Scope.PostBackground`. Every listener
showing a change must invalidate the window or have a frame scheduled.
All other batches use `Scope.PostQuiet` with a bounded fallback redraw.
`StatusChanged` describes backend readiness or failure, `ModelsChanged`
invalidates the provider/model catalog, `WorkerUpdated` announces embedded
worker status transitions, and `WorkspaceUpdated` carries a project or
workspace that was added or changed. Consumers depend on these declarations, not
the SDK.

## Ownership and storage

The backend plugin requires `shell.HostKey`. On activation it opens
`host.Open(ctx, host.Options{DataDir: host.DataDir()})`, which starts the
embedded PiG runtime and local services inside the desktop process: the local
SQLite store, projects and workspaces, worktrees, search index, schedules,
ports, previews and the terminal supervisor. On dispose, `host.Backend.Close`
cancels active turns and schedules, closes PiG, search and storage, and leaves
detached terminal workers running. The backend plugin exposes `agent.*` and the
terminal, ports, preview, mini-apps and session-debug services directly to UI
plugins; there is no wire connection or background server to attach to.
**Restart Backend** (Agent menu) closes the current host and opens a fresh backend
attempt; attempts increase with each restart, and service calls fail with
`ErrNotConnected` while the backend is not ready.

`wada.db` is the local SQLite store: projects and workspaces, schedules,
mini-apps and scoped config. It applies numbered SQLite migrations (schema 1)
and refuses newer schemas.

PiG's types stay inside `internal/backend/pig`, which wraps PiG's durable
sessions, tools, providers, images, history, policy and inspection for the rest of
the backend.

Ordinary chats use PiG's built-in coding tools
(`read`, `bash`, `edit`, `write`, `grep`, `find`, `ls`) and, on top-level
conversations, Chief Agent orchestration tools for profiles, workspaces,
embedded PiG workers (`spawn_agent`, `send_agent`, `wait_agent`,
`list_agents`, `read_agent_output`, `inspect_agent_diff`, `stop_agent`),
commits and pull requests, mini-apps, ports, history and `workspace_preview`
with Wada's engineering system prompt. The workspace tools act on the
conversation's own project and refuse the inbox. `spawn_agent` runs a worker in
the conversation's folder, a folder inside it (`directory`), or a workspace of
the same project (`workspace_id`). Workers are embedded PiG child conversations
with their own history and a fixed tool policy; they execute in the same
process and use the same embedded tools. `stop_agent` ends a worker's turn; the
worker and its transcript stay for review, and its workspace stays in place.
Deleting the worker's session, or the conversation, removes it.

User profiles, runtime credentials and terminal worker metadata use
`internal/privatefile`. It sets mode 0600 on a temporary file in the destination
directory, writes, syncs and closes it, then renames it over the destination.

### Agent profiles

An agent profile is a named way to start the embedded PiG agent: its `mode`,
optional `model` and `effort`, and `instructions`. The user's are in
`<DataDir>/agents.json`; a project's are under `"agents"` in the `wada.json` of
the folder the agent starts in, and take the place of the user's of the same
name. Both map a name to the profile's fields (`description`, `mode`,
`instructions`, and optional `model` and `effort`). `Profiles` lists them for a
folder. `CreateSession.Profile` starts a conversation as one: its
mode unless the request gives its own, and its instructions at the start of the
first message, separated by `---`. Chief's `list_profiles` lists them and
`spawn_agent` takes `profile`; a profile's `full` mode still applies only when
the spawning conversation works without approvals. Nothing in a profile runs
commands, so a `wada.json`'s profiles need no trust.
New conversations without a folder use `<DataDir>/workspaces/inbox`; existing
conversation directories remain as recorded. The backend's PiG storage root is `<DataDir>/pig`:

- `agent/`: SDK configuration and provider credentials, including `auth.json`;
- `durable.sqlite`: PiG's durable store — each conversation's messages, tasks, live
  run state and pending approvals, Wada's root index of conversation IDs, and a
  per-conversation metadata document with session identity, title, folder, access
  mode, parent and child policy, allowed tools and attachment display metadata;
- `baselines/`: lazy on-disk original file contents used by session diffs.

The origin is `pig <absolute storage root>`. Session IDs are meaningful only within
that origin. The backend keeps its own projects and workspaces; the app's copy of
them starts over when the origin changes. The backend reads only its own session
records; it does not import another backend's history.

The engine runs one durable harness over the shared model/auth runtime and loads
every conversation the root index lists when it starts. Each conversation is a
durable conversation document plus its Wada metadata document; a turn's busy state
is that document's live state, not a field in memory, so a message sent to a
running conversation is a follow-up or steer submission and an abort is the
conversation's own abort. Approvals are recorded in the durable store as pending
requests with a decision signal, so they survive an app restart and are dropped
for conversations whose task is no longer running.

Reopening reads the durable documents and restores Wada's identity, model,
thinking level, access mode and attachment metadata. Closing the app stops its
backend and active runs; the durable store keeps conversation state for the next
launch. Desktop chat refreshes pending tool approvals through
`agent.PendingApprovals` when it opens a conversation, and asks
`agent.TurnState.Running` whether a turn has started and not ended, which the
backend answers from turn events; a conversation opened mid-turn then steers that
turn rather than sending a new message. The tabs ask the same, with pending
questions, for every conversation tab. The mode picker asks
`agent.ModesKey.SessionMode` for the mode the conversation's next message runs in
unless the message selects another: PiG's is its stored access mode. A
conversation the backend doesn't have returns an error.

Plugin UI state stays on the UI thread; backend state is synchronized in
`internal/backend/host` and `internal/backend/pig`. Blocking service methods run
off the UI thread through `kernel.Go`, while the backend plugin's event pump runs
in `Scope.Spawn` with no bare goroutines inside `internal/plugins/backend`. Events
use bounded backpressure: at most 64 events or 256 KiB per batch, collected for at
most 1/60 second, with one UI batch in flight.

## Transcript reads

PiG keeps the eight most recently used transcript projections in memory.
A cold read scans the durable entries in ascending pages. Later reads start
after the last projected entry. The projection also counts user prompts and
accumulates assistant cost. PiG remains the durable source of truth.

A transcript read returns immutable messages and an epoch identifying an
immutable prefix. A matching nonempty epoch with a prefix message count confirms
the prefix, and the read returns only appended messages; a different or empty
epoch means a complete read. A result updating a previously published tool call
gets a new epoch and a copy of the affected data. Eviction and backend restart
also reset the epoch.

The desktop backend plugin retains recent immutable histories and publishes
them with stable slices. Chat uses the optional `agent.MessageReader` revision
to detect an unchanged transcript. History loads independently of worker, file
change and interaction requests.

## Sending and completion

`Send` reports admission through `SendAccepted`, `SendQueued` or `SendHandled`;
execution is observed through events. The backend reads the conversation's durable
live state to tell a free conversation from a running one, then submits the prompt
with a busy policy that rejects a race it lost. A turn owns its lifetime independently of navigation. Different
sessions can run independently.

A finished PiG tool call carries its committed result as its output, with PiG's
`<harness>` diagnostics unwrapped to their lines; PiG's live output, throttled and
bounded, stands in only while no result is committed. A call that ended in an
error or was refused has a status `agent.Tool.Failed` recognizes.

A message sent while a session's turn runs goes as its `Deliver` says; without
one the backend refuses it with `ErrNotSent`. `DeliverSteer` hands it to PiG's
durable steer submission, before the turn's next model call; `DeliverQueue` as a
follow-up, the next turn once this one ends; both take text only and report
`SendQueued`. `DeliverInterrupt` aborts the running turn, drops its pending
approvals, waits up to 15 seconds for it to end, then sends as a turn of its own.
Embedded PiG workers are conversations like any other, so they support the same
steer, queue and interrupt deliveries.

Chief's tools are one durable extension (`wada.chief`) installed on the engine's
root conversation, whose tool bodies resolve the calling conversation's
`ChiefContext` from the tool call's conversation ID. A child conversation is created
without it.

Mutations are never automatically retried. SDK automatic turn retry is disabled.
A failed mutation has an unknown outcome unless `Send` returns `ErrNotSent`, which
means validation refused it before admission. Provider errors carried by assistant
messages become `TurnFailed`; an aborted run becomes `TurnInterrupted`. Settlement,
rather than an intermediate tool-loop boundary, ends the Wada turn.

Stored messages follow the active session branch, oldest first, with stable entry
IDs. Tool names map to the contract's semantic `ToolKind`. Assistant messages carry
text, reasoning, tools, cost and usage; reasoning tokens are separated from output.
Images use SDK image content, text files are appended as named fenced blocks, and
Wada preserves the original user text and attachment names for display.

`Deleted` announces a successfully deleted session on the UI thread. Consumers use
it to cancel related task scopes. Approvals and interactions can name their actual
`Session` when rendered in another conversation; answers must target that owner.

## Permissions and interactions

A new chat starts in the composer's remembered mode, and a conversation keeps its own until a message selects another. **Ask before changes**
is the default: reads and searches run automatically;
file edits, shell commands and web requests ask first. **Work independently** skips
individual approvals for those operations while retaining session and policy boundaries.
Pre-tool hooks write a pending approval to the durable store and sleep on its
decision signal. A reply removes the pending request only when PiG confirms
delivery. Stale, duplicate and invalid replies return an error. Always grants apply only to that conversation and exact action. Stopping drops the
conversation's pending approvals, so waiting hooks never resume.

A child gets a separate history and persisted parent/policy metadata. Deny wins
over Allow; unlisted tool kinds ask. Its fixed policy takes precedence over ordinary
chat modes. Children are excluded from backend top-level lists. Side chats live in
a drawer beside their parent conversation, are not emitted on `chat.Started`, and do
not appear in tabs or All chats.
The interaction contract remains for SDK UI questions, but the durable engine binds
no extension UI, so no conversation currently asks one.

## Projects and workspaces

The backend keeps the record of where the user works in `wada.db`, in
`internal/backend/workspaces`, read into memory at startup:

```sql
CREATE TABLE projects (
  id       TEXT PRIMARY KEY, -- opaque "prj_" + 16 hex; never a path
  root     TEXT NOT NULL,    -- absolute and clean, as added
  name     TEXT NOT NULL,    -- the user's name; '' for the root's base name
  created  INTEGER NOT NULL, -- Unix ms
  archived INTEGER NOT NULL, -- Unix ms; 0 while active
  trusted_config TEXT NOT NULL DEFAULT ''); -- hash of the wada.json the user allowed
CREATE UNIQUE INDEX projects_active_root ON projects(root) WHERE archived = 0;
CREATE TABLE workspaces (
  id        TEXT PRIMARY KEY, -- opaque "wks_" + 16 hex
  project   TEXT NOT NULL REFERENCES projects(id),
  isolation TEXT NOT NULL,    -- "project", "worktree" (Wada made it) or "existing"
  dir       TEXT NOT NULL,    -- where agents and terminals run
  title     TEXT NOT NULL,    -- the user's; '' shows the branch or the project's name
  created   INTEGER NOT NULL,
  archived  INTEGER NOT NULL,
  worktree_root TEXT NOT NULL DEFAULT '', -- the checkout dir is in, for a worktree
  owned     INTEGER NOT NULL DEFAULT 0,   -- Wada made worktree_root and removes it
  branch    TEXT NOT NULL DEFAULT '',
  base_ref  TEXT NOT NULL DEFAULT '',     -- what its changes compare against
  pr        INTEGER NOT NULL DEFAULT 0,   -- the pull request it checks out
  port_base INTEGER NOT NULL DEFAULT 0,   -- the first of its ports; 0 until it needs them
  auto_name INTEGER NOT NULL DEFAULT 0,   -- waits to be named from its first message
  trusted_config TEXT NOT NULL DEFAULT ''); -- a pull request checkout's own trusted wada.json hash
CREATE UNIQUE INDEX workspaces_active_dir ON workspaces(dir) WHERE archived = 0;
```

- A project has one workspace in its own directory, made with it. No two active
  workspaces share a directory, so a conversation or terminal belongs to the
  workspace at its directory: the active one there, else the one archived there last.
- The inbox project is at `<DataDir>/workspaces/inbox`, the embedded agent's folder
  for conversations started without one. It is made at first start, named Inbox, and
  can't be archived.
- Every change is written before it applies in memory, then emitted as a
  workspace update event carrying the project or workspace; the backend plugin
  republishes it as `WorkspaceUpdated`.
- `ProjectFolders` suggests up to eight matching directory paths on this computer
  from an absolute path prefix. A trailing separator lists children.
  Suggestions skip hidden folders unless the name prefix starts with a dot.
- `AddProject` requires an absolute path to an existing directory on this
  computer. It returns the active project and workspace at that root, restores
  the most recently archived pair there, or creates a new pair. `ArchiveProject`
  archives a project and its workspaces; their conversations stay with the
  backend. `Projects`, `RenameProject`, `Workspaces` and `RenameWorkspace`
  complete the set. A missing or archived project or workspace returns an error.
- Every session the backend returns names its workspace (`workspace`). A session
  in a directory no workspace was ever at gets a project there as it is returned,
  so existing conversations join the record. A failed add leaves the session
  unplaced.
- Conversation creation, session listing and terminal creation resolve
  `workspace` instead of `directory`: it must name an active workspace, and a
  directory given as well must be that workspace's. Terminals report the active
  workspace at their directory.

Worktree workspaces are made by `workspaces.Service` with `worktree.Manager.Add`:

- `CreateWorkspace` (under a creation receipt) takes a project and an isolation.
  `worktree` fetches `origin`, then makes a worktree under the backend's
  configured worktree directory, using a repository hash to group its checkouts.
  The default is `<DataDir>/worktrees`. The new worktree branches off a ref (`branch-off`, default
  origin's default branch), checks out a branch (`checkout-branch`: a
  local branch as it is; a remote one, `<remote>/<branch>` or a bare name only
  `origin` has, as a local `<branch>` tracking it, reusing a local branch of that
  name for `origin` and naming it `<remote>-<branch>` for another remote when the
  name is taken), or checks out a pull request
  (`checkout-pr`: the head branch for one from the same repository, else
  a local copy of `refs/pull/N/head`). It copies the files `.worktreeinclude` lists
  that Git doesn't track in the main checkout, and none the new checkout already has.
  `WADA_BRANCH_PREFIX` applies to new branches and local PR copies. It defaults
  to `wada/` and accepts an empty value.
  `existing` records a worktree already on disk. A project inside a repository
  gets the same subfolder of the worktree. A worktree whose recording fails is
  removed again.
- `ArchiveWorkspace` refuses a project's own workspace. For a worktree Wada made
  that no other active workspace uses, it counts uncommitted files, untracked
  ones included, refuses with `ErrWorkUnsaved` while there are any unless
  `force`, then removes the worktree. The branch stays with its commits, so they
  need no push first. It then stops the conversations' turns and kills the
  terminals in the directory.
- `RestoreWorkspace` makes an archived workspace active again, recreating a
  worktree Wada made at its recorded location and from its branch.
- `Refs` lists a project's default ref, local and remote branches, open pull
  requests (through `gh`) and worktrees; `BaseChanges` diffs a workspace against
  the merge base with its base ref, untracked files included.

### Agent preview requests

The Chief `workspace_preview` tool accepts a service name and an action
(`open`, `read`, or `click`). It resolves the service within the calling
conversation's active workspace. The service must be trusted and running
through Wada. `open` takes a relative path, and `click` takes the exact text
of a visible, unique button outside forms.

The local desktop polls `PendingPreview` for the selected workspace. It uses
`ClaimPreview` after a user chooses **Allow once** or **Decline**. Before
allowing the request, the backend checks that the preview is still running. The
desktop returns the action result through `ReplyPreview` for the request it
claimed. A request expires after 90 seconds. Read and click check the preview's
origin in the page before acting.

### Workspace file editor

`FindWorkspaceFiles` searches relative paths in an active workspace named by ID.
`OpenWorkspaceFile` returns UTF-8 text and a revision of the original bytes.
`SaveWorkspaceFile` takes the path, edited text, and opened revision. It returns
a new revision or an error when the file changed on disk. The app keeps the
draft after a failed save.

The backend confines file access to the workspace directory and accepts regular
files up to 256 KiB. The editor uses slash-separated relative paths, refuses
symbolic links and Git metadata, and preserves CRLF in files that used it
consistently. Saves replace the file in its parent directory.

### Names, commits and pull requests

The backend asks the embedded runtime for short text through `Generate`
(PiG's `CompleteSimple`, outside any conversation). A name is asked of the model
of the conversation whose message it comes from. A draft is asked of the model
of the workspace's most recently updated conversation that has one, or, when
the workspace has none (as when a chief's workers did its work), of the most
recently updated conversation anywhere. When there is no such model, or the
runtime doesn't know it, the runtime's default model is asked.

- **Names.** A worktree workspace made to branch off without a slug or title
  waits to be named (`auto_name`). After the first message sent in its directory
  is accepted, the backend asks the model for a title and a branch name in the
  background. The workspace takes the title and renames an unpublished branch,
  keeping its original prefix even if the branch prefix setting has changed. It
  attempts automatic naming once.
- **Commits.** `DraftCommit` has the model write a message from `git status`
  and `git diff HEAD`; `Commit` commits everything, untracked files included,
  and returns the hash.
- **Pull requests.** `DraftPR` has the model write a title and a Markdown body
  from the commits since the base and their diff stat; `CreatePR` pushes the
  branch and opens the pull request with `gh` against the base's branch, and
  records its number as the workspace's `pr`.

### wada.json

A workspace's directory may hold a `wada.json` that says how to set it up and
which services it runs:

```json
{
  "setup": ["npm ci", "cp \"$WADA_PROJECT_ROOT/.env\" ."],
  "services": { "web": "npm run dev", "api": { "command": "go run ./cmd/api" } },
  "teardown": "docker compose down"
}
```

`setup` and `teardown` are each a command or a list of them; `services` maps names to a command or
`{"command": ...}`, at most ten. `workspaces.Service.LoadConfig` reads it afresh
each time, with the SHA-256 of its bytes.

- **Trust.** Nothing in a `wada.json` runs until the user trusts it:
  `TrustConfig` records the hash the user was shown as the project's
  `trusted_config`, and a file with any other hash is untrusted again. A
  workspace that checks out a pull request is not covered by its project's
  trust: its files and the scripts its commands run come from the pull
  request, so its hash is recorded in the workspace's own `trusted_config`
  and counts for that workspace alone.
  `RunSetup` and `StartService` refuse an untrusted file with `ErrUntrusted`.
- **Ports.** A workspace with services gets a block of ten ports, the lowest
  from 41000 no other active workspace has, kept in `port_base`. A restored
  workspace keeps its block unless another active workspace has taken it, and
  then gets the lowest free one. Its services take the block's ports in name order.
- **Environment.** Setup and services run with `WADA_WORKSPACE`,
  `WADA_PROJECT_ROOT` (the project's root, where the main checkout's untracked
  files are), `WADA_PORT` (the block's first port) and `WADA_PORT_<NAME>` for each
  service (upper case, other characters as `_`); a service also gets `PORT`.
- **Terminals.** Each runs in a backend terminal (`CreateTerminal` with
  `command`, `env` and `role`): the shell runs the command, as a login shell for
  bash, zsh, fish and ksh, and the terminal exits with it. Setup is the commands
  joined with `&&`, role `setup`. A service has role `service:<name>`.
  Concurrent starts share the running terminal for that directory and role.
- **Run to the end.** `workspaces.Service.RunSetup` runs a trusted setup with the
  user's shell in the backend process, waits up to ten minutes and returns its
  output; the Chief Agent's `create_workspace` does so before it returns, and
  reports setup as run with its output's end, failed with it, not trusted, or
  none when the project has no `wada.json` or it has no setup.
- **Teardown.** Archiving first stops what runs in the workspace: its
  conversations' turns, its child workers, and its terminals, services included.
  A failed stop leaves the workspace active. Then, before it
  removes a worktree Wada made, a trusted teardown runs the same way; one that
  fails refuses the archive with its output, unless `force`. An untrusted
  teardown is skipped. Unsaved work is counted again after teardown, and the
  worktree is removed only when nothing would be lost, or with `force`. A
  refusal that comes after the work was stopped says so: the workspace stays
  active, but its turns and terminals no longer run.
- `Config` returns the file's state: found, hash, trusted, a parse error, the
  setup with the last setup terminal in the workspace's directory, and each
  service with its port and last terminal. `StopService` kills a running
  service's terminal. Archiving a workspace kills its terminals, services
  included, and once it is archived removes every terminal left in its
  directory, such as an exited setup or teardown.

## Schedules and heartbeats

`internal/backend/schedules` keeps prompts that run on a schedule, in
`wada.db`'s `schedules` table (an `id` and the schedule as JSON),
and runs them inside the backend in its local time while the app is open. A
schedule runs on `cron` (five fields, or `@hourly`, `@daily`, `@weekly`,
`@monthly`; both day fields restricted match either) or `every` (a Go duration,
at least a minute). Cron searches forward in elapsed time. Skipped local
minutes never match and both occurrences of a repeated minute can match.

- A **heartbeat** has a `session`: each run sends the prompt to that
  conversation, and is skipped while its turn is going.
- Otherwise each run starts a conversation in `workspace` or `directory`
  (empty: the inbox), as a `profile` when given, in `mode`, titled with the
  schedule's name and the time, and is skipped while the last run's turn is
  still going.

A run is never retried: a failed create or send is recorded as `failed` with
its error, and the schedule waits for its next time. Runs missed while the app
was not running are not caught up one by one: a `cron` schedule's next time is
its first after the backend starts. An `every` schedule keeps its stored next
run time and runs once at startup if that time passed while the app was not
running. `Schedules`, `CreateSchedule`, `UpdateSchedule`, `DeleteSchedule` and
`RunSchedule` manage them; `RunSchedule` runs one now, paused or not, without
moving its next time. Every change and every run's outcome (`lastRun`,
`lastStatus`, `lastError`, `lastSession`) is reported as a schedule event, and a
deletion one with `removed`. The backend tracks whether a turn is going from its
turn state.

## Providers and project resources

Settings → Providers lists backend providers and their configured credential
source, starts API-key or browser/device-code login (with prompts, URLs and
device-code notices), and logs out. Awaited login prompts and browser/device-code
notices are presented through native controls. Secrets are entered in password
fields, stored by PiG under `<DataDir>/pig/agent/`, and excluded from ordinary
settings and error diagnostics. Provider and model changes refresh provider and
composer model lists.

Wada supplies its engineering system prompt through the pinned SDK's public resource
loader and SessionStartOptions. Automatic extensions,
AGENTS.md/CLAUDE.md, project prompt templates and automatic skills are disabled.
Project-local SDK settings are untrusted. The explicit skill picker discovers
`.agents/skills` in the selected work folder and `pig/agent/skills`; selected skill
references are checked against that catalog before their content is attached. Mentions use local
file reads; absolute paths, traversal and symlinks leaving the project are refused.
Git projects use Git's tracked/untracked, non-ignored file list. Other folders are
walked excluding `.git`, `node_modules` and `.cache`, up to 25,000 files; file
search offers what that walk found. File suggestion indexes retain four
roots. A change to the root modification time or expiry of a one-second
lease triggers a fresh listing on the next query. Nested edits and ignore
rule changes can take up to that lease to appear. Search checks containment
for every returned path. File reads and baseline capture bypass the index.

## File changes

Before file write/edit/shell calls, Wada records the target's current bytes and
compares them after execution to identify changes. Mutating calls serialize per
Git repository (or per directory outside Git) for baseline attribution: a write
or edit holds the lock for the whole call, a shell command only while its
before-snapshot is taken. Model streaming, reads, and mutations in distinct
repositories remain concurrent. SDK tool batches execute
sequentially so a later tool's approval/snapshot cannot block an earlier execution.
Pre-existing edits form the baseline, rather than being counted as agent changes.
Baselines persist across launches. The separate uncommitted Git view remains local.

Snapshots skip files that are not regular, larger than 8 MiB, or reached through
a symlink leaving the folder; such a file the agent changes is listed as modified
without a diff. A project workspace over 128 MiB, a walk that stops at 25,000
files, or a failed read marks session changes unavailable, while the permitted
tool action can still execute. Git ignores apply
to workspace snapshots. Session diffs compare tracked baselines with the current files;
subsequent external edits to those same files are reflected too. This is change
tracking, not filesystem isolation. Session and worktree diffs share
`internal/backend/patch`. It counts added and removed lines inside Git hunks,
including content that resembles a file header. A preview reads at most
256 KiB plus one byte of an untracked file. A NUL in the preview marks it as
binary.

## Code Mode

The embedded PiG runtime installs `durable/codemode` over a shared QuickJS-in-WASM
`codemode.Sandbox` cached under `<DataDir>/pig/codemode-cache` (set
`WADA_CODEMODE_INTERPRETER=1` to run on wazero's interpreter when Hardened
Runtime lacks unsigned executable memory). `codemode` itself is classified as
`ToolRead` because the VM has no host I/O; every nested tool call runs as a
durable tool task and is gated individually by `beforeTool`.

## Mini-Apps

Workspace mini-apps are stored in `wada.db`'s `mini_apps` table.
Headless validation and patch merging live in `internal/backend/miniapps` using
pure-Go `github.com/xleotranx/hako/openui`. The backend plugin provides list,
get, upsert, set-state, delete and query operations to the miniapps UI; the
`miniapps` plugin emits open requests for the agent and listens for mini-app
updates. Agent tools `app_list` and `app_get` are read-only; `app_create` and
`app_update` emit an app-updated event (and `app_create` with `open` or
`app_open` emits an app-open event). The built-in `/miniapp` skill documents
Hako OpenUI Lang syntax and components.

## Message Search and Session Inspection

`<DataDir>/search.sqlite` is a derived, rebuildable SQLite FTS5 index in
`internal/backend/search`, using `internal/store` for SQLite setup. Committed
user and assistant text is indexed asynchronously after turns finish and on
rename, and purged on session deletion. `SearchMessages` serves human queries
(sanitized into quoted prefix tokens). Agent tool `history_search` provides
`session`, `workspace`, and `all` recall, while `history_read` reads entries
from a session by entry ID and limit. `InspectSession` returns a read-only
diagnostic snapshot of assembled context messages, per-message token estimates,
direct and Code Mode tools, resolved config provenance, live durable tasks, and
pending approvals.

## Scoped Configuration Cascade

`wada.db`'s `scoped_config` table stores overrides resolved by
`internal/backend/config` across `global → project → workspace → session` with
`override`, `append`, and `disable` modes. The backend plugin provides
effective-config, set and clear operations, and Settings → Agent Defaults edits
the global, project and workspace scopes. PiG reads resolved instructions
dynamically in the `wada.system` prompt section, applies default model and mode
on conversation creation, and enforces `disabled_tools`, `tool_policy`, and
`codemode` toggles in `beforeTool`.

## Local Port Forwarding

`internal/backend/ports` tracks authorized localhost port forwards (at most 50).
The backend records forwards for trusted workspace services or owner-opened
ports and can bind a loopback listener on `127.0.0.1` that pumps TCP connections
to the target port; closing a forward or the backend stops its listeners. Agent
tools are `ports_list`, `ports_open`, `ports_close`.
