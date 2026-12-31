package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

// RunningService is the shared-core running-app surface consumed by the
// desktop bridge. *running.Service satisfies it; tests inject a deterministic
// fake through BridgeOptions.RunningService so no real processes are touched.
type RunningService interface {
	Scan(ctx context.Context) (running.ScanResult, error)
	ListLocks(ctx context.Context) ([]store.AppLock, error)
	Lock(ctx context.Context, app running.App) (store.AppLock, error)
	Unlock(ctx context.Context, lockKey string) error
	LockAllCurrent(ctx context.Context, excludeKeys []string) ([]store.AppLock, error)
	PlanSweep(ctx context.Context, opts running.SweepOptions) (running.SweepPlan, error)
	ExecuteSweep(ctx context.Context, plan running.SweepPlan) (running.SweepResult, error)
}

var _ RunningService = (*running.Service)(nil)

func (b *Bridge) runningService() (RunningService, error) {
	b.mu.RLock()
	svc := b.running
	b.mu.RUnlock()
	if svc == nil {
		return nil, errors.New("ddup-app: running-app service is not available")
	}
	return svc, nil
}

func runningAppDTO(app running.App) RunningAppDTO {
	return RunningAppDTO{
		PID:           app.PID,
		Name:          app.Name,
		BundleID:      app.BundleID,
		BundlePath:    app.BundlePath,
		ExecPath:      app.ExecPath,
		Type:          string(app.Type),
		Hidden:        app.Hidden,
		InFront:       app.InFront,
		CPUPercent:    app.CPUPercent,
		RSSBytes:      app.RSSBytes,
		LockKey:       app.LockKey,
		Locked:        app.Locked,
		Protected:     app.Protected,
		ProtectReason: app.ProtectReason,
	}
}

func appLockDTO(lock store.AppLock) AppLockDTO {
	return AppLockDTO{
		LockKey:    lock.LockKey,
		BundleID:   lock.BundleID,
		AppName:    lock.AppName,
		BundlePath: lock.BundlePath,
		CreatedAt:  lock.CreatedAt,
	}
}

type runningGroup struct {
	locked    bool
	protected bool
	rssBytes  int64
}

// runningSummary counts unique apps by lock key (multiple instances of one app
// are one app) and sums reclaimable memory across unlocked, unprotected apps.
func runningSummary(apps []RunningAppDTO) RunningAppsSummaryDTO {
	groups := make(map[string]*runningGroup)
	order := make([]string, 0)
	for _, app := range apps {
		key := app.LockKey
		if key == "" {
			key = fmt.Sprintf("pid:%d", app.PID)
		}
		g, ok := groups[key]
		if !ok {
			g = &runningGroup{}
			groups[key] = g
			order = append(order, key)
		}
		if app.Locked {
			g.locked = true
		}
		if app.Protected {
			g.protected = true
		}
		g.rssBytes += app.RSSBytes
	}
	summary := RunningAppsSummaryDTO{Total: len(order)}
	for _, key := range order {
		g := groups[key]
		if g.locked {
			summary.Locked++
		}
		if g.protected {
			summary.Protected++
		}
		if !g.locked && !g.protected {
			summary.Unlocked++
			summary.ReclaimableBytes += g.rssBytes
		}
	}
	return summary
}

func runningAppsSnapshotDTO(scan running.ScanResult, locks []store.AppLock) RunningAppsSnapshotDTO {
	apps := make([]RunningAppDTO, 0, len(scan.Apps))
	for _, app := range scan.Apps {
		if app.Type != running.TypeForeground {
			continue
		}
		apps = append(apps, runningAppDTO(app))
	}
	lockDTOs := make([]AppLockDTO, 0, len(locks))
	for _, lock := range locks {
		lockDTOs = append(lockDTOs, appLockDTO(lock))
	}
	return RunningAppsSnapshotDTO{
		Apps:       apps,
		Locks:      lockDTOs,
		Summary:    runningSummary(apps),
		Supported:  scan.Supported,
		Diagnostic: scan.Diagnostic,
		Platform:   scan.Platform,
		ScannedAt:  scan.ScannedAt,
	}
}

func sweepTimeout(force bool, timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	if force {
		return running.DefaultForceTimeout
	}
	return running.DefaultGracefulTimeout
}

func sweepSkippedDTOs(in []running.SkippedApp) []SweepSkippedDTO {
	out := make([]SweepSkippedDTO, 0, len(in))
	for _, skipped := range in {
		out = append(out, SweepSkippedDTO{
			App:    runningAppDTO(skipped.App),
			Reason: string(skipped.Reason),
			Detail: skipped.Detail,
		})
	}
	return out
}

func sweepTargetDTOs(in []running.App) []RunningAppDTO {
	out := make([]RunningAppDTO, 0, len(in))
	for _, app := range in {
		out = append(out, runningAppDTO(app))
	}
	return out
}

func sweepReportDTO(plan running.SweepPlan, result *running.SweepResult, dryRun bool) SweepReportDTO {
	report := SweepReportDTO{
		DryRun:         dryRun,
		Supported:      plan.Supported,
		Diagnostic:     plan.Diagnostic,
		Force:          plan.Force,
		TimeoutMs:      sweepTimeout(plan.Force, plan.Timeout).Milliseconds(),
		Targets:        sweepTargetDTOs(plan.Targets),
		Skipped:        sweepSkippedDTOs(plan.Skipped),
		Results:        []SweepResultDTO{},
		NeedsAttention: []SweepResultDTO{},
	}
	if dryRun || result == nil {
		return report
	}
	if result.Timeout > 0 {
		report.TimeoutMs = result.Timeout.Milliseconds()
	}
	report.Force = result.Force
	for i, r := range result.Results {
		lockKey := r.LockKey
		if lockKey == "" && i < len(plan.Targets) {
			lockKey = plan.Targets[i].LockKey
		}
		dto := SweepResultDTO{
			PID:     r.PID,
			LockKey: lockKey,
			Status:  string(r.Status),
			Detail:  r.Detail,
		}
		report.Results = append(report.Results, dto)
		switch r.Status {
		case running.TerminateNeedsAttention:
			report.NeedsAttention = append(report.NeedsAttention, dto)
		case running.TerminateTerminated:
			report.Terminated++
		case running.TerminateForceQuit:
			report.ForceQuit++
		case running.TerminateAlreadyExited:
			report.AlreadyExited++
		case running.TerminateFailed:
			report.Failed++
		}
	}
	return report
}

func (b *Bridge) runningSnapshot(ctx context.Context) (RunningAppsSnapshotDTO, error) {
	svc, err := b.runningService()
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	scan, err := svc.Scan(ctx)
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	locks, err := svc.ListLocks(ctx)
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	return runningAppsSnapshotDTO(scan, locks), nil
}

// GetRunningApps returns the current Foreground app snapshot, saved locks,
// and summary counts without mutating anything.
func (b *Bridge) GetRunningApps() (RunningAppsSnapshotDTO, error) {
	return b.runningSnapshot(b.ctx)
}

func sameLockKey(a, c string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(c))
}

func findRunningApp(apps []running.App, lockKey string, pid int) (running.App, bool) {
	for _, app := range apps {
		if app.Type != running.TypeForeground {
			continue
		}
		if pid > 0 && app.PID == pid {
			return app, true
		}
		if strings.TrimSpace(lockKey) != "" && sameLockKey(app.LockKey, lockKey) {
			return app, true
		}
	}
	return running.App{}, false
}

// SetAppLock locks or unlocks one running app and broadcasts the refreshed
// running-app snapshot.
func (b *Bridge) SetAppLock(req SetAppLockRequestDTO) (RunningAppsSnapshotDTO, error) {
	if err := b.beginExecution(); err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	defer b.endExecution()
	svc, err := b.runningService()
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	lockKey := strings.TrimSpace(req.LockKey)
	if req.Locked {
		scan, err := svc.Scan(b.ctx)
		if err != nil {
			return RunningAppsSnapshotDTO{}, err
		}
		app, ok := findRunningApp(scan.Apps, lockKey, req.PID)
		if !ok {
			target := lockKey
			if target == "" && req.PID > 0 {
				target = fmt.Sprintf("PID %d", req.PID)
			}
			return RunningAppsSnapshotDTO{}, fmt.Errorf("ddup-app: running app %q was not found", target)
		}
		if _, err := svc.Lock(b.ctx, app); err != nil {
			return RunningAppsSnapshotDTO{}, err
		}
	} else {
		if lockKey == "" && req.PID > 0 {
			scan, err := svc.Scan(b.ctx)
			if err != nil {
				return RunningAppsSnapshotDTO{}, err
			}
			if app, ok := findRunningApp(scan.Apps, "", req.PID); ok {
				lockKey = app.LockKey
			}
		}
		if lockKey == "" {
			return RunningAppsSnapshotDTO{}, fmt.Errorf("%w: lock key is required", store.ErrInvalidAppLock)
		}
		if err := svc.Unlock(b.ctx, lockKey); err != nil {
			return RunningAppsSnapshotDTO{}, err
		}
	}
	snap, err := b.runningSnapshot(b.ctx)
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	b.emitEvent(EventRunningApps, snap)
	return snap, nil
}

// LockCurrentApps locks every current non-hard-protected Foreground app (with
// optional exclusions), then broadcasts the refreshed running-app snapshot.
func (b *Bridge) LockCurrentApps(req LockCurrentAppsRequestDTO) (RunningAppsSnapshotDTO, error) {
	if err := b.beginExecution(); err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	defer b.endExecution()
	svc, err := b.runningService()
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	if _, err := svc.LockAllCurrent(b.ctx, req.ExcludeKeys); err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	snap, err := b.runningSnapshot(b.ctx)
	if err != nil {
		return RunningAppsSnapshotDTO{}, err
	}
	b.emitEvent(EventRunningApps, snap)
	return snap, nil
}

// SweepApps previews (dryRun) or executes a safe sweep of unlocked Foreground
// apps. Execution is guarded by beginExecution/endExecution and broadcasts
// EventRunningApps after completion.
func (b *Bridge) SweepApps(req SweepAppsRequestDTO) (SweepReportDTO, error) {
	if !req.DryRun {
		if err := b.beginExecution(); err != nil {
			return SweepReportDTO{}, err
		}
		defer b.endExecution()
	}
	svc, err := b.runningService()
	if err != nil {
		return SweepReportDTO{}, err
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout < 0 {
		timeout = 0
	}
	plan, err := svc.PlanSweep(b.ctx, running.SweepOptions{
		Force:       req.Force,
		Timeout:     timeout,
		ExcludeKeys: req.ExcludeKeys,
		OnlyKeys:    req.OnlyKeys,
	})
	if err != nil {
		return SweepReportDTO{}, err
	}
	if req.DryRun {
		return sweepReportDTO(plan, nil, true), nil
	}
	result, err := svc.ExecuteSweep(b.ctx, plan)
	report := sweepReportDTO(plan, &result, false)
	if snap, snapErr := b.runningSnapshot(b.ctx); snapErr == nil {
		b.emitEvent(EventRunningApps, snap)
	}
	if err != nil {
		return report, err
	}
	return report, nil
}
