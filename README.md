# DDUP v2 (DayDayUp)

DDUP is a declarative, safe-by-default macOS cleanup & upgrade workbench.
Version 2 rewrites the legacy TypeScript CLI as a Go core shared by a CLI, a
Bubble Tea TUI, and a native macOS app.

## Status

The legacy TypeScript CLI is retired (tagged `v0.1.0-alpha.5`). M1 delivers
the Go module foundation: the declarative Registry schema, single-file
configuration, safety guardrails, and the SQLite state store with process
locking.

## Roadmap

- **M1 — Foundation** ✅: Go module, `CORE-DESIGN.md`, `PROJECT-MAP.md`,
  Registry schema, `config.yaml`/`config.toml` loader, safety guardrails,
  SQLite state store + process lock, legacy config parser.
- **M2 — Runtime** : generic primitives (`fs`, `git.worktree`, `cmd`,
  `app.bundle`, `http.release`), embedded Registry, engine
  (Scan → Plan → Execute).
- **M3 — Surfaces** : Cobra + Fang CLI with `--json`, Bubble Tea v2 TUI, and
  early CLI surface of the System Monitor & Keep Awake capabilities, plus
  `migrate` from v1 `~/.ddup.yml`.
- **M4 — macOS App** : MyGo + meowjsx/meowtail app in the Crabbro Pearl
  visual style over the shared Go core.
- **M5 — Packaging** : signed/notarized releases, installers, CI.
- **M6 — System Monitor & Keep Awake (#2277)** : TUI and App surfaces for
  CPU/GPU/Memory/Disk/Network/Thermal/Top Processes/Bluetooth Battery
  monitoring and macOS power-assertion Keep Awake.

## Design

Read [CORE-DESIGN.md](CORE-DESIGN.md) for the stable C1–C7 clauses and
[PROJECT-MAP.md](PROJECT-MAP.md) for the package map. Key properties:

- **Declarative Registry** — built-in YAML descriptors over five generic
  primitives.
- **Safe by default** — Scan → Plan → Execute, risk tiers
  (`safe`/`caution`/`destructive`), Trash-first deletion, protected paths
  enforced below every primitive.
- **Single-file config** — `~/.config/ddup/config.yaml` or `config.toml`
  (or `$XDG_CONFIG_HOME/ddup/` / `DDUP_CONFIG`).
- **Local state** — `~/.ddup/state.db` (pure-Go SQLite) for audit log and
  scan cache, with a `flock`-based process lock at `~/.ddup/state.lock`.

## Development

```bash
go build ./...
go vet ./...
go test -race ./...
```

## License

MIT
