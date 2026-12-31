# DDUP v2 Project Map

Module path: `github.com/lidessen/ddup` (derived from `origin`).

This map is the authoritative index of packages and entrypoints. Packages
marked **planned** must not be invented elsewhere; their responsibilities are
reserved here. Status reflects the current v2 branch (M1–M6, including
M6/#2277 and M5/#2267).

## Entrypoints & Surfaces

| Path | Responsibility |
| --- | --- |
| `cmd/ddup` | CLI binary entrypoint: wires `internal/cli` with the build-injected `main.version` (`-X`, default `2.0.0-dev`) and adapts `cli.TUIDeps` to `internal/tui`. |
| `cmd/ddup-app` | MyGo macOS desktop app host (M4): typed `Bridge` over the shared Go core, `mygo.json` metadata (`DDUP`, `dev.ddup.app`, `0.2.0`), window + menu bar tray/popover, telemetry pump, `--generate-ts`, `--open-view`, `--config`. |
| `cmd/ddup-app/assets` | Embedded app icon (`icon.png`) and monochrome menu bar template (`trayTemplate.png`). |
| `cmd/ddup-app/dist` | Prebuilt Vite frontend bundle embedded with `//go:embed`; generated from `web/` and checked in so `go build` works without Bun. |
| `web/` | meowjsx/meowtail frontend (Vite + TypeScript) in the Crabbro Pearl style: Overview, Cleanup, Upgrades, Registry, History, Settings, and Popover views, stores, typed bridge client, and preview fallback for browser/tests. |
| `scripts/install.sh` | One-command build/install (`--build-only`, `--staging-dir` with `--build-only`, `--cli-only`/`--no-app`, `--cli-dir`, `--prefix`, `--app-dir`, `--dry-run`, `--uninstall`): builds web frontend + CLI + `DDUP.app` in a private staged copy under `cmd/.ddup-app-build.XXXXXX` (never mutating tracked `cmd/ddup-app/dist`), publishes `--build-only` artifacts only after a successful build, installs directly from the private workspace otherwise, writes Info.plist from `mygo.json`, renders `.icns` via `sips`/`iconutil`, ad-hoc `codesign` + quarantine cleanup, atomic locked app replacement with rollback/backup restore, and sudo only when needed. |

## M1 — Foundation (implemented)

| Path | Responsibility |
| --- | --- |
| `internal/registry` | Declarative Registry schema (Entry, Detect, Primitive specs), strict YAML parsing, validation, deterministic Resolve/Merge of built-ins with user overrides and custom entries. |
| `internal/config` | Single-file `config.yaml` / `config.yml` / `config.toml` discovery, strict decoding, safety settings (`trash_first`, `allow_destructive`, `max_concurrency`, `extra_protected_paths`), overrides, custom entries, and read-only `ParseLegacyConfig` for v1 `~/.ddup.yml`. |
| `internal/safety` | Path guard (home expansion, lexical clean, symlink resolution, exact vs subtree protection, additive extra protections), risk-tier policy, Trash-first deletion mode resolver. |
| `internal/store` | Pure-Go SQLite (`modernc.org/sqlite`) state at `~/.ddup/state.db`: WAL, busy timeout, versioned migrations, audit log, TTL scan cache with invalidation markers, maintenance summary, and `flock`-based process lock (`~/.ddup/state.lock`). |

## M2 — Runtime Primitives & Engines (implemented)

| Path | Responsibility |
| --- | --- |
| `internal/primitives` | Implementations of the five generic primitives: `fs`, `git.worktree`, `cmd`, `app.bundle`, `http.release`; Trash-first deletion helpers, bundle/plist inspection, scoped path checks, and diagnostics. |
| `internal/engine` | Scan → Plan → Execute orchestration, entry selection/filtering, concurrency limits, dry-run planning, risk/confirmation gating, Trash-first execution, audit emission, and TTL scan cache with invalidation. |
| `internal/registry/embedded` | Built-in Registry YAML descriptors compiled into the binary: 84 entries total — 70 cleanup (`cleanup_system.yaml`, `cleanup_dev.yaml`, `cleanup_containers_ios.yaml`, `cleanup_apps_ai.yaml`) and 14 upgrades (`upgrades.yaml`). |
| `internal/analyze` | Strictly read-only, mount-safe, APFS/sparse-aware disk usage analyzer with overview hotspots, large-file tracking, project artifact detection, and cleanup registry cross-referencing. |
| `internal/apps` | Multi-source software inventory, inspection, and safe-by-default uninstaller covering macOS apps (+ leftover discovery), Homebrew casks/formulae (+ reverse deps), developer toolchains (mise, rustup, CoreSimulator runtimes, Android SDK), and CLI tools (npm, uv, pipx, gh, local/go/cargo bins). |

## M3 — CLI & TUI (implemented)

| Path | Responsibility |
| --- | --- |
| `internal/cli` | Cobra + Fang command surface: `analyze`, `apps` (`list`, `info`, `uninstall`, `running`/`ps`/`open`, `lock`/`pin`, `unlock`/`unpin`, `locks`/`pinned`, `sweep`, `quit`), `scan`, `clean`, `uninstall`, `sweep` (top-level shortcut), `upgrade`, `registry` (`list`, `show`, `validate`, `config-path`, `init`), `history`, `migrate`, `monitor`, `awake`; persistent `--json` and `--config`; dry-run-by-default mutation previews; JSON error envelopes. Read-only running-app commands and `--dry-run` never create state.db. |
| `internal/tui` | Bubble Tea v2 terminal workbench: Overview, Cleanup, Upgrades, Registry, and History tabs; live telemetry, modal confirmation/detail dialogs, fuzzy search, and shared-core integration. |

## M4 — MyGo macOS App (implemented)

| Path | Responsibility |
| --- | --- |
| `cmd/ddup-app/` + `web/` | Native macOS app in the Crabbro Pearl visual style as a thin client over the shared Go core: main window views, menu bar tray item with compact popover and Open / Keep Awake / Quit menu, typed Bridge (13 methods, 4 events) with generated TypeScript bindings, and browser preview fallback. |

## M5 — Packaging & Documentation (local packaging implemented)

| Path | Responsibility |
| --- | --- |
| `scripts/install.sh` | Builds the web frontend, `ddup` CLI, and (on macOS) `DDUP.app`; supports build-only staging (`--staging-dir` requires `--build-only`), direct install from a private workspace, dry-run, and uninstall with atomic app replacement/backup restore and sudo fallback. |
| `packaging/`, `.github/workflows/` (**planned**) | Developer ID signing, notarization, and CI release workflows (not yet present). |

## M6 — System Monitor & Keep Awake (#2277) (implemented)

| Path | Responsibility |
| --- | --- |
| `internal/monitor` | System Monitor telemetry snapshot: host identity, CPU (usage, per-core, user/system split, temperature), GPU, memory pressure, disk, network throughput, thermal/power, Bluetooth battery, media in-use state, top processes, maintenance summary, and deterministic 0–100 health score. Unsupported or permission-limited probes report explicit degraded/unavailable diagnostics. |
| `internal/awake` | Keep Awake manager: reversible macOS `IOPMAssertion`-style assertion via `/usr/bin/caffeinate -i|-di -w <pid>` tied to host process lifetime, with timed expiry, toggle, idempotent stop, status snapshots, and honest unsupported-platform diagnostics. |

## M7 — Running App Care (#2395) (implemented)

| Path | Responsibility |
| --- | --- |
| `internal/store` (app_locks schema v2) | Durable user app locks keyed by canonical `bundle:<id>` or `path:<path>` lock keys, plus read-only lock loading that never creates state.db when it is missing. |
| `internal/running` | Shared macOS running-app core: `lsappinfo` + `ps` discovery with coalition/process aggregation, hard/host/TERM_PROGRAM protection, durable lock CRUD, target resolution, conservative sweep planning/execution, single-app `PlanQuit`/`ExecuteQuit`, and honest unsupported-platform diagnostics. |
| `internal/cli` running surfaces | `ddup apps running` (alias `ps`/`open`, `--all`/`--locked`/`--unlocked`), `apps lock` (`pin`, `--current`, `--except`, offline bundle ID/.app path), `apps unlock` (`unpin`, `--all`, `-y`), `apps locks` (`pinned`), `apps sweep` and top-level `ddup sweep` (`-n`/`-y`/`--force`/`--except`/`--timeout`), and `apps quit` (`-n`/`-y`/`--force`/`--timeout`). All support global `--json` with no ANSI codes and accept an injectable `*running.Service` via `cli.Options`. |

## Dependency Direction

`cmd/ddup` → `internal/cli` + `internal/tui`; `cmd/ddup-app` → the shared core
plus the embedded `web/` frontend. Both surfaces consume `internal/engine` +
`internal/{monitor,awake}` → `internal/primitives` →
`internal/{registry,config,safety,store}`.

- `internal/engine` depends on `config`, `registry`, `registry/embedded`,
  `primitives`, `safety`, and `store`.
- `internal/config` depends only on `internal/registry` (schema) and
  `internal/safety` (path validation); `internal/registry` depends on
  `internal/safety`.
- `internal/monitor` depends only on `internal/store` (maintenance summary);
  `internal/awake` depends on the standard library alone.
- `internal/running` depends on `internal/store` for durable app locks and uses
  SLICE-1 shared protection/termination logic; `internal/cli` consumes it for
  running-app commands.
- `internal/safety` and `internal/store` are leaves: they never import higher
  layers, so no surface or descriptor can bypass guardrails, locking, or audit.
