# Changelog

## Unreleased

- Wada is a standalone desktop app with PiG embedded in-process as the only
  agent. Removed the separate daemon, relay, CLI, web/PWA client, SSH hosts, and
  external CLI harness support.
- Added local projects and workspaces owned by the desktop backend. Worktree
  workspaces support branch and PR checkout, archive and restore, configurable
  storage and branch prefixes, and model-drafted commits and PRs.
- Added workspace Files, Changes, Terminal, and Browser tabs. Desktop can keep
  a pane beside chat.
- Added trusted workspace setup scripts and services with per-workspace ports.
  Agents can request approved browser actions in local workspace services.
- Added agent profiles, supervised embedded PiG workers, Chief tools, and
  in-app schedules and heartbeats.
- Added worktree creation and adoption, schedule editing, dictation, screenshot
  markup, and read-only side chats.

For setup and current workflows, see the [README](README.md) and the
[workspace guide](docs/workspaces.md).
