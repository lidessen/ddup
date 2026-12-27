# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

DDUP (DayDayUp) v2 is a declarative, safe-by-default macOS cleanup & upgrade
workbench written in Go. It shares one Go core across a CLI (Cobra + Fang),
a Bubble Tea v2 TUI, and a MyGo macOS app. The legacy TypeScript CLI was
retired at tag `v0.1.0-alpha.5`; do not restore it.

Authoritative docs:

- `CORE-DESIGN.md` — stable C1–C7 design clauses; preserve them.
- `PROJECT-MAP.md` — implemented and reserved packages per milestone (M1–M6,
  including M6/#2277 System Monitor & Keep Awake).

## Development Commands

```bash
go build ./...
go vet ./...
go test -race ./...
go test ./internal/registry ./internal/config ./internal/safety ./internal/store
```

## Architecture (M1 foundation)

- `cmd/ddup` — minimal binary entrypoint (full CLI lands in M3).
- `internal/registry` — strict YAML Registry schema, validation, Resolve/Merge.
- `internal/config` — single-file `config.yaml`/`config.toml` discovery +
  strict decoding, read-only legacy `~/.ddup.yml` parser.
- `internal/safety` — path guard (exact vs subtree protection, symlink checks,
  additive extra paths), risk-tier policy, Trash-first mode resolver.
- `internal/store` — pure-Go SQLite (`modernc.org/sqlite`) at
  `~/.ddup/state.db` (audit log, TTL scan cache, migrations) plus `flock`
  process lock at `~/.ddup/state.lock`.

Do not implement M2+ packages ahead of their milestone; reserve names in
`PROJECT-MAP.md` instead. Guardrails in `internal/safety` and state in
`internal/store` stay leaf packages so no surface or descriptor can bypass
them.

## Testing Approach

Deterministic unit tests per package using `t.TempDir()` and injectable
paths/clocks. Run `go vet ./...`, `go test -race ./...`, and `go build ./...`
before committing. Platform is macOS-first; tests must not depend on real
user directories.
