# Gwyn by Gwynlith: compatibility and migration

Gwynlith is the company, Gwyn is the product, and `gwyn` is the executable.
`make build` produces `bin/gwyn` with `bin/amux` as a symlink. Both installers
install `gwyn` and an `amux -> gwyn` alias. Both names accept the same commands.
Help consistently retains `amux` spellings, with a compatibility explanation
on the top-level page. Existing command rewrites in `cmd/amux/legacy.go` remain.
Sandboxed agent terminals also expose both names for the same trusted executable.

## Environment guarantees

Every `AMUX_X` setting also accepts `GWYN_X`. The shared `internal/envcompat`
helper checks presence, not truthiness: `GWYN_X=` overrides `AMUX_X=value`.
The setting's existing empty-value behavior then applies (for example, an empty
socket override selects the default socket). Shell scripts use the equivalent
POSIX `${GWYN_X-${AMUX_X-default}}` rule.

Child settings are emitted under both names. Explicit child overrides replace
both inherited aliases, including empty assignments. Removing a setting removes
both names. Sandbox capability checks canonicalize aliases before validation;
the new prefix does not grant any new filesystem, credential, or daemon access.

## Directories

| Purpose | Fresh installation | Legacy fallback |
|---|---|---|
| Config | `$XDG_CONFIG_HOME/gwyn` or `~/.config/gwyn` | sibling `amux` |
| Data | `$XDG_DATA_HOME/gwyn` or `~/.local/share/gwyn` | sibling `amux` |
| State | `$XDG_STATE_HOME/gwyn` or `~/.local/state/gwyn` | sibling `amux`, then `~/.local/state/amux` (older releases ignored XDG_STATE_HOME) |
| Runtime | `$XDG_RUNTIME_DIR/gwyn`, otherwise selected state directory | sibling `amux`, or old sockets directly in `$XDG_RUNTIME_DIR` |

Each root is selected independently. If the Gwyn path exists it wins; otherwise
an existing amux directory wins. Selection is cached per root for the process
lifetime, avoiding filesystem checks on daemon hot paths and preventing a live
store switch. Restart processes after an intentional offline migration.
Protected host authority continues to resolve from the login account rather than
caller-controlled HOME/XDG settings.

No installer moves, copies, or renames live worktrees, databases, or credentials.
On an existing installation use `gwyn config path` to find the selected config
file; do not create an empty Gwyn directory over a legacy installation unless
you intend to select a new store. Socket basenames, `amux.db`, `amux.sh`, session
`.amux` directories, sandbox mount names and Git `amux/` branch namespaces stay
compatible. Historical incident documents and explicit legacy examples retain
their original names.

## Provider services

New services use `com.gwynlith.gwyn.provide` on launchd and
`gwyn-provide.service` on systemd. Install/reinstall stops and removes
`com.kchymet.amux.provide` / `amux-provide.service` before starting the new service.
Recognized absent-service errors are harmless; real unload failures stop the
migration and preserve the old service file for recovery. Repeated install and
uninstall are supported. Status and uninstall recognize both identities.

The shell and Makefile installers migrate an existing legacy service file using
its saved configuration. Self-update also migrates an existing legacy provider.
Settings and token files remain where they were. If migration fails, resolve
the reported service-manager error and run `gwyn cloud connect` again. A service
migration failure after self-update does not roll back the binary: the update
record identifies the installed version, and the error explicitly reports that
installation succeeded but service migration failed.

## Releases and deferred migration

The Go module remains `amux`; the repository and `cmd/amux` directory retain
their names. Releases still come from
`https://github.com/Kchymet/agent-multiplexer`. The manifest `amux-release.json`,
shim `amux.sh`, and default `amux-<os>-<arch>` asset names remain supported.
Release builds additionally publish identical `gwyn-<os>-<arch>` assets.
`GWYN_UPDATE_BINARY_NAME=gwyn` (legacy alias `AMUX_UPDATE_BINARY_NAME`) selects
those assets; empty/default selects `amux`. This is independent of the installed
filename. Both values are supported by the updater's `BinaryName` option.

Updates resolve executable symlinks before atomic replacement, so updating
through either installed command keeps the other current. Separately copied
binaries are independent installations; reinstall to establish the shared alias.

Moving the GitHub repository, Go modules, protocol identifiers, database names,
session layouts and live data is deferred. Any future data migration requires
an explicit offline procedure, backups, and compatibility planning.
