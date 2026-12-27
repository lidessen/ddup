# DDUP v2 Project Map

Module path: `github.com/lidessen/ddup` (derived from `origin`).

This map is the authoritative index of packages. Packages marked **planned**
must not be invented elsewhere; their responsibilities are reserved here.

## M1 — Foundation (implemented)

| Path | Responsibility |
| --- | --- |
| `cmd/ddup` | Minimal binary entrypoint; full CLI wiring arrives in M3. |
| `internal/registry` | Declarative Registry schema (Entry, Detect, Primitive specs), strict YAML parsing, validation, deterministic Resolve/Merge of built-ins with user overrides and custom entries. |
| `internal/config` | Single-file `config.yaml` / `config.yml` / `config.toml` discovery, strict decoding, safety settings, overrides, custom entries, and read-only `ParseLegacyConfig` for v1 `~/.ddup.yml`. |
| `internal/safety` | Path guard (home expansion, lexical clean, symlink resolution, exact vs subtree protection, additive extra protections), risk-tier policy, Trash-first deletion mode resolver. |
| `internal/store` | Pure-Go SQLite (`modernc.org/sqlite`) state at `~/.ddup/state.db`: WAL, busy timeout, versioned migrations, audit log, TTL scan cache, and `flock`-based process lock (`~/.ddup/state.lock`). |

## M2 — Runtime Primitives & Engines (planned)

| Path | Responsibility |
| --- | --- |
| `internal/primitives` | Implementations of the five generic primitives: `fs`, `git.worktree`, `cmd`, `app.bundle`, `http.release`. |
| `internal/engine` | Scan → Plan → Execute orchestration, concurrency limits, dry-run, trash-first execution, audit emission. |
| `internal/registry/embedded` (embedded data) | Built-in Registry YAML descriptors compiled into the binary. |

## M3 — CLI & TUI (planned)

| Path | Responsibility |
| --- | --- |
| `internal/cli` | Cobra + Fang command surface, `--json` output, `migrate` from legacy v1 config, interactive selection. |
| `internal/tui` | Bubble Tea v2 terminal UI built on the shared Go core. |

## M4 — MyGo macOS App (planned)

| Path | Responsibility |
| --- | --- |
| `macos/` (MyGo + meowjsx/meowtail) | Native macOS app in the Crabbro Pearl visual style; thin client over the shared Go core. |

## M5 — Packaging & Install (planned)

| Path | Responsibility |
| --- | --- |
| `packaging/`, `.github/workflows/` | Build, sign, notarize, release, and install scripts for CLI and app bundles. |

## M6 — First-Class Capabilities / #2277 (planned)

| Path | Responsibility |
| --- | --- |
| `internal/monitor` | System Monitor: CPU, GPU, Memory, Disk, Network, Thermal, Top Processes, Bluetooth Battery telemetry. |
| `internal/awake` | Keep Awake: macOS power assertions (`IOPMAssertion`) as reversible first-class operations. |

## Dependency Direction

`cmd/ddup` → `internal/cli`/`internal/tui` (M3) → `internal/engine` (M2) →
`internal/primitives` (M2) → `internal/safety` + `internal/store` +
`internal/registry` (M1). `internal/config` depends only on
`internal/registry` (schema) and `internal/safety` (path validation).
Guardrails and store are leaves: they never import higher layers, so no
surface or descriptor can bypass them.
