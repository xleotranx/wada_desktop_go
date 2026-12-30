# Kit dependency maintenance

Wada consumes `github.com/xleotranx/wada-kit` as a tagged Go module. The kit is
maintained in its [own repository](https://github.com/xleotranx/wada-kit), with its
own local checks, tests, docs and releases. Wada owns its app contracts, feature
plugins, embedded PiG backend, storage, branding and packaging. The kit never
imports Wada.

## Runtime ownership

[go.mod](../../go.mod) records the selected kit and MyGo versions. The shell owns
the data folder (`shell.Host.DataDir`), the window, the settings page and
`settings.db`. The `backend` plugin opens `internal/backend/host` in-process over
that folder; the host owns `wada.db`, `search.sqlite`, `pig/`, `agents.json`,
`worktrees/`, `terminal-worker/` and `workspaces/inbox/`.

The shell leaves automatic plugin restart disabled, and the `backend` plugin
declares an empty `Restart` policy to keep it disabled too. Backend recovery is
explicit through **Restart Backend**; failed create/send/reply/rename/delete
operations are not automatically retried.

Shutdown cancels plugin lifetimes before disposal. Plugin disposal runs in
reverse setup order, and `OnDispose` callbacks close UI resources and cancel
tasks promptly; navigation work stays in child scopes, and cleanup does not
depend on events or pipelines from disposed scopes. The `backend` plugin's
`OnDispose` drops its backend scope, cancels provider and defaults tasks and
closes port forwards; the host worker then calls `host.Backend.Close`, cancelling
active turns and schedules and closing PiG, search and storage. The kernel waits
for tracked workers within the shell's close timeout. Detached PTY workers
(`terminal-worker/`) keep running in their subprocess. See the kit's
[changelog](https://github.com/xleotranx/wada-kit/blob/v0.6.1/CHANGELOG.md) and
[shell note](https://github.com/xleotranx/wada-kit/blob/v0.6.1/docs/shell.md).

## Reproducible builds

`go.mod` and `go.sum` identify Wada's kit release. Normal builds require no kit
checkout, local replacement, Git submodule or workspace. The kit is public and
uses normal Go module downloads. Local builds and CI need no kit-specific GitHub
credentials, deploy key, or `GOPRIVATE` configuration. Each app
owns its independently pinned dependency and CI checks.

## Coordinated local development

With separate Wada and kit checkouts under one parent directory, run from that
parent:

```sh
go work init ./wada-kit ./wada_desktop_go
```

Normal commands in Wada then use the local kit. Keep that workspace local and
uncommitted. `GOWORK=off make check` validates the declared release; run the kit's
own gate in its checkout too. Changes to the kit belong in its repository rather
than copied source or edits under the module cache.

## Upgrades

1. Read the kit's changelog and check compatibility with Wada's MyGo
   requirements and settings format.
2. Update with `GOWORK=off go get github.com/xleotranx/wada-kit@<version>`,
   then run `GOWORK=off go mod tidy`.
3. Update versioned kit documentation links to the adopted tag.
4. Run `make licenses` to refresh notices for the selected module graph.
5. Run `GOWORK=off make check` and `GOWORK=off go build ./...`, then commit the
   dependency, checks and documentation together. CI also runs with workspaces off.

App and kit releases are independent. During kit v0, breaking changes use a minor
bump with upgrade notes. A v1 stability commitment follows public API review and
validation by another independent app.
