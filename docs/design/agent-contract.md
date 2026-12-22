# Agent contract

`internal/contract/agent` declares Wada's backend-neutral services and events.
`internal/plugins/daemon` implements the desktop side by connecting over WebSocket RPC
(`internal/client` + `internal/protocol`) to the headless `wadad` daemon
(`internal/daemon/server` + `internal/daemon/pig`), which embeds PiG v0.9.5 through
its public Go SDK. PiG types never leave `internal/daemon/pig`; the kit and UI
plugins have no PiG dependency.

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
| `FilesKey` | Project file and folder lookup on the daemon host, plus contained file reads |
| `EditorKey` | Search, open and save UTF-8 text files in an active workspace, using revision checks |
| `SkillsKey` | Skills discovered by PiG for the conversation's project |
| `RewindKey` | Fork before a selected user message, retaining the original conversation and files |
| `ChangesKey` | Session file changes against contents before the agent touched them |
| `HarnessesKey` | Available embedded and external coding CLI harnesses (PiG, Claude Code, Codex, Pi, ACP) |
| `ProfilesKey` | Agent profiles for an agent starting in a folder: the user's and the folder's `wada.json` ones (`Profiles`) |
| `SchedulesKey` | The backend's schedules and heartbeats: list, create, update (pausing is an update), delete and run now; `ScheduleUpdated` carries each change, run and removal |
| `WorkersKey` | Supervised external worker metadata and status filtered by parent session |
| `WorktreesKey` | Authenticated `gh` PR status of a directory's branch (`PRStatus`) |
| `WorkspacesKey` | The daemon's projects and their workspaces: list, add (restoring an archived one), rename and archive; create, archive and restore worktree workspaces; a project's refs; a workspace's changes against its base; its `wada.json` (`Config`, `TrustConfig`, `RunSetup`, `StartService`, `StopService`). An archive refused for unsaved work fails with `ErrWorkUnsaved`, and running an untrusted `wada.json` with `ErrUntrusted`. |

The daemon plugin also provides `terminal.ServiceKey` for detached PTY streams,
`ports.ServiceKey` for authorized localhost port forwarding, and
`browser.PreviewKey` for [local agent preview requests](#agent-preview-requests).

`Events` carries immutable ordered batches on the UI thread. Batches containing
only text starts, deltas and ends use `Scope.PostBackground`. Every listener
showing a change must invalidate the window or have a frame scheduled.
All other batches use `Scope.PostQuiet` with a bounded fallback redraw.
`StatusChanged` describes startup/readiness/failure, `ModelsChanged` invalidates
the provider/model catalog, and `WorkerUpdated` announces supervised worker
status transitions, and `WorkspaceUpdated` carries a project or workspace that was
added or changed. Consumers depend on these declarations, not the SDK.

## Ownership and storage

The daemon plugin requires `shell.HostKey`. On activation, if the `active-host`
setting names a saved remote profile in `<DataDir>/hosts.json`, it dials that
remote `wadad` host via `client.DialHost` (using direct WebSocket, Noise NK E2EE
relay, or `ssh://` through `wadad --stdio-bridge` on the host); otherwise it attaches to an already running local `wadad` instance (via
`wadad.pid` and `local-credential`), or spawns a detached
`os.Executable() --daemon --desktop-managed` worker inside `<DataDir>` and
reconnects automatically if the WebSocket drops, except after the daemon or
relay refused its credentials, which it reports instead. One `wadad` serves a data
directory at a time: it holds an exclusive lock on `<DataDir>/wadad.lock` for its
whole run, so a replacement waits until the daemon it replaces has shut down and
removed its runtime files. `wadad.db` tracks server identity,
startup epoch, idempotent creation/delivery receipts, sequenced timeline events, and
projects, workspaces and schedules. The daemon applies numbered SQLite
migrations through schema 7 and rejects newer schemas.
The timeline is for catch-up only: it keeps the current and previous epochs, the
last 20000 events of each session per epoch, and nothing for deleted sessions.
A read with a nonzero epoch seeks past the (epoch, sequence) pair in the
session index. A single SQLite statement reserves a new delivery or reopens
a rejected one with the same request hash. Pending, accepted and unknown
receipts cannot be reclaimed.

A conversation on an external CLI harness (Claude Code, Codex, Pi, ACP) receives
text. The daemon expands selected skills into the prompt and rejects attached
files. Its model configuration comes from the harness, and its mode is set
when the conversation starts.

Pi 1.1.0 or later runs as a long-lived `pi --mode rpc --no-session` process in
the conversation's workspace, using Pi's model and authentication settings.
Wada checks that its extension has registered the readiness command before
sending any prompts. A stop requested during prompt preparation stays pending
until Pi starts the run, then Wada sends the abort. Wada keeps the transcript
and Pi keeps its turn context in memory. Managed Pi sessions load the Wada
bridge and Pi's built-in MCP extension. Custom extensions can start runs
independently of the RPC prompt, so Wada disables extension discovery and rejects
custom extension flags in Pi launch options. In ask mode, the bridge requests
approval for tools beyond Pi's `read`, `grep`, `find`, and `ls`. The approval shows the command, path,
or tool arguments and offers a one-time grant or denial. Full mode runs tools
without Wada approvals.

Ordinary chats use PiG's built-in coding tools
(`read`, `bash`, `edit`, `write`, `grep`, `find`, `ls`) and, on top-level
conversations, Chief Agent orchestration tools (`list_providers`, `list_profiles`, `create_workspace`,
`list_workspaces`, `archive_workspace`, `spawn_agent`, `send_agent`, `wait_agent`,
`inspect_agent_diff`, `stop_agent`, and `workspace_preview`) with Wada's
engineering system prompt. The
workspace tools act on the conversation's own project and refuse the inbox.
`spawn_agent` runs a worker in the conversation's folder, a folder inside it
(`directory`), or a workspace of the same project (`workspace_id`). `stop_agent`
ends a worker's turn and, for an external worker, its process; the worker and
its transcript stay for review, and its workspace stays in place. Deleting the
worker's session, or the conversation, removes it.

External workers get the same tools over MCP. The orchestrator serves a
streamable-HTTP MCP server (`internal/daemon/mcp`) on a free loopback port,
apart from wadad's own listener, and gives each worker its own bearer token
when it starts: Claude Code through an `--mcp-config` file only the user
can read, removed when the process ends, Codex through
`-c mcp_servers.wada.*` with the token in `WADA_MCP_TOKEN`, Pi through a private
session extension and configuration removed when its process ends, and an ACP
agent through `session/new`'s `mcpServers` when its `initialize` says it takes
HTTP servers. A worker calls the tools as itself: its folder is the conversation's
folder, what it spawns is its own child, and its children run in ask mode
unless it runs without approvals. In Ask mode, Wada's MCP server allows reads
and searches immediately. Other calls wait for a one-time decision in the
parent conversation, or the worker conversation for a standalone worker.
The decision applies to that call's exact arguments. Ending the turn or
disconnecting the MCP request clears the approval. Stopping a worker also
revokes its token and stops its children. The server answers each request with
one JSON response and opens no event stream.

The host registry, user profiles, daemon keypair, runtime credentials, PID record and
terminal worker metadata use `internal/privatefile`. It sets mode 0600 on a
temporary file in the destination directory, writes, syncs and closes it,
then renames it over the destination.

### Agent profiles

An agent profile is a named way to start a coding agent: its harness
(`provider`, empty or `pig` for the embedded agent), `mode` and
`instructions`. The user's are in `<DataDir>/agents.json`; a project's are
under `"agents"` in the `wada.json` of the folder the agent starts in, and
take the place of the user's of the same name. Both map a name to
`{"provider", "mode", "description", "instructions"}`. `agent.profiles.list`
lists them for a folder. `CreateSessionRequest.Profile` starts a conversation
as one: its harness and mode unless the request gives its own, and its
instructions at the start of the first message, separated by `---`. Chief's
`list_profiles` lists them and `spawn_agent` takes `profile` for an external
harness's profile; a profile's `full` mode still applies only when the
spawning conversation works without approvals. Nothing in a profile runs
commands, so a `wada.json`'s profiles need no trust.
New conversations without a folder use `<DataDir>/workspaces/inbox`; existing
conversation directories remain as recorded. The daemon's PiG storage root is `<DataDir>/pig`:

- `agent/`: SDK configuration and provider credentials, including `auth.json`;
- `durable.sqlite`: PiG's durable store — each conversation's messages, tasks, live
  run state and pending approvals, Wada's root index of conversation IDs, and a
  per-conversation metadata document with session identity, title, folder, access
  mode, parent and child policy, allowed tools and attachment display metadata;
- `baselines/`: lazy on-disk original file contents used by session diffs.

The origin is `pig <absolute storage root>`. Session IDs are meaningful only within
that origin. Each daemon keeps its own projects and workspaces; the app's copy of them starts over when the origin changes. The plugin reads
only its own session records; it does not import another backend's history.

The engine runs one durable harness over the shared model/auth runtime and loads
every conversation the root index lists when it starts. Each conversation is an
durable conversation document plus its Wada metadata document; a turn's busy state
is that document's live state, not a field in memory, so a message sent to a
running conversation is a follow-up or steer submission and an abort is the
conversation's own abort. Approvals are recorded in the durable store as pending
requests with a decision signal, so they survive a daemon restart and are dropped
for conversations whose task is no longer running.

Reopening reads the durable documents and restores Wada's identity, model,
thinking level, access mode and attachment metadata. Closing the desktop window
leaves active `wadad` runs intact. Desktop chat refreshes pending tool approvals
through `agent.approvals.pending` when it opens or reconnects to a conversation,
and asks `agent.session.running` whether a turn has started and not ended, which
`wadad` answers from the turn events it has sent; a conversation opened mid-turn
then steers that turn rather than sending a new message. The tabs ask the same,
with pending questions, for every conversation tab. The mode picker asks
`agent.session.mode` for the mode the conversation's next message runs in
unless the message selects another: PiG's is its stored access mode, and an
external worker's is empty. A conversation the backend doesn't have is
`not_found`.
**Restart Daemon** restarts an attached
desktop-managed daemon and creates a new connection generation; generations increase
across plugin activations. Old services return `ErrNotConnected`.

Plugin UI state stays on the UI thread; daemon RPC and PiG state are synchronized in
`wadad` and `internal/client`. Blocking service methods run off the UI thread through
`kernel.Go`, while the desktop plugin's WebSocket reconnect and event loop runs in
`Scope.Spawn` with no bare goroutines inside `internal/plugins/daemon`. Events use
bounded backpressure: at most 64 events or 256 KiB per batch, collected for at most
1/60 second, with one UI batch in flight.

## Transcript reads

`agent.session.messages.page` delivers transcript messages in pages bounded by
encoded bytes. A message that exceeds one page is delivered as base64 JSON
fragments, with a revision that rejects a continuation if that message changed.
PiG keeps the eight most recently used transcript projections in memory.
A cold read scans the durable entries in ascending pages. Later reads start
after the last projected entry. The projection also counts user prompts and
accumulates assistant cost. PiG remains the durable source of truth.

A first-page request may include the last response's `epoch` and a `prefix`
message count. A matching nonempty epoch confirms an immutable prefix, and
the page starts after it. A different or empty epoch means a complete read.
Continuation indexes are absolute. Clients reject an epoch change during
pagination. The fragment revision remains independent of the epoch.
A result updating a previously published tool call gets a new epoch and a
copy of the affected data. Eviction and daemon restart also reset the epoch.
External worker transcripts use full reads.

The desktop daemon plugin retains nine recent immutable histories per
connection. Chat uses the optional `agent.MessageReader` revision to detect
an unchanged transcript. The web client keeps eight histories per connection
and shows a cached conversation immediately on selection. History loads
independently of worker, file change and interaction requests. The web client groups active
workspaces by project in one pass, matching sessions by workspace ID and
then directory. The CLI accepts interspersed flags up to a standalone
`--` and treats everything following it as positional arguments. `agent.session.messages` supports
legacy readers for transcripts that fit in one reply.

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
External harness workers can't be steered: a steer or a queue to a running worker
is refused, an interrupt aborts its turn first, and a plain send goes to the
harness as it is.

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

`wadad` keeps the record of where the user works in `wadad.db` (schema 7), in
`internal/daemon/workspaces`, read into memory at startup:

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
  isolation TEXT NOT NULL,    -- "project", "worktree" (wadad made it) or "existing"
  dir       TEXT NOT NULL,    -- where agents and terminals run
  title     TEXT NOT NULL,    -- the user's; '' shows the branch or the project's name
  created   INTEGER NOT NULL,
  archived  INTEGER NOT NULL,
  worktree_root TEXT NOT NULL DEFAULT '', -- the checkout dir is in, for a worktree
  owned     INTEGER NOT NULL DEFAULT 0,   -- wadad made worktree_root and removes it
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
- Every change is written before it applies in memory, then announced to every
  all-sessions subscription as a `workspace_updated` event carrying the project or
  workspace. These events are not kept in the timeline: a client lists the record
  again when it connects.
- `workspace.project.folders` suggests up to eight matching directory paths on
  the daemon host from an absolute path prefix. A trailing separator lists
  children. Suggestions skip hidden folders unless the name prefix starts with
  a dot.
- `workspace.project.add` requires an absolute path to an existing directory on
  the daemon host. It returns the active project and workspace at that root,
  restores the most recently archived pair there, or creates a new pair.
  `workspace.project.archive` archives a project and its workspaces; their
  conversations stay with the backend. `workspace.projects.list`,
  `workspace.project.rename`, `workspace.list` and `workspace.rename` complete the
  set. A missing or archived project or workspace is `not_found`.
- Every session the server returns names its workspace (`workspace`). A session in
  a directory no workspace was ever at gets a project there as it is returned, so
  conversations started by the CLI or another client join the record. A failed add
  leaves the session unplaced.
- `agent.session.create`, `agent.sessions.list` and `terminal.create` take
  `workspace` instead of `directory`: it must name an active workspace, and a
  directory given as well must be that workspace's. Terminals report the active
  workspace at their directory.

Worktree workspaces are made by `workspaces.Service` with `worktree.Manager.Add`:

- `workspace.create` (under a creation receipt) takes a project and an isolation.
  `worktree` fetches `origin`, then makes a worktree under the daemon's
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
  The daemon's `--branch-prefix` or `WADA_BRANCH_PREFIX` applies to new branches
  and local PR copies. It defaults to `wada/` and accepts an empty value.
  `existing` records a worktree already on disk. A project inside a repository
  gets the same subfolder of the worktree. A worktree whose recording fails is
  removed again.
- `workspace.archive` refuses a project's own workspace. For a worktree wadad
  made that no other active workspace uses, it counts uncommitted files, untracked
  ones included, refuses with `conflict` while there are any unless `force`, then
  removes the worktree. The branch stays with its commits, so they need no push
  first. It then aborts the
  conversations and kills the terminals in the directory.
- `workspace.restore` makes an archived workspace active again, recreating a
  worktree wadad made at its recorded location and from its branch.
- `workspace.refs` lists a project's default ref, local and remote branches, open
  pull requests (through `gh`) and worktrees; `workspace.changes` diffs a
  workspace against the merge base with its base ref, untracked files included.

### Agent preview requests

The Chief `workspace_preview` tool accepts a service name and an action
(`open`, `read`, or `click`). It resolves the service within the calling
conversation's active workspace. The service must be trusted and running
through Wada. `open` takes a relative path, and `click` takes the exact text
of a visible, unique button outside forms.

The local desktop polls `preview.pending` for the selected workspace. It
uses `preview.claim` after a user chooses **Allow once** or **Decline**.
Before allowing the request, the daemon checks that the preview is still
running. The desktop returns the action result in `preview.reply` on the
connection that claimed it. A request expires after 90 seconds. Read and
click check the preview's origin in the page before acting.

### Workspace file editor

`workspace.files.find` searches relative paths in an active workspace named by
ID. `workspace.file.open` returns UTF-8 text and a revision of the original
bytes. `workspace.file.save` takes the path, edited text, and opened revision.
It returns a new revision or `conflict` if the file changed on disk. Desktop
and web keep the draft after a failed save.

The daemon confines file access to the workspace directory and accepts regular
files up to 256 KiB. The editor uses slash-separated relative paths, refuses
symbolic links and Git metadata, and preserves CRLF in files that used it
consistently. Saves replace the file in its parent directory.

### Names, commits and pull requests

The daemon asks the embedded runtime for short text through
`Backend.Generate` (PiG's `CompleteSimple`, outside any conversation). A name
is asked of the model of the conversation whose message it comes from. A
draft is asked of the model of the workspace's most recently updated
conversation that has one, or, when the workspace has none (as when a chief's
workers did its work), of the most recently updated conversation anywhere.
When there is no such model, or the runtime doesn't know it, the runtime's
default model is asked.

- **Names.** A worktree workspace made to branch off without a slug or title
  waits to be named (`auto_name`). After the first message sent in its directory
  is accepted, the server asks the model for a title and a branch name in the
  background. The workspace takes the title and renames an unpublished branch,
  keeping its original prefix even if the daemon's setting has changed. It
  attempts automatic naming once.
- **Commits.** `workspace.commit.draft` has the model write a message from
  `git status` and `git diff HEAD`; `workspace.commit` commits everything,
  untracked files included, and returns the hash.
- **Pull requests.** `workspace.pr.draft` has the model write a title and a
  Markdown body from the commits since the base and their diff stat;
  `workspace.pr.create` pushes the branch and opens the pull request with `gh`
  against the base's branch, and records its number as the workspace's `pr`.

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
  `workspace.trust` records the hash the user was shown as the project's
  `trusted_config`, and a file with any other hash is untrusted again. A
  workspace that checks out a pull request is not covered by its project's
  trust: its files and the scripts its commands run come from the pull
  request, so its hash is recorded in the workspace's own `trusted_config`
  and counts for that workspace alone.
  `workspace.setup` and `workspace.service.start` refuse an untrusted file with
  `conflict`.
- **Ports.** A workspace with services gets a block of ten ports, the lowest
  from 41000 no other active workspace has, kept in `port_base`. A restored
  workspace keeps its block unless another active workspace has taken it, and
  then gets the lowest free one. Its services take the block's ports in name order.
- **Environment.** Setup and services run with `WADA_WORKSPACE`,
  `WADA_PROJECT_ROOT` (the project's root, where the main checkout's untracked
  files are), `WADA_PORT` (the block's first port) and `WADA_PORT_<NAME>` for each
  service (upper case, other characters as `_`); a service also gets `PORT`.
- **Terminals.** Each runs in a terminal of the daemon's
  (`terminal.create` with `command`, `env` and `role`): the shell runs the
  command, as a login shell for bash, zsh, fish and ksh, and the terminal exits
  with it. Setup is the commands joined with `&&`, role `setup`. A service has
  role `service:<name>`. Concurrent starts share the running terminal for that
  directory and role.
- **Run to the end.** `workspaces.Service.RunSetup` runs a trusted setup with the
  user's shell in the daemon itself, waits up to ten minutes and returns its
  output; the Chief Agent's `create_workspace` does so before it returns, and
  reports setup as run with its output's end, failed with it, not trusted, or
  none when the project has no `wada.json` or it has no setup.
- **Teardown.** Archiving first stops what runs in the workspace: its
  conversations' turns, its child workers, and its terminals, services included.
  A failed stop leaves the workspace active. Then, before it
  removes a worktree wadad made, a trusted teardown runs the same way; one that
  fails refuses the archive with `conflict` and its output, unless `force`. An
  untrusted teardown is skipped. Unsaved work is counted again after teardown,
  and the worktree is removed only when nothing would be lost, or with `force`.
  A refusal that comes after the work was stopped says so: the workspace stays
  active, but its turns and terminals no longer run.
- `workspace.config` returns the file's state: found, hash, trusted, a parse
  error, the setup with the last setup terminal in the workspace's directory, and
  each service with its port and last terminal. `workspace.service.stop` kills a
  running service's terminal. Archiving a workspace kills its terminals,
  services included, and once it is archived removes every terminal left in its
  directory, such as an exited setup or teardown.

## Schedules and heartbeats

`internal/daemon/schedules` keeps prompts that run on a schedule, in
`wadad.db`'s `schedules` table (schema 6: an `id` and the schedule as JSON),
and runs them from the daemon in its local time. A schedule runs on `cron`
(five fields, or `@hourly`, `@daily`, `@weekly`, `@monthly`; both day fields
restricted match either) or `every` (a Go duration, at least a minute).
Cron searches forward in elapsed time. Skipped local minutes never match
and both occurrences of a repeated minute can match.

- A **heartbeat** has a `session`: each run sends the prompt to that
  conversation, and is skipped while its turn is going.
- Otherwise each run starts a conversation in `workspace` or `directory`
  (empty: the inbox), on `provider` or as `profile`, in `mode`, titled with the
  schedule's name and the time, and is skipped while the last run's turn is
  still going.

A run is never retried: a failed create or send is recorded as `failed` with
its error, and the schedule waits for its next time. Runs missed while the
daemon was down are not caught up one by one: a `cron` schedule's next time is
its first after the daemon starts. An `every` schedule keeps its stored next
run time and runs once at startup if that time passed while the daemon was down. `schedules.list|create|update|delete|run` manage them;
`schedules.run` runs one now, paused or not, without moving its next time.
Every change and every run's outcome (`lastRun`, `lastStatus`, `lastError`,
`lastSession`) is a `schedule_updated` event, and a deletion one with
`removed`. The server knows a turn is going from the turn events it passes on.

## Providers and project resources

Settings → Providers lists daemon providers and their configured credential source
via `agent.providers.list`, `agent.provider.login.*` (streaming `provider_auth`
prompts/URL/device-code notices), and `agent.provider.logout`. Awaited login prompts
and browser/device-code notices are presented through native controls. Secrets are
entered in password fields, stored by PiG under `<DataDir>/pig/agent/`, and excluded
from ordinary settings and error diagnostics. Daemon catalog notices refresh
provider and composer model lists.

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
`internal/daemon/patch`. It counts added and removed lines inside Git hunks,
including content that resembles a file header. The worker reads at most
256 KiB plus one byte of an untracked file for a preview. A NUL in the
preview marks it as binary.

## Code Mode

The embedded PiG runtime installs `durable/codemode` over a shared QuickJS-in-WASM
`codemode.Sandbox` cached under `<DataDir>/pig/codemode-cache` (set
`WADA_CODEMODE_INTERPRETER=1` to run on wazero's interpreter when Hardened
Runtime lacks unsigned executable memory). `codemode` itself is classified as
`ToolRead` because the VM has no host I/O; every nested tool call runs as a
durable tool task and is gated individually by `beforeTool`.

## Mini-Apps

Workspace mini-apps are stored in `wadad.db`'s `mini_apps` table (schema 8).
Headless validation and patch merging live in `internal/daemon/miniapps` using
pure-Go `github.com/xleotranx/hako/openui`, keeping `cmd/wadad` free of `mygo`.
RPCs are `app.list`, `app.get`, `app.upsert`, `app.set_state`, `app.delete`, and
`app.query`. Agent tools `app_list` and `app_get` are read-only; `app_create`
and `app_update` emit `app_updated` (and `app_create` with `open` or `app_open`
emits `app_open`). The built-in `/miniapp`
skill documents Hako OpenUI Lang syntax and components.

## Message Search and Session Inspection

`<DataDir>/search.sqlite` is a derived, rebuildable SQLite FTS5 index opened via
`internal/store`. Committed user and assistant text is indexed asynchronously
after turns finish and on rename, and purged on session deletion. `search.messages` serves
human queries (sanitized into quoted prefix tokens). Agent tool `history_search`
provides `session`, `workspace`, and `all` recall, while `history_read` reads
entries from a session by entry ID and limit.
`session.inspect` returns a read-only diagnostic snapshot of assembled context
messages, per-message token estimates, direct and Code Mode tools, resolved
config provenance, live durable tasks, and pending approvals.

## Scoped Configuration Cascade

`wadad.db`'s `scoped_config` table (schema 9) stores overrides resolved by
`internal/daemon/config` across `global → project → workspace → session` with
`override`, `append`, and `disable` modes. RPCs are `config.effective`,
`config.set`, and `config.clear` (CLI: `wada config get|set|clear`). PiG reads
resolved instructions dynamically in the `wada.system` prompt section, applies
default model and mode on conversation creation, and enforces `disabled_tools`,
`tool_policy`, and `codemode` toggles in `beforeTool`. When spawning external
CLI workers (Claude Code, Codex, Pi), the orchestrator also resolves effective
`mcp_servers` and forwards them as extra MCP server entries alongside Wada's
own Chief MCP server.

## Tunneled Service Previews

`internal/daemon/ports` tracks authorized localhost port forwards (at most 50,
refusing `wadad`'s own listening port). RPCs are `ports.list`, `ports.open`,
`ports.close`, and `ports.http_proxy` (CLI: `wada ports ls|open|close|forward`;
agent tools: `ports_list`, `ports_open`, `ports_close`). Binary proxy frames
(`OpProxyOpen`, `OpProxyData`, `OpProxyClose`, `OpProxyError`, chunked at 64 KiB)
multiplex TCP streams over the authenticated Noise/WS connection while keeping
`wada-relay` stateless and zero-knowledge. `client.StartLocalForward` binds a local loopback listener (`127.0.0.1`) that
pumps connections through those frames. In the Web/PWA client, the service
worker (`web/sw/sw.js`) intercepts `/_preview/<forwardId>/*` requests and
forwards them through the active tab to `ports.http_proxy` over the E2EE
connection.
