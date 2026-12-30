# Working in Wada

A **project** is a folder on this computer. A **workspace** is a working directory
for that project. Each project has a workspace for its main folder. Git projects
can also have workspaces in new or existing worktrees. Chats and terminals in a
workspace share its files. The backend keeps the project and workspace records in
its local store.

## Add a project and start work

1. Choose **File → Add Project…** (⌘O) and pick a folder with the system folder
   picker.
2. Use the project's main workspace to work in the original checkout. To isolate
   a task, choose **File → New Workspace…** (⇧⌘N).
3. Choose a new branch from a base ref, check out a branch or pull request, or
   open an existing worktree. Open the workspace to start a chat there. Chats
   started without a selected folder use the Inbox.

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

**File → Commit…** and **File → Create Pull Request…** open drafts you can edit
before confirming. Creating a pull request requires `gh` authentication for the
repository's host and pushes the branch before creating the PR.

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

Review the commands in the Workspace section before trusting the file. Trust is
recorded per project for the file's exact contents. Editing the file requires
trust again. Wada gives each workspace with services a block of ten ports and
passes the assigned service port in `PORT`. The service command must use that
port. Start and stop services from the Workspace section.

New worktrees can run setup as part of creation once trusted. Setup can also be
launched from the Workspace section. An optional trusted `teardown` command runs
before Wada removes its worktree during archive. See the
[wada.json reference](design/agent-contract.md#wadajson) for the remaining fields
and environment variables.

You can ask the agent to use `workspace_preview` to open a path, read visible
text, or click a uniquely labeled button outside forms in a running, trusted
service in its workspace. Each request requires **Allow once** in the desktop.
Keep the requesting workspace selected to see the request.

## Archive and restore

Use **File → Archive Workspace…** to archive a worktree workspace. Archiving a
Wada-owned worktree checks for uncommitted files and teardown errors before
removing its checkout. The conversation history and the branch, with its commits,
remain available. Archiving an existing worktree leaves its checkout on disk. To
archive the project's main workspace, choose **Remove “name”…** for the project in
the tab strip's workspace switcher; it asks first and archives the project.

Use **File → Restore Workspace…** to make an archived workspace active again.
Wada recreates an owned worktree from its branch at the recorded path.

New worktrees are created under the app's `<DataDir>/worktrees`. New branches use
the `wada/` prefix by default; set `WADA_BRANCH_PREFIX` to change it, or use an
empty value to omit it. Changes to the worktree directory and branch prefix
apply when creating new checkouts and branches.
