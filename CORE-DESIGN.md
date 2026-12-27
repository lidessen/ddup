# DDUP v2 Core Design

> Authoritative architectural boundaries, abstractions, and invariants for `github.com/lidessen/ddup`.
> Package layout and planned milestone boundaries live in [PROJECT-MAP.md](PROJECT-MAP.md).
> Modifications to these clauses require Advisor proposal and explicit user approval.

## System Goal

DDUP v2 is a declarative, safe-by-default macOS cleanup, upgrade, and system utility workbench.
A single Go core powers the CLI, Bubble Tea v2 TUI, and native MyGo macOS App with zero duplicated business logic.

## Core Invariants

### C1 — Declarative Registry First
- Built-in cleanup and upgrade rules are expressed as validated YAML descriptors, not one-off per-tool Go adapters.
- Descriptors target exactly five generic primitives: `fs`, `git.worktree`, `cmd`, `app.bundle`, and `http.release`.
- Every entry has a unique kebab-case `id`, explicit `kind` (`cleanup` | `upgrade`), `risk` (`safe` | `caution` | `destructive`), platform filter, and non-destructive `detect` preconditions.
- Registry parsing is strict: unknown fields, duplicate IDs, malformed primitive specs, and unsafe root/home targets fail loudly at load time.

### C2 — Safe-by-Default & Trash-First Execution
- Every mutating workflow follows `Scan → Plan → Execute`. Scanning is strictly read-only and never mutates user state.
- Safety guardrails (`internal/safety`) sit as a leaf layer beneath all primitives and surfaces; no descriptor, override, or UI may bypass them.
- Path validation uses POSIX component-wise symlink resolution (following symlinks before collapsing `..`, resolving dangling targets and symlinked protected roots) and distinguishes exact-protected roots (`/`, `/Users`, `$HOME`, `$HOME/Library`, `$HOME/Library/Caches`, `$HOME/Library/Application Support`, etc.) from subtree-protected zones (`/System`, `/usr`, `/bin`, `/sbin`, `/etc`, `/Library/Keychains`, `$HOME/.ssh`, `$HOME/.gnupg`, `$HOME/.aws`, `$HOME/Desktop`, `$HOME/Documents`, `$HOME/Downloads`, etc.).
- Deletion defaults to Trash-first (`trash_first: true`); `destructive` entries are blocked unless explicitly permitted by policy and user confirmation.

### C3 — Single-File User Configuration
- Users customize DDUP via a single file: `config.yaml`, `config.yml`, or `config.toml`, discovered in deterministic order: explicit path → `DDUP_CONFIG` → `$XDG_CONFIG_HOME/ddup/` → `~/.config/ddup/`.
- Multiple formats in the same directory fail with an explicit conflict error rather than silently shadowing one another.
- User configuration supports enabling/disabling built-in entries, applying scoped overrides, adding `extra_protected_paths`, and defining custom declarative entries.
- Overrides are monotonic with respect to safety: users may add protections or raise risk, never weaken core protected roots or downgrade built-in risk tiers (e.g., `destructive` → `safe`).

### C4 — Shared Go Core, Orthogonal Surfaces
- `internal/registry`, `internal/config`, `internal/safety`, `internal/store`, `internal/primitives`, `internal/engine`, `internal/monitor`, and `internal/awake` form the single Go core.
- Three thin presentation surfaces consume the exact same typed models and engine APIs:
  1. **CLI** (`internal/cli`): Cobra + Fang with machine-readable `--json` output and `migrate`.
  2. **TUI** (`internal/tui`): Crush-style Bubble Tea v2 interactive terminal workbench.
  3. **macOS Desktop App** (`macos/`): MyGo + `meowjsx`/`meowtail` in the Crabbro Pearl visual style with tray integration.
- Surfaces never embed cleanup heuristics, path checks, or direct shell pipelines outside the core.

### C5 — First-Class System Monitor & Keep Awake (M6 / #2277)
- System monitoring (`internal/monitor`: CPU, GPU, Memory, Disk, Network, Thermal, Top Processes, Bluetooth Battery) and Keep Awake (`internal/awake`: reversible macOS `IOPMAssertion` power assertions) are first-class Go core capabilities, not ad-hoc external scripts.
- Both packages expose typed snapshots/handles and graceful degradation on unsupported platforms or restricted permissions, enabling unified consumption across CLI, TUI, and macOS App/tray.

### C6 — Persistent Local State & Process Concurrency Safety
- Local state lives in pure-Go SQLite (`modernc.org/sqlite`, CGO-free) at `~/.ddup/state.db` (`internal/store`) with WAL mode, busy timeout, and versioned schema migrations.
- `state.db` persists append-only execution audit logs and TTL-bounded scan caches with race-safe conditional expiry cleanup.
- Mutating runs acquire an exclusive OS file lock (`flock` at `~/.ddup/state.lock` with owner PID/timestamp metadata) so concurrent DDUP invocations fail fast instead of racing on destructive actions.

### C7 — Platform Honesty & Legacy Migration Boundary
- DDUP v2 is macOS-first; unavailable capabilities or missing macOS Full Disk Access (FDA) permissions surface explicit degraded diagnostics rather than silent empty results.
- Legacy v1 (`~/.ddup.yml`, tagged `v0.1.0-alpha.5`) is supported strictly through an isolated read-only parser (`internal/config.ParseLegacyConfig`, tolerating v1's `disabled` / `enabled: false` drift) for one-way M3 `ddup migrate`; v1 task semantics never leak into v2's runtime schema.

## Dependency Direction

`cmd/ddup` → `internal/{cli,tui}` / `macos` → `internal/engine` + `internal/{monitor,awake}` → `internal/primitives` → `internal/{registry,config,safety,store}`.
`internal/safety` and `internal/store` remain leaf packages so guardrails and audit/locking cannot be bypassed by higher layers.
