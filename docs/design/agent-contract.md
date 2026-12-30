# Agent contract

`internal/contract/agent` declares Wada's backend-neutral services and events.
`internal/plugins/backend` implements the desktop side by opening the in-process
host in `internal/backend/host`, which owns embedded PiG v0.9.6 (through its
public Go SDK) and local services. PiG types never leave
`internal/backend/pig`; the kit and UI plugins have no PiG dependency.

Wada is a standalone desktop app: conversations run on embedded PiG only, and
workers are embedded PiG children. There is no separate daemon, RPC client,
relay, remote host, CLI, web client, MCP support, or external CLI harness
support.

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
| `SkillsKey` | Skills discovered for a folder: `.agents/skills`, backend agent skills and built-in orchestration skills |
| `RewindKey` | Fork before a selected user message, retaining the original conversation and files |
| `ChangesKey` | Session file changes against contents before the agent touched them |
| `ProfilesKey` | Agent profiles for an agent starting in a folder: the user's and the folder's `wada.json` ones, plus saving and deleting user profiles |
| `SchedulesKey` | The backend's schedules and heartbeats: list, create, update (pausing is an update), delete and run now; `ScheduleUpdated` carries each change, run and removal |
| `WorkersKey` | Supervised embedded PiG worker metadata and status filtered by parent session |
| `WorktreesKey` | Authenticated `gh` PR status of a directory's branch (`PRStatus`) |
| `WorkspacesKey` | The backend's projects and their workspaces: list and suggest folders, add (restoring an archived one), rename and archive; create, archive and restore worktree workspaces; a project's refs; a workspace's changes against its base; its `wada.json` (`Config`, `TrustConfig`, `RunSetup`, `StartService`, `StopService`); commit and pull request draft/create. An archive refused for unsaved work fails with `ErrWorkUnsaved`, and running an untrusted `wada.json` fails with `ErrUntrusted`. |

The backend plugin also provides `terminal.ServiceKey` for detached PTY streams,
`ports.ServiceKey` for authorized localhost port forwarding,
`browser.PreviewKey` for [local agent preview requests](#agent-preview-requests),
`miniapps.ServiceKey` for workspace mini-apps, and `sessiondebug.ServiceKey` for
message search and session inspection.

`Events` carries immutable ordered batches of normalized transcript and turn
events on the UI thread. Batches containing only text starts, deltas and ends
use `Scope.PostBackground`; every listener showing a change must invalidate the
window or have a frame scheduled. All other batches use `Scope.PostQuiet` with
a bounded fallback redraw. Other backend events are dispatched individually on
the UI thread to their topics: `StatusChanged` (readiness or failure),
`ModelsChanged` (model catalog), `Deleted` (deleted session), `WorkerUpdated`,
`WorkspaceUpdated`, `ScheduleUpdated`, `terminal.Updated`, `miniapps.Updated`,
and `miniapps.OpenRequested`. Provider login notices stay inside the backend
plugin's Providers UI, and port-forward changes reconcile its local listeners.
Consumers depend on these declarations, not the SDK.

## Ownership and storage

The backend plugin requires `shell.HostKey`. On activation it opens
`host.Open(ctx, host.Options{DataDir: host.DataDir()})`, which starts the
embedded PiG runtime and local services inside the desktop process: the local
SQLite store, projects and workspaces, worktrees, scoped config, search index,
schedules, ports, previews, mini-apps and the terminal supervisor. On dispose,
`host.Backend.Close` cancels active work and schedules, closes PiG, search and
storage, and leaves detached terminal workers running. The backend plugin
exposes `agent.*` and the terminal, ports, preview, mini-apps and session-debug
services directly to UI plugins; there is no wire connection or background
server to attach to. `Status` is `Connecting` while `host.Open` runs, `Ready`
with endpoint `Embedded PiG`, `host.Version` and origin `pig <absolute root>`,
or `Down` with `Err`; a failed or stopped backend is not retried
automatically. **Restart Backend** (Agent menu) closes the current host and
opens a fresh attempt; attempts increase with each restart, and service calls
fail with `ErrNotConnected` while the backend is not ready.

`wada.db` is the local SQLite store: projects and workspaces, schedules,
mini-apps and scoped config. It applies numbered SQLite migrations (schema 1)
and refuses newer schemas.

PiG's types stay inside `internal/backend/pig`, which wraps PiG's durable
sessions, tools, providers, images, history, policy and inspection for the rest of
the backend.

Ordinary chats use PiG's built-in coding tools
(`read`, `write`, `edit`, `bash`) and, on top-level conversations, Chief Agent
orchestration tools for profiles, workspaces, embedded PiG workers
(`spawn_agent`, `send_agent`, `wait_agent`, `list_agents`,
`read_agent_output`, `inspect_agent_diff`, `stop_agent`), commits and pull
requests, mini-apps, ports, history and `workspace_preview` with Wada's
engineering system prompt. The workspace tools act on the conversation's own
project and refuse the inbox. `spawn_agent` runs a worker in the conversation's
folder, a folder inside it (`directory`), or a workspace of the same project
(`workspace_id`). Workers are embedded PiG child conversations with their own
history and a fixed tool policy; they execute in the same process and use the
same embedded coding tools and Code Mode without the Chief tools. `stop_agent`
ends a worker's turn; the worker and its transcript stay for review, and its
workspace stays in place. Deleting the worker's session, or the conversation,
removes it; persisted child workers are rehydrated when the orchestrator starts.

User profiles (`agents.json`), terminal worker records and closing markers use
`internal/privatefile`. It sets mode 0600 on a temporary file in the destination
directory, writes, syncs and closes it, then renames it over the destination.

### Agent profiles

An agent profile is a named way to start the embedded PiG agent: its `mode`,
optional `model` and `effort`, and `instructions`; profiles have no harness or
provider selector. The user's are in `<DataDir>/agents.json`; a project's are
under `"agents"` in the `wada.json` of the folder the agent starts in, and take
the place of the user's of the same name. Both map a name to the profile's
fields (`description`, `mode`, `instructions`, and optional `model` and
`effort`). `Profiles` lists them for a folder with their source, and
`SaveProfile`/`DeleteProfile` edit only the user's file. `CreateSession.Profile`
starts a conversation as one: it fills a missing title and model/effort, uses
the profile's mode unless the request gives its own, and prepends its
instructions to the first message, separated by `---`; the pending first-prompt
profile is dropped once that message is sent or its outcome is unknown. Chief's
`list_profiles` lists them and `spawn_agent` takes `profile`, setting the
worker's mode, model/effort and first-prompt instructions; `full` is passed only
when the spawning conversation itself works without approvals, and the worker's
fixed tool policy still governs its tools. Nothing in a profile runs commands,
so a `wada.json`'s profiles need no trust.
New conversations without a folder use `<DataDir>/workspaces/inbox`; existing
conversation directories remain as recorded. The backend's PiG storage root is `<DataDir>/pig`:

- `agent/`: SDK configuration and provider credentials, including `auth.json`;
- `durable.sqlite`: PiG's durable store — each conversation's messages, tasks, live
  run state and pending approvals, Wada's root index of conversation IDs, and a
  per-conversation metadata document with session identity, title, folder, access
  mode, parent and tool policy, allowed tools and attachment display metadata;
- `baselines/`: lazy on-disk original file contents used by session diffs;
- `codemode-cache/`: QuickJS-WASM Code Mode cache.

The origin is `pig <absolute storage root>`. Session IDs are meaningful only
within that origin; a different data directory is a different origin. The
backend keeps its projects and workspaces in `wada.db` beside its PiG root, and
reads only session records under its own PiG root.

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
in `Scope.Spawn` with no bare goroutines inside `internal/plugins/backend`. Event
batches hold up to 64 events, target 256 KiB of measured payload (the event that
crosses the size bound is included), and are collected for at most 1/60 second,
with one UI batch in flight.

## Transcript reads

PiG keeps the eight most recently used transcript projections in memory.
A cold read scans the durable entries in ascending pages. Later reads start
after the last projected entry. The projection also counts user prompts and
accumulates assistant cost. PiG remains the durable source of truth.

A PiG snapshot returns immutable messages and an epoch identifying an immutable
prefix. `MessagesSince` takes the previously known epoch and prefix length: a
matching nonempty epoch confirms the prefix, and it returns only appended
messages; a different or empty epoch returns the complete transcript. A result
updating a previously published tool call gets a new epoch and a copy of the
affected data. Eviction and backend restart also reset the epoch.

The backend plugin retains up to nine recent immutable histories and publishes
them with stable slices; `ReadMessages` returns the full current transcript and
a revision of the form `<epoch>:<count>`. Chat uses the optional
`agent.MessageReader` revision to detect an unchanged transcript. History
reading does not depend on worker or file-change requests, and a pending
question lookup error does not fail the transcript.

## Sending and completion

`Send` reports admission through `SendAccepted`, `SendQueued` or `SendHandled`;
execution is observed through events. The backend reads the conversation's durable
live state to tell a free conversation from a running one, then submits the prompt
with a busy policy that rejects a race it lost. A turn owns its lifetime independently of navigation. Different
sessions can run independently.

A finished PiG tool call carries its committed result as its output, with PiG's
`<harness>` diagnostics unwrapped to their lines; PiG's live output (throttled
and bounded) is the fallback only when no committed result is available. A call
that ended in an error or was refused has a status `agent.Tool.Failed`
recognizes.

A message sent while a session's turn runs goes as its `Deliver` says; without
one the backend refuses it with `ErrNotSent`. `DeliverSteer` hands it to PiG's
durable steer submission, before the turn's next model call; `DeliverQueue` as a
follow-up, the next turn once this one ends; both take text only and report
`SendQueued`. `DeliverInterrupt` aborts the running turn, drops its pending
approvals, waits up to 15 seconds for it to end, then sends as a turn of its own.
Embedded PiG workers are conversations like any other, so they support the same
steer, queue and interrupt deliveries.

Chief's tools are one durable extension (`wada.chief`) installed in the engine's
registry for top-level conversations, whose tool bodies resolve the calling
conversation's `ChiefContext` from the tool call's conversation ID. Child
conversations are created with that extension removed.

Mutations are never automatically retried. SDK automatic turn retry is disabled.
A failed mutation has an unknown outcome unless `Send` returns `ErrNotSent`, which
means validation refused it before admission. Provider errors carried by assistant
messages become `TurnFailed`; an aborted run becomes `TurnInterrupted`. Settlement,
rather than an intermediate tool-loop boundary, ends the Wada turn.

Stored messages follow the active session branch, oldest first, with stable entry
IDs. Tool names map to the contract's semantic `ToolKind`. Assistant messages carry
text, reasoning parts, tool parts, cost and token usage; reasoning content is kept
in separate parts from text. Images use SDK image content, text files are appended
as named fenced blocks, and Wada stores the prompt text and attachment names as
display metadata.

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
  pr        INTEGER NOT NULL DEFAULT 0,   -- the pull request it checks out or opened
  port_base INTEGER NOT NULL DEFAULT 0,   -- the first of its ports; 0 until it needs them
  auto_name INTEGER NOT NULL DEFAULT 0,   -- waits to be named from its first message
  trusted_config TEXT NOT NULL DEFAULT ''); -- a workspace with nonzero pr's own trusted wada.json hash
CREATE UNIQUE INDEX workspaces_active_dir ON workspaces(dir) WHERE archived = 0;
```

- A project has one workspace in its own directory, made with it. No two active
  workspaces share a directory, so a conversation belongs to the workspace at
  its directory (the active one there, else the one archived there last), and a
  terminal belongs to the active workspace at its directory.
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
- The host's session and terminal request types can resolve `workspace` instead
  of `directory`: it must name an active workspace, and a directory given with
  it must be that workspace's. Conversations returned carry `Session.Workspace`;
  the host tags its terminal records with the active workspace at their
  directory, while the `terminal` contract's `Info` exposes directory, shell,
  size, PID, running state, exit code and timestamps, not workspace, command or
  role.

Worktree workspaces are made by `workspaces.Service` with `worktree.Manager.Add`:

- `CreateWorkspace` takes a project and an isolation (`worktree` or `existing`;
  a project's own workspace is created with the project).
  `worktree` fetches `origin`, then makes a worktree under the backend's
  configured worktree directory, using a repository hash to group its checkouts.
  The default is `<DataDir>/worktrees`. The new worktree branches off a ref
  (`branch-off`, default `origin`'s default branch when set, else the current
  branch, else `HEAD`), checks out a branch (`checkout-branch`: a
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
  removed again together with any branch created for it.
- `ArchiveWorkspace` refuses a project's own workspace. For a worktree Wada made
  that no other active workspace uses, it first counts uncommitted files,
  untracked ones included, and refuses with `ErrWorkUnsaved` while there are any
  unless `force`. Once archiving proceeds, it stops the conversations' turns in
  the directory (including child conversations there) and kills the running
  terminals there, services included; a failed stop leaves the workspace active.
  If it will remove a worktree Wada made, it then runs a trusted teardown (see
  below), counts uncommitted files again, and removes the worktree only when
  nothing would be lost or with `force`. The branch stays with its commits, so
  they need no push first. It marks the workspace archived and then removes every
  terminal left in its directory.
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
  `trusted_config` after checking it still matches the file, and a file with any
  other hash is untrusted again. A workspace whose `pr` is nonzero (a pull
  request checkout, or one that opened a pull request) is not covered by its
  project's trust: its files and the scripts its commands run may come from
  someone else, so its hash is recorded in the workspace's own `trusted_config`
  and counts for that workspace alone.
  `RunSetup` and `StartService` refuse an untrusted file with `ErrUntrusted`.
- **Ports.** A workspace with services gets a block of ten ports, the lowest
  from 41000 no other active workspace has, kept in `port_base`. A restored
  workspace keeps its block unless another active workspace has taken it, and
  then gets the lowest free one. Its services take the block's ports in name order.
- **Environment.** Setup and services run with `WADA_WORKSPACE` (the workspace
  ID), `WADA_PROJECT_ROOT` (the project's root, where the main checkout's
  untracked files are); when the workspace has a services port block they also
  get `WADA_PORT` (the block's first port) and `WADA_PORT_<NAME>` for each
  service (upper case, other characters as `_`); a service also gets `PORT`.
- **Terminals.** Each runs in a detached backend terminal with `command`, `env`
  and `role`: the shell runs the command, as a login shell for bash, zsh, fish
  and ksh, and the terminal exits with it. Setup is the commands joined with
  `&&`, role `setup`. A service has role `service:<name>`. Concurrent starts
  share the running terminal for that directory and role.
- **Run to the end.** `workspaces.Service.RunSetup` runs a trusted setup with the
  user's shell in the backend process, waits up to ten minutes and returns its
  output; the Chief Agent's `create_workspace` does so before it returns, and
  reports setup as run with its output's end, failed with it, not trusted, or
  none when the project has no `wada.json` or it has no setup.
- **Teardown.** When archiving will remove an owned worktree, the initial
  uncommitted-files check (unless `force`) happens before anything is stopped.
  Once archiving stops the workspace's turns and terminals (as above), a trusted
  teardown runs in the backend with the same shell and environment; one that
  fails refuses the archive with its output, unless `force`. An untrusted or
  unparsable teardown is skipped. Unsaved work is counted again after teardown,
  and the worktree is removed only when nothing would be lost, or with `force`.
  A refusal that comes after the work was stopped says so: the workspace stays
  active, but its turns and terminals no longer run.
- `Config` returns the file's state: found, hash, trusted and a parse error;
  when parsed, the setup with the last setup terminal in the workspace's
  directory, and each service with its port and last terminal. `StopService`
  kills a running service's terminal. Archiving a workspace kills its
  terminals, services included, and once it is archived removes every terminal
  left in its directory, such as an exited setup or teardown.

## Terminals

`terminal.ServiceKey`, provided by the backend plugin and backed by
`internal/backend/terminal`, lists, creates, attaches to and kills detached PTY
terminals. `terminal.Updated` is emitted on the UI thread when a terminal is
created, resized, exits or is killed. Terminal create requests carry name,
directory, shell and size through the contract; the backend's internal terminal
request additionally supports `command`, `env` and `role` for workspace setup
and services.

A supervisor owns a lazily spawned detached worker process, started as
`<app> --terminal-worker --data-dir <DataDir>` or reconnected to through
`<DataDir>/terminal-worker/worker.json` (endpoint, secret, PID, version and
start time, written with `privatefile`). The worker listens on a local Unix
socket (mode 0600) or Windows named pipe, authenticates connections with the
random secret, and keeps terminals and their headless VT buffers alive
independently of the desktop process. The host constructs the supervisor with
`KeepOnClose: true`: closing the app drops its IPC connection and local
attachments but leaves the worker and its PTYs running; a later backend
reconnects to the same worker. Ping, list, capture and attach requests may be
retried after a dropped connection; state-changing calls report an unknown
outcome instead.

Creating a terminal starts the requested shell (default `$SHELL`, else zsh or
sh; on Windows `%COMSPEC%`, else cmd.exe) in the directory (home when empty)
with normalized size (default 80×24, capped at 1000×500). A `command` runs
through the shell, as a login shell for bash, zsh, fish and ksh, and the terminal
ends with it; `env` entries are added to the process environment. Attach returns
the current VT snapshot and an output stream ordered after it; a subscriber that
falls behind loses output and receives a nil chunk, then must attach again for a
fresh snapshot. The worker queues at most 256 input chunks per terminal, rejects
input when the terminal is not reading or has exited, broadcasts state updates,
and on kill closes the PTY and drops the terminal.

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

`CreateSchedule` and `UpdateSchedule` require a prompt, exactly one of `cron`
or `every`, and a mode of empty, `ask` or `full`; a heartbeat cannot name a
directory, workspace or profile. A missing name becomes the prompt's first
line.

A run is never retried: a busy run is recorded as `skipped` with its error, a
failed create or send as `failed` with its error, and the schedule waits for
its next time. Runs missed while the app was not running are not caught up one
by one: a `cron` schedule's next time is its first after the backend starts. An
`every` schedule keeps its stored next run time and runs once at startup if
that time passed while the app was not running. `Schedules`, `CreateSchedule`,
`UpdateSchedule`, `DeleteSchedule` and `RunSchedule` manage them; `RunSchedule`
runs one now, paused or not, unless it is already running, without moving its
next time. Every change and every run's outcome (`lastRun`, `lastStatus`,
`lastError`, `lastSession`) is reported as a schedule event, and a deletion one
with `removed`. The backend tracks whether a turn is going from its turn state.

## Providers and project resources

Settings → Providers lists backend providers and their configured credential
source, starts API-key or browser/device-code login (with prompts, URLs and
device-code notices), and logs out. Awaited login prompts and browser/device-code
notices are presented through native controls. Secrets are entered in password
fields, stored by PiG under `<DataDir>/pig/agent/`, and excluded from ordinary
settings and error diagnostics. Provider and model changes refresh provider and
composer model lists.

Wada's base engineering instructions are fixed in the embedded runtime, and
scoped instructions append in the `wada.system` prompt section. The engine
installs only its own durable extensions — PiG's built-in coding tools,
`durable/codemode`, `wada.system`, `wada.approvals` and, on top-level
conversations, `wada.chief` — so ambient extensions, AGENTS.md/CLAUDE.md
context files, project prompt templates and automatic skills are not loaded.
Skill discovery creates temporary SDK services with `ProjectTrusted: false` and
uses the SDK's `DefaultResourceLoader` with context files, extensions, themes,
prompt templates and automatic skill discovery disabled, adding the work
folder's `.agents/skills` and `<DataDir>/pig/agent/skills`; it also returns
Wada's built-in orchestration skills (`handoff`, `committee`, `advisor`,
`miniapp`). Selected skill references are checked against that catalog
(built-in IDs or discovered skill files) before their content is attached to a
message in `<skill name="...">` sections; a removed or unknown skill fails the
send with `ErrNotSent`. Mentions use local file reads; absolute paths, traversal
and symlinks leaving the project are refused, and reads accept regular files up
to 8 MiB.
Git projects use Git's tracked/untracked, non-ignored file list. Other folders are
walked excluding `.git`, `node_modules` and `.cache`, up to 25,000 files; file
search offers what that walk found. File suggestion indexes retain four
roots. A change to the root modification time or expiry of a one-second
lease triggers a fresh listing on the next query. Nested edits and ignore
rule changes can take up to that lease to appear. Search checks containment
for every returned path. File reads and baseline capture bypass the index.

## File changes

Before tool calls whose kind is `ToolEdit` or `ToolShell`, Wada records the
affected bytes and compares them after execution to identify changes:
single-file `write`/`edit` calls snapshot their path, and other edit/shell
calls snapshot the workspace. Mutating calls serialize per Git repository (or
per directory outside Git) for baseline attribution: a write or edit holds the
lock for the whole call, while other edits and shell commands hold it only for
their before- and after-snapshots. Model streaming, reads, and mutations in
distinct repositories remain concurrent. The SDK executes tool batches
sequentially so a later tool's approval or snapshot cannot block an earlier
execution. Pre-existing edits form the baseline rather than counting as agent
changes. Baselines persist across launches. The separate uncommitted Git view
remains local.

Snapshots skip files that are not regular, larger than 8 MiB, or resolve outside
the folder through a symlink. A previously tracked file that becomes untrackable
is listed as modified without a diff; a file skipped both before and after is
not listed. A project workspace over 128 MiB, a non-Git walk that stops at
25,000 files, or a failed read marks session changes unavailable, while the
permitted tool action can still execute. Git ignores apply to workspace
snapshots. Session diffs compare tracked baselines with the current files;
subsequent external edits to those same files are reflected too. This is change
tracking, not filesystem isolation. Session and worktree diffs share
`internal/gitdiff`. It counts added and removed lines inside Git hunks,
including content that resembles a file header. A preview reads at most 256 KiB
plus one byte of an untracked file; a NUL in the preview marks it binary.

## Code Mode

The embedded PiG runtime installs `durable/codemode` over a shared QuickJS-in-WASM
`codemode.Sandbox` cached under `<DataDir>/pig/codemode-cache` (set
`WADA_CODEMODE_INTERPRETER=1` to run on wazero's interpreter when Hardened
Runtime lacks unsigned executable memory). `codemode` itself is classified as
`ToolRead` because the VM has no host I/O; every nested tool call runs as a
durable tool task and is gated individually by `beforeTool`.

## Mini-Apps

Workspace mini-apps are stored in `wada.db`'s `mini_apps` table and scoped to a
workspace. Headless validation and patch merging live in
`internal/backend/miniapps` using pure-Go `github.com/xleotranx/hako/openui`.
The backend plugin provides list, get, upsert, set-state, delete and query
operations through `miniapps.ServiceKey` and emits `miniapps.Updated` and
`miniapps.OpenRequested`; the UI `miniapps` plugin listens and renders panes.
Query tools are `workspace.info`, `workspace.files`, `workspace.sessions`,
`workspace.services` and `workspace.read_file`. Agent tools `app_list` and
`app_get` are read-only; `app_create` and `app_update` emit an app-updated event
(and `app_create` with `open` or `app_open` emits an app-open event). Agent
mini-app tools act on the conversation's active workspace and refuse the Inbox.
The built-in `/miniapp` skill documents Hako OpenUI Lang syntax and components.

## Message Search and Session Inspection

`<DataDir>/search.sqlite` is a derived, rebuildable SQLite FTS5 index in
`internal/backend/search`, using `internal/store` for SQLite setup. Committed
user and assistant text is indexed asynchronously after turns finish and on
rename, purged on session deletion, and existing sessions are indexed in the
background at backend startup. A companion `entries_index` table maps each
session's rows to their FTS rowids and content digests, so replacing a session
only writes changed entries. `SearchMessages` serves human queries (sanitized
into quoted prefix tokens). Agent tool `history_search` provides `session`,
`workspace`, and `all` recall, while `history_read` reads entries from a
session by optional entry IDs and limit. `InspectSession` returns a read-only
diagnostic snapshot of assembled context messages, per-message token estimates,
direct and callable Code Mode tools, resolved config provenance, live durable
tasks, and a count of pending approvals.

## Scoped Configuration Cascade

`wada.db`'s `scoped_config` table stores entries resolved by
`internal/backend/config` across `global → project → workspace → session` with
`override`, `append`, and `disable` modes; `append` is only for `instructions`
and `disabled_tools`. Keys are `instructions`, `model_default`, `mode_default`,
`tool_policy`, `disabled_tools`, and `codemode`. The host exposes effective,
set and clear operations (`EffectiveConfig`, `SetScopedConfig`,
`ClearScopedConfig`), and Settings → Agent Defaults edits the global, project
and workspace scopes. PiG reads resolved instructions dynamically in the
`wada.system` prompt section, applies default model and mode on conversation
creation, and enforces `disabled_tools`, `tool_policy`, and `codemode` toggles
in `beforeTool` (a config load error blocks tool execution; a child's fixed
policy takes precedence over scoped `tool_policy`).

## Local Port Forwarding

`internal/backend/ports` tracks authorized localhost port forwards in memory (at
most 50). `OpenPort` marks a forward as a trusted workspace service only when a
trusted, parseable `wada.json` maps that service to that port; agent `ports_open`
records untrusted workspace forwards. `ports.ServiceKey`'s `ForwardService` opens
or reuses a forward and binds a loopback listener on `127.0.0.1` that pumps TCP
connections to the target port. The backend plugin ties each listener to its
lifetime and closes it when the forward disappears, the backend stops, or its
plugin lifetime ends. Agent tools `ports_list`, `ports_open`, and `ports_close`
act on the calling conversation's active workspace.
