# Working in Wada

A **project** is a folder on this computer. A **workspace** is a working directory
for that project. Each project has a workspace for its main folder. Git projects
can also have workspaces in new or existing worktrees. Chats and terminals in a
workspace share its files. Wada is a standalone desktop app; its in-process
backend (`internal/backend/host`) keeps the project and workspace records in its
local `wada.db` store (schema 1).

## Add a project and start work

1. Choose **File → Add Project…** (⌘O) and pick a folder with the system folder
   picker.
2. Use the project's main workspace to work in the original checkout. To isolate
   a task, choose **File → New Workspace…** (⇧⌘N).
3. In New Workspace, choose a new branch from a base ref, check out a branch or
   pull request, or open an existing worktree. Creating the workspace opens a new
   chat in it. A new chat's Workspace picker can also choose any active workspace
   or the Inbox. Chats started without a selected folder use the Inbox at
   `<DataDir>/workspaces/inbox`.

## Review and test

| Action | Where |
| --- | --- |
| Open a terminal | **View → Show Terminal** (⌘J) or **New Terminal** (⇧⌘J) |
| Inspect changes | **View → Show Changes** (⇧⌘D), or the conversation's work panel |
| Edit a workspace file | **File → Workspace Files** (⇧⌘E) |
| Keep chat visible while working | Right-click a Files, Changes, Terminal, or Browser tab and choose **Show Beside Chat** |
| Open an embedded browser | **File → Open Address…** (⇧⌘L), or open a running service from the Workspace section |
| Spawn or inspect workers | The Agents section in the work panel and the Worker Inspector drawer |

The editor accepts regular UTF-8 files up to 256 KiB. Paths are relative to the
workspace. If the file changes on disk before you save, Wada keeps your draft
and reports a conflict. Copy your edits before using **Discard draft** and
**Reload** to get the latest version.

**File → Commit…** (⌥⌘C) and **File → Create Pull Request…** open drafts you can
edit before confirming; the Workspace section has **Commit…** and **Create PR…**
buttons for a worktree. Commit commits every change in the workspace, new files
included. Create Pull Request… is enabled when the workspace has a base ref, and
creating a pull request requires `gh` authentication for the repository's host
and pushes the branch before creating the PR.

## Setup and services

Add a `wada.json` at the workspace's working directory. For example, a Node
project whose development script accepts Vite's `--port` flag can use:

```json
{
  "setup": "npm ci",
  "services": {
    "web": "npm run dev -- --host 127.0.0.1 --port \"$PORT\""
  }
}
```

The work panel's Workspace section shows a `wada.json`'s trust state in a
worktree, or in another workspace when the file has setup or services. Choose
**Review…** there to see its setup, service and teardown commands before
trusting it. Trust records the file's SHA-256 hash: for an ordinary workspace it
covers the project's workspaces, while a workspace that checks out a pull request
keeps its own trust because its files and scripts come from the pull request.
Editing the file changes its hash and requires trust again.

Wada gives each workspace with services a block of ten ports from 41000,
assigning the ports to services in name order. Setup and services run in the
workspace with `WADA_WORKSPACE` and `WADA_PROJECT_ROOT`; one with services also
gets `WADA_PORT` (the block's first port), `WADA_PORT_<NAME>` for each service,
and each service's own `PORT`. The service command must use that port. Start and
stop services from the Workspace section.

After you create a workspace in New Workspace, Wada reads its `wada.json` and,
when it has setup, starts it in a terminal if the file is trusted or asks you to
review and trust it first; a pull request from a fork always asks first and shows
a warning in that prompt. Setup can also be run or rerun from the Workspace
section, whose Output link opens its terminal. An optional trusted `teardown`
runs before Wada removes a worktree it made during archive; a failing teardown or
uncommitted files blocks the archive unless you confirm. See the
[wada.json reference](design/agent-contract.md#wadajson) for the fields and
environment variables.

You can ask the agent to use `workspace_preview` to open a relative path, read
visible text, or click a uniquely labeled button outside forms in a running,
trusted service in its workspace. Requests appear only while that workspace is
selected and expire after 90 seconds. Each requires **Allow once** or **Decline**
in the desktop; clicking matches one visible, enabled button with that exact
label.

## Archive and restore

Use **File → Archive Workspace…** (or the Workspace section's **Archive
workspace…**) to archive a worktree workspace. Archiving stops the workspace's
running turns (including child workers) and kills its terminals. For a worktree
Wada made that no other active workspace uses, Wada checks for uncommitted files,
runs a trusted `teardown` before removal, and removes the checkout. It refuses
uncommitted files or a failed teardown unless you choose **Discard and archive**
in the dialog; the workspace's conversations stay with the backend, and the
branch with its commits remains. Archiving an existing worktree leaves its
checkout on disk. To archive the project's main workspace, choose **Remove
“name”…** for the project in the Spaces switcher in the tab strip; it asks first
and archives the project and its workspaces without changing files on disk.

Use **File → Restore Workspace…** to make an archived workspace active again and
open a new chat in it. Wada recreates an owned worktree from its branch at the
recorded path. An archived existing worktree is reactivated if its checkout is
still on disk. Restore lists archived workspaces of active projects; add an
archived project again first.

New worktrees are created under the app's `<DataDir>/worktrees`. Wada copies
untracked files listed in `.worktreeinclude` from the main checkout into a new
worktree. New branches use the `wada/` prefix by default; set
`WADA_BRANCH_PREFIX` before starting Wada to change it, or use an empty value to
omit it. The branch prefix applies to new branches and local pull-request copies;
restored workspaces return to their recorded paths.
