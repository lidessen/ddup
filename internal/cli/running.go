package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

// ---- shared service wiring ----

// runningService returns the injected *running.Service when provided, or a
// lazily configured service backed by the CLI state path. The returned cleanup
// closes any writable store opened by a CLI-owned service.
func runningService(st *cliState) (*running.Service, func(), error) {
	if st.opts.Running != nil {
		return st.opts.Running, func() {}, nil
	}
	path, err := st.storePath()
	if err != nil {
		return nil, nil, err
	}
	svc := running.NewService(
		running.WithStorePath(path),
		running.WithNow(st.now()),
		running.WithGetenv(st.getenv),
	)
	return svc, func() { _ = svc.Close() }, nil
}

// ---- running list ----

type runningAppOutput struct {
	running.App
	ProcessCount    int    `json:"process_count"`
	SweepEligible   bool   `json:"sweep_eligible"`
	ExclusionReason string `json:"exclusion_reason,omitempty"`
}

type runningListOutput struct {
	Platform        string             `json:"platform"`
	Supported       bool               `json:"supported"`
	Diagnostic      string             `json:"diagnostic,omitempty"`
	ScannedAt       time.Time          `json:"scanned_at"`
	TotalApps       int                `json:"total_apps"`
	TotalRSSBytes   int64              `json:"total_rss_bytes"`
	TotalCPUPercent float64            `json:"total_cpu_percent"`
	TotalProcesses  int                `json:"total_processes"`
	Apps            []runningAppOutput `json:"apps"`
}

func runningProcessCount(app running.App) int {
	if n := len(app.CoalitionPIDs); n > 0 {
		return n
	}
	if app.PID > 0 {
		return 1
	}
	return 0
}

func toRunningAppOutput(app running.App) runningAppOutput {
	out := runningAppOutput{
		App:          app,
		ProcessCount: runningProcessCount(app),
	}
	switch {
	case app.Type != running.TypeForeground:
		out.ExclusionReason = string(running.SkipNotForeground)
	case app.Protected:
		out.ExclusionReason = string(running.SkipProtected)
	case app.Locked:
		out.ExclusionReason = string(running.SkipLocked)
	default:
		out.SweepEligible = true
	}
	return out
}

func buildRunningListOutput(scan running.ScanResult, showAll, onlyLocked, onlyUnlocked bool) runningListOutput {
	out := runningListOutput{
		Platform:   scan.Platform,
		Supported:  scan.Supported,
		Diagnostic: scan.Diagnostic,
		ScannedAt:  scan.ScannedAt,
		Apps:       make([]runningAppOutput, 0, len(scan.Apps)),
	}
	for _, app := range scan.Apps {
		if !showAll && app.Type != running.TypeForeground {
			continue
		}
		if onlyLocked && !app.Locked {
			continue
		}
		if onlyUnlocked && app.Locked {
			continue
		}
		item := toRunningAppOutput(app)
		out.Apps = append(out.Apps, item)
		out.TotalRSSBytes += app.RSSBytes
		out.TotalCPUPercent += app.CPUPercent
		out.TotalProcesses += item.ProcessCount
	}
	out.TotalApps = len(out.Apps)
	return out
}

func newAppsRunningSubcommand(st *cliState) *cobra.Command {
	var showAll, onlyLocked, onlyUnlocked bool
	cmd := &cobra.Command{
		Use:     "running",
		Aliases: []string{"ps", "open"},
		Short:   "List currently running macOS apps with lock and protection state",
		Long: `Running lists currently running Foreground apps discovered from lsappinfo
and ps, annotated with durable user locks and hard/host protection.

Flags show LOCKED, SYSTEM (protected), and HIDDEN apps. Use --all to include
UIElement menu bar apps and BackgroundOnly helpers; they are marked as excluded
from sweep because sweep only terminates unlocked, unprotected Foreground apps.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if onlyLocked && onlyUnlocked {
				return fmt.Errorf("cli: --locked and --unlocked are mutually exclusive")
			}
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()
			scan, err := svc.Scan(cmd.Context())
			if err != nil {
				return err
			}
			out := buildRunningListOutput(scan, showAll, onlyLocked, onlyUnlocked)
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeRunningListHuman(st.out(), out, st.palette())
			return nil
		},
	}
	cmd.Flags().BoolVar(&showAll, "all", false, "Include UIElement menu bar apps and BackgroundOnly helpers (marked excluded from sweep)")
	cmd.Flags().BoolVar(&onlyLocked, "locked", false, "Only show locked apps")
	cmd.Flags().BoolVar(&onlyUnlocked, "unlocked", false, "Only show unlocked apps")
	return cmd
}

func writeRunningListHuman(out io.Writer, res runningListOutput, pal cliPalette) {
	if !res.Supported {
		writeLine(out, "%s", pal.Warn(fmt.Sprintf("Running apps unsupported on %s: %s", res.Platform, res.Diagnostic)))
	}
	writeLine(out, "%s", pal.Title(fmt.Sprintf("Running apps: %d shown · %s RSS · %.1f%% CPU · %d processes",
		res.TotalApps, formatBytes(res.TotalRSSBytes), res.TotalCPUPercent, res.TotalProcesses)))
	if len(res.Apps) == 0 {
		writeLine(out, "  %s", pal.Muted("(no matching running apps)"))
		return
	}
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("  %-30s  %10s  %6s  %5s  %7s  %-20s  %s",
		"FLAGS", "RSS", "CPU%", "PROCS", "PID", "NAME", "BUNDLE ID")))
	for _, item := range res.Apps {
		var flags []string
		if item.Locked {
			flags = append(flags, pal.Warn("LOCKED"))
		}
		if item.Protected {
			flags = append(flags, pal.Danger("SYSTEM"))
		}
		if item.Hidden {
			flags = append(flags, pal.Muted("HIDDEN"))
		}
		if item.Type != running.TypeForeground {
			flags = append(flags, pal.Muted("EXCLUDED"))
		}
		flagText := "-"
		if len(flags) > 0 {
			flagText = strings.Join(flags, " ")
		}
		name := item.Name
		if name == "" {
			name = "-"
		}
		bundleID := item.BundleID
		if bundleID == "" {
			bundleID = item.LockKey
		}
		if bundleID == "" {
			bundleID = "-"
		}
		note := ""
		if item.Type != running.TypeForeground {
			note = "  " + pal.Muted(fmt.Sprintf("(excluded from sweep: %s)", item.Type))
		}
		writeLine(out, "  %-30s  %10s  %5.1f%%  %5d  %7d  %-20s  %s%s",
			flagText,
			pal.Bold(formatBytes(item.RSSBytes)),
			item.CPUPercent,
			item.ProcessCount,
			item.PID,
			truncateRunes(name, 20),
			bundleID,
			note,
		)
	}
}

// ---- locks list ----

type appLockStatusOutput struct {
	store.AppLock
	Running bool  `json:"running"`
	PIDs    []int `json:"pids,omitempty"`
}

type locksListOutput struct {
	Count      int                   `json:"count"`
	Supported  bool                  `json:"supported"`
	Diagnostic string                `json:"diagnostic,omitempty"`
	Locks      []appLockStatusOutput `json:"locks"`
}

func buildLocksListOutput(locks []store.AppLock, scan running.ScanResult) locksListOutput {
	out := locksListOutput{
		Supported:  scan.Supported,
		Diagnostic: scan.Diagnostic,
		Locks:      make([]appLockStatusOutput, 0, len(locks)),
	}
	byKey := make(map[string][]int)
	for _, app := range scan.Apps {
		if app.LockKey == "" {
			continue
		}
		byKey[normalizeLockKey(app.LockKey)] = append(byKey[normalizeLockKey(app.LockKey)], app.PID)
	}
	for _, lock := range locks {
		status := appLockStatusOutput{AppLock: lock}
		if pids := byKey[normalizeLockKey(lock.LockKey)]; len(pids) > 0 {
			sort.Ints(pids)
			status.Running = true
			status.PIDs = pids
		}
		out.Locks = append(out.Locks, status)
	}
	out.Count = len(out.Locks)
	return out
}

func newAppsLocksSubcommand(st *cliState) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "locks",
		Aliases: []string{"pinned"},
		Short:   "List persisted app locks and whether each app is running",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()
			locks, err := svc.ListLocks(cmd.Context())
			if err != nil {
				return err
			}
			scan, err := svc.Scan(cmd.Context())
			if err != nil {
				return err
			}
			out := buildLocksListOutput(locks, scan)
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeLocksListHuman(st.out(), out, st.palette())
			return nil
		},
	}
	return cmd
}

func writeLocksListHuman(out io.Writer, res locksListOutput, pal cliPalette) {
	writeLine(out, "%s", pal.Title(fmt.Sprintf("App locks: %d pinned", res.Count)))
	if len(res.Locks) == 0 {
		writeLine(out, "  %s", pal.Muted("(no app locks pinned; run 'ddup apps lock --current' to protect open apps)"))
		return
	}
	if !res.Supported && res.Diagnostic != "" {
		writeLine(out, "  %s", pal.Warn("running status unavailable: "+res.Diagnostic))
	}
	for _, lock := range res.Locks {
		name := lock.AppName
		if name == "" {
			name = lock.BundleID
		}
		if name == "" {
			name = lock.LockKey
		}
		status := pal.Muted("not running")
		if lock.Running {
			parts := make([]string, len(lock.PIDs))
			for i, pid := range lock.PIDs {
				parts[i] = strconv.Itoa(pid)
			}
			status = pal.Ok("running") + pal.Muted(" (PID "+strings.Join(parts, ", ")+")")
		}
		writeLine(out, "  %s %s %s", pal.Bold(name), status, pal.Muted("["+lock.LockKey+"]"))
		if lock.BundleID != "" || lock.BundlePath != "" {
			meta := lock.BundleID
			if lock.BundlePath != "" {
				if meta != "" {
					meta += " · "
				}
				meta += lock.BundlePath
			}
			writeLine(out, "      %s", pal.Muted(meta))
		}
	}
}

// ---- lock / unlock ----

type lockMutationOutput struct {
	Action    string          `json:"action"`
	Count     int             `json:"count"`
	Cancelled bool            `json:"cancelled,omitempty"`
	Lock      *store.AppLock  `json:"lock,omitempty"`
	Locks     []store.AppLock `json:"locks"`
	Removed   []string        `json:"removed,omitempty"`
	Excluded  []string        `json:"excluded,omitempty"`
}

func newAppsLockSubcommand(st *cliState) *cobra.Command {
	var current bool
	var except []string
	cmd := &cobra.Command{
		Use:     "lock [target...]",
		Aliases: []string{"pin"},
		Short:   "Pin running or offline apps so sweep never quits them",
		Long: `Lock persists a durable user lock keyed by bundle ID (or bundle path when no
bundle ID exists). Targets may be an app name, bundle ID, .app path, PID, or
lock key. Offline locking by bundle ID or .app path is supported for apps that
are not currently running.

Use --current to lock every currently open non-hard-protected Foreground app,
optionally excluding targets with --except.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if current && len(args) > 0 {
				return fmt.Errorf("cli: --current cannot be combined with explicit targets")
			}
			if !current && len(args) == 0 {
				return fmt.Errorf("cli: lock requires at least one target or --current")
			}
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()

			excludedKeys, err := resolveExceptKeys(cmd.Context(), svc, except)
			if err != nil {
				return err
			}

			var saved []store.AppLock
			if current {
				saved, err = svc.LockAllCurrent(cmd.Context(), excludedKeys)
				if err != nil {
					return err
				}
			} else {
				home, _ := st.homeDir()
				apps := make([]running.App, 0, len(args))
				for _, target := range args {
					app, resolveErr := resolveLockTarget(cmd.Context(), svc, target, home)
					if resolveErr != nil {
						return resolveErr
					}
					apps = append(apps, app)
				}
				saved = make([]store.AppLock, 0, len(apps))
				for _, app := range apps {
					lock, lockErr := svc.Lock(cmd.Context(), app)
					if lockErr != nil {
						return lockErr
					}
					saved = append(saved, lock)
				}
			}

			out := lockMutationOutput{Action: "lock", Count: len(saved), Locks: saved, Excluded: excludedKeys}
			if len(saved) == 1 {
				lock := saved[0]
				out.Lock = &lock
			}
			if out.Locks == nil {
				out.Locks = []store.AppLock{}
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeLockMutationHuman(st.out(), out, st.palette())
			return nil
		},
	}
	cmd.Flags().BoolVar(&current, "current", false, "Lock all currently open non-hard-protected Foreground apps")
	cmd.Flags().StringArrayVar(&except, "except", nil, "Exclude an app from --current (repeatable; name, bundle ID, path, PID, or lock key)")
	return cmd
}

func resolveLockTarget(ctx context.Context, svc *running.Service, target, home string) (running.App, error) {
	app, err := svc.ResolveTarget(ctx, target)
	if err == nil {
		return app, nil
	}
	if !errors.Is(err, running.ErrTargetNotFound) {
		return running.App{}, err
	}
	trimmed := strings.TrimSpace(target)
	expanded := expandUserPath(home, trimmed)
	lower := strings.ToLower(expanded)
	switch {
	case strings.HasPrefix(lower, "bundle:"):
		id := strings.TrimSpace(expanded[len("bundle:"):])
		if id == "" {
			return running.App{}, fmt.Errorf("%w: empty bundle ID", running.ErrInvalidTarget)
		}
		return running.App{BundleID: id, LockKey: running.CanonicalLockKey(id, "", "")}, nil
	case strings.HasPrefix(lower, "path:"):
		path := strings.TrimSpace(expanded[len("path:"):])
		if path == "" {
			return running.App{}, fmt.Errorf("%w: empty app path", running.ErrInvalidTarget)
		}
		path = filepath.Clean(expandUserPath(home, path))
		return running.App{Name: strings.TrimSuffix(filepath.Base(path), ".app"), BundlePath: path, LockKey: running.CanonicalLockKey("", path, "")}, nil
	case strings.HasSuffix(lower, ".app") || (strings.ContainsRune(expanded, '/') && strings.EqualFold(filepath.Ext(expanded), ".app")):
		path := filepath.Clean(expanded)
		name := strings.TrimSuffix(filepath.Base(path), ".app")
		return running.App{Name: name, BundlePath: path, LockKey: running.CanonicalLockKey("", path, "")}, nil
	case looksLikeBundleID(trimmed):
		return running.App{BundleID: trimmed, LockKey: running.CanonicalLockKey(trimmed, "", "")}, nil
	default:
		return running.App{}, err
	}
}

func looksLikeBundleID(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n/") {
		return false
	}
	parts := strings.Split(raw, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	return true
}

func writeLockMutationHuman(out io.Writer, res lockMutationOutput, pal cliPalette) {
	if res.Action == "unlock" {
		if res.Cancelled {
			writeLine(out, "%s", pal.Muted("Unlock cancelled — no app locks were removed."))
			return
		}
		writeLine(out, "%s", pal.Ok(fmt.Sprintf("Unlocked %d app lock(s).", res.Count)))
		for _, key := range res.Removed {
			writeLine(out, "  %s", pal.Muted("- "+key))
		}
		return
	}
	writeLine(out, "%s", pal.Ok(fmt.Sprintf("Locked %d app(s); sweep will leave them running.", res.Count)))
	if len(res.Excluded) > 0 {
		writeLine(out, "  %s", pal.Muted("excluded: "+strings.Join(res.Excluded, ", ")))
	}
	for _, lock := range res.Locks {
		name := lock.AppName
		if name == "" {
			name = lock.BundleID
		}
		if name == "" {
			name = lock.LockKey
		}
		writeLine(out, "  %s %s", pal.Bold(name), pal.Muted("["+lock.LockKey+"]"))
	}
}

func newAppsUnlockSubcommand(st *cliState) *cobra.Command {
	var all, yes bool
	cmd := &cobra.Command{
		Use:     "unlock [target...]",
		Aliases: []string{"unpin"},
		Short:   "Remove persisted app locks",
		Long: `Unlock removes durable app locks for the specified apps (name, bundle ID,
.app path, PID, or lock key). Use --all to clear every lock; in an interactive
terminal --all asks for confirmation unless -y/--yes is passed.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && len(args) > 0 {
				return fmt.Errorf("cli: --all cannot be combined with explicit targets")
			}
			if !all && len(args) == 0 {
				return fmt.Errorf("cli: unlock requires at least one target or --all")
			}
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()

			locks, err := svc.ListLocks(cmd.Context())
			if err != nil {
				return err
			}
			if all {
				if len(locks) > 0 && st.isTTY() && !yes && !st.jsonOutput {
					writeLine(st.out(), "%s", st.palette().Title(fmt.Sprintf("Unlock all app locks (%d)?", len(locks))))
					ok, confErr := confirmPrompt(st, "Remove all persisted app locks?")
					if confErr != nil {
						return confErr
					}
					if !ok {
						out := lockMutationOutput{Action: "unlock", Cancelled: true, Locks: []store.AppLock{}}
						if st.jsonOutput {
							return writeJSON(st.out(), out)
						}
						writeLockMutationHuman(st.out(), out, st.palette())
						return nil
					}
				}
				removed := make([]string, 0, len(locks))
				for _, lock := range locks {
					removed = append(removed, lock.LockKey)
				}
				if len(locks) > 0 {
					if err := svc.UnlockAll(cmd.Context()); err != nil {
						return err
					}
				}
				out := lockMutationOutput{Action: "unlock", Count: len(removed), Removed: removed, Locks: []store.AppLock{}}
				if st.jsonOutput {
					return writeJSON(st.out(), out)
				}
				writeLockMutationHuman(st.out(), out, st.palette())
				return nil
			}

			scan, err := svc.Scan(cmd.Context())
			if err != nil {
				return err
			}
			keys := make([]string, 0, len(args))
			seen := map[string]bool{}
			for _, target := range args {
				key, ok := resolveUnlockTarget(target, locks, scan.Apps)
				if !ok {
					return fmt.Errorf("cli: no app lock matches %q", target)
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				keys = append(keys, key)
			}
			for _, key := range keys {
				if err := svc.Unlock(cmd.Context(), key); err != nil {
					return err
				}
			}
			remaining, err := svc.ListLocks(cmd.Context())
			if err != nil {
				return err
			}
			if remaining == nil {
				remaining = []store.AppLock{}
			}
			out := lockMutationOutput{Action: "unlock", Count: len(keys), Removed: keys, Locks: remaining}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeLockMutationHuman(st.out(), out, st.palette())
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Remove every persisted app lock")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation for --all")
	return cmd
}

func resolveUnlockTarget(target string, locks []store.AppLock, apps []running.App) (string, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	byNorm := make(map[string]string, len(locks))
	for _, lock := range locks {
		byNorm[normalizeLockKey(lock.LockKey)] = lock.LockKey
	}
	if key, ok := byNorm[normalizeLockKey(target)]; ok {
		return key, true
	}
	if app, ok := matchRunningAppToken(apps, target); ok {
		if key, exists := byNorm[normalizeLockKey(app.LockKey)]; exists {
			return key, true
		}
	}
	for _, lock := range locks {
		if lock.BundleID != "" && strings.EqualFold(lock.BundleID, target) {
			return lock.LockKey, true
		}
		if lock.AppName != "" && strings.EqualFold(lock.AppName, target) {
			return lock.LockKey, true
		}
		if lock.BundlePath != "" && strings.EqualFold(filepath.Clean(lock.BundlePath), filepath.Clean(target)) {
			return lock.LockKey, true
		}
	}
	return "", false
}

func resolveExceptKeys(ctx context.Context, svc *running.Service, tokens []string) ([]string, error) {
	if len(tokens) == 0 {
		return nil, nil
	}
	scan, err := svc.Scan(ctx)
	if err != nil {
		return nil, err
	}
	locks, err := svc.ListLocks(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if app, ok := matchRunningAppToken(scan.Apps, token); ok && app.LockKey != "" {
			keys = append(keys, app.LockKey)
			continue
		}
		matchedLock := false
		for _, lock := range locks {
			if strings.EqualFold(lock.LockKey, token) ||
				(lock.BundleID != "" && strings.EqualFold(lock.BundleID, token)) ||
				(lock.AppName != "" && strings.EqualFold(lock.AppName, token)) ||
				(lock.BundlePath != "" && strings.EqualFold(filepath.Clean(lock.BundlePath), filepath.Clean(token))) {
				keys = append(keys, lock.LockKey)
				matchedLock = true
				break
			}
		}
		if matchedLock {
			continue
		}
		keys = append(keys, token)
	}
	return keys, nil
}

func matchRunningAppToken(apps []running.App, token string) (running.App, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return running.App{}, false
	}
	if pid, err := strconv.Atoi(token); err == nil {
		for _, app := range apps {
			if app.PID == pid {
				return app, true
			}
		}
		return running.App{}, false
	}
	normToken := normalizeLockKey(token)
	pathLike := strings.ContainsRune(token, '/') || strings.HasSuffix(strings.ToLower(token), ".app")
	cleanTarget := ""
	if pathLike {
		cleanTarget = filepath.Clean(token)
	}
	for _, app := range apps {
		if app.LockKey != "" && (strings.EqualFold(app.LockKey, token) || normalizeLockKey(app.LockKey) == normToken) {
			return app, true
		}
		if app.BundleID != "" && strings.EqualFold(app.BundleID, token) {
			return app, true
		}
		if app.Name != "" && strings.EqualFold(app.Name, token) {
			return app, true
		}
		if cleanTarget != "" {
			if app.BundlePath != "" && strings.EqualFold(filepath.Clean(app.BundlePath), cleanTarget) {
				return app, true
			}
			if app.ExecPath != "" && strings.EqualFold(filepath.Clean(app.ExecPath), cleanTarget) {
				return app, true
			}
		}
	}
	return running.App{}, false
}

func normalizeLockKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "bundle:"):
		id := strings.TrimSpace(raw[len("bundle:"):])
		if id == "" {
			return ""
		}
		return "bundle:" + strings.ToLower(id)
	case strings.HasPrefix(lower, "path:"):
		p := strings.TrimSpace(raw[len("path:"):])
		if p == "" {
			return ""
		}
		return "path:" + strings.ToLower(filepath.Clean(p))
	case strings.ContainsRune(raw, '/'):
		return "path:" + strings.ToLower(filepath.Clean(raw))
	default:
		return "bundle:" + strings.ToLower(raw)
	}
}

// ---- sweep ----

type terminateResultOutput struct {
	PID      int                     `json:"pid"`
	Name     string                  `json:"name,omitempty"`
	BundleID string                  `json:"bundle_id,omitempty"`
	LockKey  string                  `json:"lock_key,omitempty"`
	Status   running.TerminateStatus `json:"status"`
	Outcome  string                  `json:"outcome"`
	Detail   string                  `json:"detail,omitempty"`
}

type sweepOutput struct {
	GeneratedAt          time.Time               `json:"generated_at"`
	Supported            bool                    `json:"supported"`
	Diagnostic           string                  `json:"diagnostic,omitempty"`
	DryRun               bool                    `json:"dry_run"`
	Applied              bool                    `json:"applied"`
	Cancelled            bool                    `json:"cancelled,omitempty"`
	Force                bool                    `json:"force"`
	Timeout              time.Duration           `json:"timeout,omitempty"`
	Targets              []running.App           `json:"targets"`
	Skipped              []running.SkippedApp    `json:"skipped,omitempty"`
	Results              []terminateResultOutput `json:"results"`
	EstimatedMemoryBytes int64                   `json:"estimated_memory_bytes"`
	UserLockCount        int                     `json:"user_lock_count"`
	SkippedLocked        int                     `json:"skipped_locked"`
	SkippedProtected     int                     `json:"skipped_protected"`
	Hint                 string                  `json:"hint,omitempty"`
}

func outcomeForStatus(status running.TerminateStatus) string {
	switch status {
	case running.TerminateTerminated:
		return "quit"
	case running.TerminateForceQuit:
		return "force_quit"
	case running.TerminateNeedsAttention:
		return "needs_attention"
	case running.TerminateAlreadyExited:
		return "already_exited"
	case running.TerminateFailed:
		return "failed"
	case running.TerminateSkipped:
		return "skipped"
	default:
		return string(status)
	}
}

func enrichTerminateResults(results []running.TerminateResult, targets []running.App) []terminateResultOutput {
	byPID := make(map[int]running.App, len(targets))
	for _, app := range targets {
		byPID[app.PID] = app
	}
	out := make([]terminateResultOutput, 0, len(results))
	for _, result := range results {
		item := terminateResultOutput{
			PID:     result.PID,
			LockKey: result.LockKey,
			Status:  result.Status,
			Outcome: outcomeForStatus(result.Status),
			Detail:  result.Detail,
		}
		if app, ok := byPID[result.PID]; ok {
			item.Name = app.Name
			item.BundleID = app.BundleID
			if item.LockKey == "" {
				item.LockKey = app.LockKey
			}
		}
		out = append(out, item)
	}
	return out
}

func newAppsSweepSubcommand(st *cliState) *cobra.Command {
	var dryRun, yes, force bool
	var except []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "sweep",
		Short: "Quit all unlocked, non-hard-protected Foreground apps in one shot",
		Long: `Sweep quits every running Foreground app that is neither locked nor
hard/host protected. UIElement and BackgroundOnly processes are never touched.
Hard-protected system apps and the hosting terminal are always skipped, even
with --force.

In an interactive terminal the preview lists targets, estimated memory, and
skipped locked/protected counts, then asks for confirmation unless -y/--yes is
passed. Pass -n/--dry-run for a zero-mutation preview.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if timeout < 0 {
				return fmt.Errorf("cli: --timeout must not be negative")
			}
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()

			excludeKeys, err := resolveExceptKeys(cmd.Context(), svc, except)
			if err != nil {
				return err
			}
			plan, err := svc.PlanSweep(cmd.Context(), running.SweepOptions{
				Force:       force,
				Timeout:     timeout,
				ExcludeKeys: excludeKeys,
			})
			if err != nil {
				return err
			}
			locks, err := svc.ListLocks(cmd.Context())
			if err != nil {
				return err
			}
			out := newSweepOutput(plan, dryRun, len(locks))
			if dryRun {
				if st.jsonOutput {
					return writeJSON(st.out(), out)
				}
				writeSweepPreviewHuman(st.out(), out, st.palette())
				writeLine(st.out(), "%s", st.palette().Muted("Dry run — no apps were quit."))
				return nil
			}

			if !st.jsonOutput {
				writeSweepPreviewHuman(st.out(), out, st.palette())
			}
			if len(plan.Targets) > 0 && st.isTTY() && !yes && !st.jsonOutput {
				ok, confErr := confirmPrompt(st, fmt.Sprintf("Quit %d app(s)?", len(plan.Targets)))
				if confErr != nil {
					return confErr
				}
				if !ok {
					out.Cancelled = true
					if st.jsonOutput {
						return writeJSON(st.out(), out)
					}
					writeLine(st.out(), "%s", st.palette().Muted("Sweep cancelled — no apps were quit."))
					return nil
				}
			}

			if len(plan.Targets) == 0 {
				out.Applied = true
				if st.jsonOutput {
					return writeJSON(st.out(), out)
				}
				writeLine(st.out(), "%s", st.palette().Muted("No eligible apps to quit."))
				return nil
			}
			result, err := svc.ExecuteSweep(cmd.Context(), plan)
			if err != nil {
				return err
			}
			out.Applied = true
			out.Results = enrichTerminateResults(result.Results, plan.Targets)
			if needsAttention(out.Results) {
				out.Hint = "Some apps need attention; re-run with --force to force quit them."
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeSweepResultsHuman(st.out(), out, st.palette())
			return nil
		},
	}
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "Preview sweep targets without quitting anything")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "Force quit (SIGKILL) targets that need attention (never bypasses hard protection or user locks)")
	cmd.Flags().StringArrayVar(&except, "except", nil, "Exclude an app from this sweep (repeatable; name, bundle ID, path, PID, or lock key)")
	cmd.Flags().DurationVar(&timeout, "timeout", running.DefaultGracefulTimeout, "How long to wait for apps to quit")
	return cmd
}

func newSweepCommand(st *cliState) *cobra.Command {
	return newAppsSweepSubcommand(st)
}

func newSweepOutput(plan running.SweepPlan, dryRun bool, lockCount int) sweepOutput {
	out := sweepOutput{
		GeneratedAt:   plan.GeneratedAt,
		Supported:     plan.Supported,
		Diagnostic:    plan.Diagnostic,
		DryRun:        dryRun,
		Force:         plan.Force,
		Timeout:       plan.Timeout,
		Targets:       plan.Targets,
		Skipped:       plan.Skipped,
		Results:       []terminateResultOutput{},
		UserLockCount: lockCount,
	}
	if out.Targets == nil {
		out.Targets = []running.App{}
	}
	for _, target := range plan.Targets {
		out.EstimatedMemoryBytes += target.RSSBytes
	}
	for _, skip := range plan.Skipped {
		switch skip.Reason {
		case running.SkipLocked:
			out.SkippedLocked++
		case running.SkipProtected:
			out.SkippedProtected++
		}
	}
	if lockCount == 0 {
		out.Hint = "No user locks yet — run 'ddup apps lock --current' to pin apps you want to keep open."
	}
	return out
}

func writeSweepPreviewHuman(out io.Writer, res sweepOutput, pal cliPalette) {
	title := "Sweep plan"
	if res.DryRun {
		title = "Dry run preview (sweep)"
	}
	writeLine(out, "%s", pal.Title(title))
	if !res.Supported && res.Diagnostic != "" {
		writeLine(out, "  %s", pal.Warn(res.Diagnostic))
	}
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("targets: %d · estimated memory freed: %s · skipped: %d locked, %d protected",
		len(res.Targets), formatBytes(res.EstimatedMemoryBytes), res.SkippedLocked, res.SkippedProtected)))
	if len(res.Targets) == 0 {
		writeLine(out, "  %s", pal.Muted("(no eligible apps to quit)"))
	} else {
		for _, app := range res.Targets {
			name := app.Name
			if name == "" {
				name = app.LockKey
			}
			bundle := app.BundleID
			if bundle == "" {
				bundle = app.LockKey
			}
			writeLine(out, "  %s %s %s", pal.Bold(name), pal.Muted(fmt.Sprintf("(PID %d)", app.PID)),
				pal.Muted(fmt.Sprintf("%s · %s", formatBytes(app.RSSBytes), bundle)))
		}
	}
	if res.UserLockCount == 0 {
		writeLine(out, "%s", pal.Accent("Tip: no user locks yet — run 'ddup apps lock --current' to protect apps you want to keep open."))
	}
}

func needsAttention(results []terminateResultOutput) bool {
	for _, r := range results {
		if r.Status == running.TerminateNeedsAttention || r.Outcome == "needs_attention" {
			return true
		}
	}
	return false
}

func writeSweepResultsHuman(out io.Writer, res sweepOutput, pal cliPalette) {
	writeLine(out, "%s", pal.Title(fmt.Sprintf("Sweep results (%d apps):", len(res.Results))))
	writeTerminateResultLines(out, res.Results, pal)
	if res.Hint != "" {
		writeLine(out, "%s", pal.Warn(res.Hint))
	}
}

func writeTerminateResultLines(out io.Writer, results []terminateResultOutput, pal cliPalette) {
	if len(results) == 0 {
		writeLine(out, "  %s", pal.Muted("(no results)"))
		return
	}
	for _, r := range results {
		label := r.Outcome
		if label == "" {
			label = outcomeForStatus(r.Status)
		}
		badge := pal.Ok("[" + label + "]")
		switch label {
		case "needs_attention", "skipped":
			badge = pal.Warn("[" + label + "]")
		case "failed":
			badge = pal.Danger("[" + label + "]")
		}
		name := r.Name
		if name == "" {
			name = r.LockKey
		}
		if name == "" {
			name = fmt.Sprintf("PID %d", r.PID)
		}
		detail := ""
		if r.Detail != "" {
			detail = " " + pal.Muted("— "+r.Detail)
		}
		writeLine(out, "  %s %s %s%s", badge, pal.Bold(name), pal.Muted(fmt.Sprintf("(PID %d)", r.PID)), detail)
	}
}

// ---- quit ----

type quitOutput struct {
	GeneratedAt time.Time               `json:"generated_at"`
	Supported   bool                    `json:"supported"`
	Diagnostic  string                  `json:"diagnostic,omitempty"`
	DryRun      bool                    `json:"dry_run"`
	Applied     bool                    `json:"applied"`
	Cancelled   bool                    `json:"cancelled,omitempty"`
	Force       bool                    `json:"force"`
	Timeout     time.Duration           `json:"timeout,omitempty"`
	Target      *running.App            `json:"target,omitempty"`
	Targets     []running.App           `json:"targets"`
	Results     []terminateResultOutput `json:"results"`
	Hint        string                  `json:"hint,omitempty"`
}

func newAppsQuitSubcommand(st *cliState) *cobra.Command {
	var dryRun, yes, force bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:     "quit <target...>",
		Aliases: []string{"close"},
		Short:   "Quit specified running apps safely (hard-protected targets are always refused)",
		Long: `Quit resolves each target (name, bundle ID, path, PID, or lock key) to a
running app, plans via running.PlanQuit, then executes via ExecuteQuit.

Hard/host-protected apps are always refused. User-locked apps are refused by
default; --force allows quitting a locked app only for a single explicit target
(and uses SIGKILL). Use -n/--dry-run for a zero-mutation preview.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 0 {
				return fmt.Errorf("cli: --timeout must not be negative")
			}
			svc, cleanup, err := runningService(st)
			if err != nil {
				return err
			}
			defer cleanup()

			apps := make([]running.App, 0, len(args))
			seenPID := map[int]bool{}
			for _, target := range args {
				app, resolveErr := svc.ResolveTarget(cmd.Context(), target)
				if resolveErr != nil {
					return resolveErr
				}
				if seenPID[app.PID] {
					continue
				}
				seenPID[app.PID] = true
				apps = append(apps, app)
			}
			if len(apps) > 1 && force {
				for _, app := range apps {
					if app.Locked {
						return fmt.Errorf("%w: %s is locked; --force can only bypass a lock for a single-target quit", running.ErrLockedTarget, app.LockKey)
					}
				}
			}

			plans := make([]running.QuitPlan, 0, len(apps))
			for _, app := range apps {
				plan, planErr := svc.PlanQuit(cmd.Context(), app, running.QuitOptions{Force: force, Timeout: timeout})
				if planErr != nil {
					return planErr
				}
				plans = append(plans, plan)
			}
			out := quitOutput{
				DryRun:  dryRun,
				Force:   force,
				Timeout: timeout,
				Targets: apps,
				Results: []terminateResultOutput{},
			}
			if len(plans) > 0 {
				out.GeneratedAt = plans[0].GeneratedAt
				out.Supported = plans[0].Supported
				out.Diagnostic = plans[0].Diagnostic
				out.Timeout = plans[0].Timeout
			}
			if len(apps) == 1 {
				target := apps[0]
				out.Target = &target
			}
			if dryRun {
				if st.jsonOutput {
					return writeJSON(st.out(), out)
				}
				writeQuitPreviewHuman(st.out(), out, st.palette())
				writeLine(st.out(), "%s", st.palette().Muted("Dry run — no apps were quit."))
				return nil
			}

			if !st.jsonOutput {
				writeQuitPreviewHuman(st.out(), out, st.palette())
			}
			if st.isTTY() && !yes && !st.jsonOutput {
				ok, confErr := confirmPrompt(st, fmt.Sprintf("Quit %d app(s)?", len(apps)))
				if confErr != nil {
					return confErr
				}
				if !ok {
					out.Cancelled = true
					if st.jsonOutput {
						return writeJSON(st.out(), out)
					}
					writeLine(st.out(), "%s", st.palette().Muted("Quit cancelled — no apps were quit."))
					return nil
				}
			}

			results := make([]running.TerminateResult, 0, len(plans))
			for _, plan := range plans {
				result, execErr := svc.ExecuteQuit(cmd.Context(), plan)
				if execErr != nil {
					return execErr
				}
				results = append(results, result)
			}
			out.Applied = true
			out.Results = enrichTerminateResults(results, apps)
			if needsAttention(out.Results) {
				out.Hint = "Some apps need attention; re-run with --force to force quit them."
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeLine(st.out(), "%s", st.palette().Title(fmt.Sprintf("Quit results (%d apps):", len(out.Results))))
			writeTerminateResultLines(st.out(), out.Results, st.palette())
			if out.Hint != "" {
				writeLine(st.out(), "%s", st.palette().Warn(out.Hint))
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "Preview quit targets without quitting anything")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "Force quit (SIGKILL); allows a locked app only for a single explicit target")
	cmd.Flags().DurationVar(&timeout, "timeout", running.DefaultGracefulTimeout, "How long to wait for apps to quit")
	return cmd
}

func writeQuitPreviewHuman(out io.Writer, res quitOutput, pal cliPalette) {
	title := "Quit plan"
	if res.DryRun {
		title = "Dry run preview (quit)"
	}
	writeLine(out, "%s", pal.Title(title))
	if !res.Supported && res.Diagnostic != "" {
		writeLine(out, "  %s", pal.Warn(res.Diagnostic))
	}
	if res.Force {
		writeLine(out, "  %s", pal.Warn("mode: force quit (SIGKILL)"))
	}
	for _, app := range res.Targets {
		name := app.Name
		if name == "" {
			name = app.LockKey
		}
		bundle := app.BundleID
		if bundle == "" {
			bundle = app.LockKey
		}
		writeLine(out, "  %s %s", pal.Bold(name), pal.Muted(fmt.Sprintf("(PID %d) · %s", app.PID, bundle)))
	}
}

func confirmPrompt(st *cliState, prompt string) (bool, error) {
	_, _ = fmt.Fprintf(st.out(), "%s [y/N] ", prompt)
	reader := bufio.NewReader(st.in())
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("cli: read confirmation: %w", err)
	}
	writeLine(st.out(), "")
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
