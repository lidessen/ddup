# DDUP v2 (DayDayUp)

DDUP is a declarative, safe-by-default macOS cleanup, upgrade, and system
utility workbench. Version 2 rewrites the legacy TypeScript CLI as a single Go
core shared by a Cobra + Fang CLI, a Bubble Tea v2 TUI, and a native MyGo
macOS app.

## Status

The legacy TypeScript CLI is retired (tagged `v0.1.0-alpha.5`). Current v2
milestones:

| Milestone | Status | Delivered |
| --- | --- | --- |
| **M1 — Foundation** | ✅ | Go module, `CORE-DESIGN.md`, `PROJECT-MAP.md`, strict Registry schema, `config.yaml`/`config.toml` loader, safety guardrails, pure-Go SQLite state store + `flock` process lock, read-only legacy config parser. |
| **M2 — Runtime** | ✅ | Five generic primitives (`fs`, `git.worktree`, `cmd`, `app.bundle`, `http.release`), 42 embedded Registry entries (28 cleanup, 14 upgrade), engine Scan → Plan → Execute with concurrency limits, dry-run, Trash-first execution, audit emission, and TTL scan cache. |
| **M3 — Surfaces** | ✅ | Cobra + Fang CLI (`--json`, `scan`, `clean`, `upgrade`, `registry`, `history`, `migrate`, `monitor`, `awake`, `tui`) and Bubble Tea v2 TUI with Overview, Cleanup, Upgrades, Registry, and History tabs; one-way `migrate` from v1 `~/.ddup.yml`. |
| **M4 — macOS App** | ✅ | MyGo + meowjsx/meowtail app in `cmd/ddup-app` + `web` in the Crabbro Pearl style: main window (Overview, Cleanup, Upgrades, Registry, History, Settings), menu bar tray + popover, typed Go ↔ TypeScript Bridge with live preview fallback. |
| **M5 — Packaging & Docs** | 🟡 | `scripts/install.sh` one-command build/install, `DDUP.app` bundle assembly with icon generation and ad-hoc signing, README and PROJECT-MAP sync. Developer ID signing/notarization and CI release workflows are not yet configured. |
| **M6 — System Monitor & Keep Awake (#2277)** | ✅ | `internal/monitor` (CPU, GPU, memory, disk, network, thermal, Bluetooth battery, media, top processes, 0–100 health score) and `internal/awake` (reversible macOS power assertions) across CLI, TUI, and app. |

## Install & build from source

Prerequisites: Go 1.27+; Bun when building the web frontend; on macOS, Xcode
Command Line Tools (`sips`, `iconutil`, `codesign`, `xattr`, `plutil`,
`ditto`) when building `DDUP.app`.

```bash
./scripts/install.sh                        # build + install CLI and DDUP.app
./scripts/install.sh --build-only           # build artifacts into ./dist (gitignored)
./scripts/install.sh --build-only --staging-dir /tmp/ddup-stage
./scripts/install.sh --cli-only             # CLI only; no Bun or app tooling needed
./scripts/install.sh --cli-only --prefix ~/.local
./scripts/install.sh --dry-run              # print the plan, change nothing
./scripts/install.sh --uninstall            # remove CLI + app (keeps config/state)
```

- **Defaults**: CLI → `~/.local/bin/ddup` (`--cli-dir DIR`, or `--prefix DIR`
  which installs to `DIR/bin/ddup`); app → `/Applications/DDUP.app`
  (`--app-dir DIR`).
- **`--build-only`** produces `<staging>/ddup` and `<staging>/DDUP.app` and
  installs nothing; running apps are not stopped or restarted. `--staging-dir
  DIR` is accepted only with `--build-only`; without it artifacts stay in
  `<repo>/dist`. Builds stage `cmd/ddup-app` sources and the Vite frontend in
  a temporary directory under `cmd/`, so the tracked `cmd/ddup-app/dist` is
  never modified.
- **Normal install** builds in a private temporary workspace and installs
  directly into the CLI and app targets. `--staging-dir` is rejected unless
  `--build-only` is given; use `--cli-dir`, `--prefix`, or `--app-dir` to
  customize destinations. It asks a running `DDUP.app` to quit, stages the new
  bundle next to the target, backs up the previous bundle, and restores it if
  the swap fails. It uses `sudo` only when the target directory is not writable
  and warns when the CLI directory is not on `PATH`. The app is not relaunched.
- **`--uninstall`** removes the installed CLI and (unless `--cli-only`)
  `DDUP.app`; user config (`~/.config/ddup`) and state (`~/.ddup`) are
  preserved.
- The CLI version is injected from `git describe --tags --always --dirty`.
  The app bundle version and identifier come from
  `cmd/ddup-app/mygo.json` (`0.2.0`, `dev.ddup.app`); `DDUP.app` is ad-hoc
  signed. Run `./scripts/install.sh --help` for all flags.

## Usage

### CLI

```bash
ddup                                            # Interactive workbench (TTY) or summary
ddup clean [--category C] [--id ID] [--risk safe|caution|destructive] [-n|--dry-run] [-y|--yes] [--permanent]
ddup upgrade [--category C] [--id ID] [-n|--dry-run] [-y|--yes] [--verbose]
ddup uninstall [target...] [--with-data] [--permanent] [--force] [-n|--dry-run] [-y|--yes]
ddup analyze [path...] [--top N] [--large N] [--min-size 50MB]
ddup apps [list | info <target> | uninstall [target...]]
ddup scan [--cleanup | --upgrade] [--category C] [--id ID]
ddup registry list [--kind cleanup|upgrade] [--category C] [-q QUERY] | show <id> | validate | config-path | init
ddup history [--limit N] [--kind cleanup|upgrade] [--action A] [--entry ID]
ddup migrate [--from FILE] [--to PATH] [--format yaml|toml] [--write] [--force]
ddup monitor [--watch] [--interval 2s] [-v|--verbose]
ddup awake [on [duration] | off | status] [--for 1h] [--display]
```

Subcommands accept the persistent `--json` flag (single JSON document, or
NDJSON for `monitor --watch`) and `--config FILE`. Running `ddup` without a
subcommand launches the interactive workbench in a terminal and prints a
summary otherwise (`ddup --json` prints the root summary as JSON).

- `scan` is strictly read-only and surfaces degraded permissions/capabilities
  as explicit diagnostics.
- `clean`, `upgrade`, and `uninstall` open inline interactive selectors or
  confirmations in a terminal (`clean` pre-selects safe entries; `uninstall`
  without arguments opens a searchable software picker), execute directly when
  non-interactive or `-y`/`--yes` is passed, and accept `-n`/`--dry-run` for
  a pure zero-mutation preview (never creating `~/.ddup/state.db`). All
  executions acquire `~/.ddup/state.lock`, enforce `internal/safety`
  (Trash-first unless `--permanent`), and record audit rows in
  `~/.ddup/state.db`.
- `migrate` previews the v1 `~/.ddup.yml` conversion without writing unless
  `--write` is passed; legacy task semantics are listed for manual recreation
  rather than imported into v2.
- `monitor` reports CPU, GPU, memory, disk, network, thermal, Bluetooth
  battery, media, top processes, and a health score. `awake on --for 2s` holds
  a Keep Awake assertion until the duration elapses or SIGINT/SIGTERM;
  `--display` also prevents display sleep.

### Interactive Workbench

Running bare `ddup` in a terminal opens the Bubble Tea v2 workbench.
Tabs: `1` Overview, `2` Cleanup, `3` Upgrades, `4` Registry, `5` History,
`6` Disk, `7` Apps; `tab`/`shift+tab` cycles, `q` or `ctrl+c` quits.

- **Overview**: live telemetry and health score, scan summary, and Keep Awake
  controls (`k` toggle, `K` toggle with display sleep prevented, `r` refresh,
  `s` scan all, arrows/Page Up/Page Down scroll).
- **Cleanup / Upgrades**: `space` select, `a` safe/available, `enter` or `x`
  execute, `p` preview (Cleanup), `d`/`i` details, `/` search, `c` category,
  `r`/`s` scan, `j`/`k`/arrows move.
- **Registry**: `enter`/`d` details, `f` filter. **History**: `enter`/`d`
  details, `r` reload.
- Mutations require confirmation in a modal dialog (`y`/`enter` confirm,
  `n`/`esc` cancel).

### macOS app

`DDUP.app` is the MyGo shell around the same Go core. Its main window has
Overview, Cleanup, Upgrades, Registry, History, and Settings views; the menu
bar item opens a compact popover and a menu with **Open DDUP**,
**Start/Stop Keep Awake**, and **Quit DDUP**. The typed Bridge exposes 13
methods and 4 events; in a plain browser the web UI falls back to a preview
bridge.

`ddup-app --generate-ts <path>` writes the TypeScript bridge bindings and
exits; `--open-view overview|cleanup|upgrades|registry|history|settings|popover`
selects the initial view; `--config FILE` selects an explicit config file.

## Design

Read [CORE-DESIGN.md](CORE-DESIGN.md) for the stable C1–C7 clauses and
[PROJECT-MAP.md](PROJECT-MAP.md) for the package map. Key properties:

- **Declarative Registry** — 42 built-in YAML descriptors (28 cleanup,
  14 upgrade) over five generic primitives: `fs`, `git.worktree`, `cmd`,
  `app.bundle`, and `http.release`.
- **Safe by default** — Scan → Plan → Execute, risk tiers
  (`safe`/`caution`/`destructive`), Trash-first deletion, and protected paths
  enforced in `internal/safety` below every primitive and surface.
- **Single-file config** — `~/.config/ddup/config.yaml` or `config.toml`
  (or `$XDG_CONFIG_HOME/ddup/` / `DDUP_CONFIG` / `--config`), with overrides,
  custom entries, and additive `extra_protected_paths`.
- **Local state** — `~/.ddup/state.db` (pure-Go SQLite, WAL) for the append-only
  audit log and TTL scan cache, with a `flock`-based process lock at
  `~/.ddup/state.lock`.
- **Shared core, three surfaces** — CLI, TUI, and MyGo app consume the same
  typed core packages; no surface re-implements scanning, safety, or state.

## Development

```bash
go build ./...
go vet ./...
go test -race ./...

cd web && bun install && bun run typecheck && bun test && bun run build
./scripts/install.sh --build-only --staging-dir /tmp/ddup-stage
```

`cmd/ddup-app/dist` is built from `web/` by `bun run build` and checked in so
`go build ./...` works without Bun; `bun run build` regenerates it
deterministically.

## License

MIT
