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

## Testing & Verification

Follow `/Users/lidessen/workspaces/standards/testing.md` (three orthogonal layers:
minimal deterministic guardrails × broadened multi-model/multi-family review ×
real-surface acceptance; no coverage targets). Repo landing points:

- Guard hard invariants at real boundaries: path safety, zero-side-effect dry-run,
  cleanup/upgrade engine transactions, graceful-exit audit.
- Never scrape headless HTML/CSS/copy for UI acceptance; trim `web/src/views.test.ts`
  when touched. Group tests by long-lived domain, not milestone/PR (`m3_test.go`
  folds into its domain package on touch).
- T0: local compile + narrowest single test. T1: `go vet ./...` + affected-package
  `go test`; `-race` only on touched concurrent/stateful paths (`engine`/`awake`
  and upstream callers). Respect Go test cache; no habitual `-count=1` (only flaky
  or external-binary/fixture cache blind spots); docs/comments-only changes run zero tests.
- T2/T3: reuse a valid same-tree T1 receipt without rerunning unchanged suites.
  T4 (CI/release/cross-core): full `go test -race ./...` + real desktop/TUI/install acceptance.
