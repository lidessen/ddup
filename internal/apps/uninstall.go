package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// PlanUninstall builds a strictly read-only dry-run uninstall plan for the
// given targets, enforcing system-app protection, PathGuard checks, running
// app checks, and Homebrew reverse-dependency guards.
func PlanUninstall(ctx context.Context, targets []string, opts UninstallOptions) (*UninstallPlan, error) {
	if len(targets) == 0 {
		return nil, errors.New("apps: at least one target is required")
	}
	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	guard := opts.Guard
	if guard == nil {
		var err error
		guard, err = safety.NewPathGuard(safety.Options{HomeDir: opts.HomeDir})
		if err != nil {
			return nil, err
		}
	}

	plan := &UninstallPlan{
		GeneratedAt: nowFunc(opts.Now),
		DryRun:      opts.DryRun,
		WithData:    opts.WithData,
		Permanent:   opts.Permanent,
		Force:       opts.Force,
		Items:       make([]UninstallPlanItem, 0, len(targets)),
	}

	discoverOpts := DiscoverOptions{
		HomeDir:       opts.HomeDir,
		AppDirs:       opts.AppDirs,
		IncludeDeps:   true,
		WithLeftovers: false,
		Now:           opts.Now,
		Runner:        opts.Runner,
		Guard:         guard,
	}

	seenIDs := make(map[string]struct{}, len(targets))
	for _, rawTarget := range targets {
		item, diags, err := Inspect(ctx, rawTarget, discoverOpts)
		plan.Diagnostics = append(plan.Diagnostics, diags...)
		if err != nil {
			return nil, err
		}
		if _, dup := seenIDs[item.ID]; dup {
			continue
		}
		seenIDs[item.ID] = struct{}{}

		pi := buildPlanItem(*item, opts, guard)
		plan.Items = append(plan.Items, pi)
		plan.TotalItems++
		if pi.Allowed {
			plan.AllowedItems++
			plan.EstimatedBytes += pi.EstimatedSize
		} else {
			plan.BlockedItems++
		}
	}
	return plan, nil
}

func buildPlanItem(item SoftwareItem, opts UninstallOptions, guard *safety.PathGuard) UninstallPlanItem {
	pi := UninstallPlanItem{
		Item:    item,
		Allowed: true,
	}
	if item.Protected {
		pi.Allowed = false
		pi.BlockedReason = item.ProtectReason
		if pi.BlockedReason == "" {
			pi.BlockedReason = "item is protected from uninstallation"
		}
		return pi
	}
	if item.Running && !opts.Force {
		pi.Allowed = false
		pi.BlockedReason = fmt.Sprintf("%s is currently running; quit it first or pass --force", item.Name)
		return pi
	}
	if item.Kind == KindBrewFormula && len(item.RequiredBy) > 0 && !opts.Force {
		pi.Allowed = false
		pi.BlockedReason = fmt.Sprintf("required by %s (pass --force to ignore dependencies)", strings.Join(item.RequiredBy, ", "))
		return pi
	}

	fsAction := ActionTrash
	if opts.Permanent {
		fsAction = ActionRemove
	}

	// Primary removal action.
	switch item.Kind {
	case KindApp:
		if item.BrewCask != "" {
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    item.Path,
				Command:   "brew",
				Args:      []string{"uninstall", "--cask", item.BrewCask},
				Env:       []string{"HOMEBREW_NO_ENV_HINTS=1"},
				SizeBytes: item.SizeBytes,
			})
		} else {
			act := plannedFSAction(fsAction, item.Path, "", item.SizeBytes, guard)
			if act.Blocked {
				pi.Allowed = false
				pi.BlockedReason = act.Reason
				return pi
			}
			pi.Actions = append(pi.Actions, act)
		}
	case KindBrewCask:
		token := item.BrewCask
		if token == "" {
			token = item.Metadata["token"]
		}
		pi.Actions = append(pi.Actions, PlannedAction{
			Type:      ActionCommand,
			Target:    token,
			Command:   "brew",
			Args:      []string{"uninstall", "--cask", token},
			Env:       []string{"HOMEBREW_NO_ENV_HINTS=1"},
			SizeBytes: item.SizeBytes,
		})
	case KindBrewFormula:
		args := []string{"uninstall", "--formula"}
		if opts.Force && len(item.RequiredBy) > 0 {
			args = append(args, "--ignore-dependencies")
		}
		args = append(args, item.Name)
		pi.Actions = append(pi.Actions, PlannedAction{
			Type:      ActionCommand,
			Target:    item.Name,
			Command:   "brew",
			Args:      args,
			Env:       []string{"HOMEBREW_NO_ENV_HINTS=1"},
			SizeBytes: item.SizeBytes,
		})
	case KindToolchain:
		switch item.Manager {
		case "mise":
			spec := item.Metadata["spec"]
			if spec == "" {
				spec = item.Name
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    spec,
				Command:   "mise",
				Args:      []string{"uninstall", spec},
				SizeBytes: item.SizeBytes,
			})
		case "rustup":
			tc := item.Metadata["toolchain"]
			if tc == "" {
				tc = item.Version
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    tc,
				Command:   "rustup",
				Args:      []string{"toolchain", "uninstall", tc},
				SizeBytes: item.SizeBytes,
			})
		case "simctl":
			rtID := item.Metadata["runtime_id"]
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    item.Name,
				Command:   "xcrun",
				Args:      []string{"simctl", "runtime", "delete", rtID},
				SizeBytes: item.SizeBytes,
			})
		default:
			act := plannedFSAction(fsAction, item.Path, "", item.SizeBytes, guard)
			if act.Blocked {
				pi.Allowed = false
				pi.BlockedReason = act.Reason
				return pi
			}
			pi.Actions = append(pi.Actions, act)
		}
	case KindCLI:
		switch item.Manager {
		case "npm":
			pkg := item.Metadata["package"]
			if pkg == "" {
				pkg = item.Name
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    pkg,
				Command:   "npm",
				Args:      []string{"uninstall", "-g", pkg},
				SizeBytes: item.SizeBytes,
			})
		case "uv":
			pkg := item.Metadata["package"]
			if pkg == "" {
				pkg = item.Name
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    pkg,
				Command:   "uv",
				Args:      []string{"tool", "uninstall", pkg},
				SizeBytes: item.SizeBytes,
			})
		case "pipx":
			pkg := item.Metadata["package"]
			if pkg == "" {
				pkg = item.Name
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    pkg,
				Command:   "pipx",
				Args:      []string{"uninstall", pkg},
				SizeBytes: item.SizeBytes,
			})
		case "gh":
			ext := item.Metadata["ext"]
			if ext == "" {
				ext = strings.TrimPrefix(item.Name, "gh-")
			}
			pi.Actions = append(pi.Actions, PlannedAction{
				Type:      ActionCommand,
				Target:    item.Name,
				Command:   "gh",
				Args:      []string{"extension", "remove", ext},
				SizeBytes: item.SizeBytes,
			})
		default:
			act := plannedFSAction(fsAction, item.Path, "", item.SizeBytes, guard)
			if act.Blocked {
				pi.Allowed = false
				pi.BlockedReason = act.Reason
				return pi
			}
			pi.Actions = append(pi.Actions, act)
		}
	}

	// Associated/leftover files: regenerable caches/logs are included by default;
	// durable user data/preferences/containers/zap paths require --with-data.
	for _, af := range item.AssociatedFiles {
		if af.Kind.IsRegenerable() || opts.WithData {
			act := plannedFSAction(fsAction, af.Path, af.Kind, af.SizeBytes, guard)
			pi.Actions = append(pi.Actions, act)
		} else {
			pi.KeptData = append(pi.KeptData, af)
		}
	}

	for _, act := range pi.Actions {
		if !act.Blocked {
			pi.EstimatedSize += act.SizeBytes
		}
	}
	return pi
}

func plannedFSAction(actType ActionType, target string, kind AssociatedKind, size int64, guard *safety.PathGuard) PlannedAction {
	act := PlannedAction{
		Type:      actType,
		Target:    target,
		Kind:      kind,
		SizeBytes: size,
	}
	if guard != nil {
		if err := guard.Check(target); err != nil {
			act.Blocked = true
			act.Reason = err.Error()
		}
	}
	return act
}

// ExecuteUninstall executes an UninstallPlan. When opts.DryRun is true nothing
// is mutated and no lock or audit record is written.
func ExecuteUninstall(ctx context.Context, plan *UninstallPlan, opts UninstallOptions) (*UninstallReport, error) {
	if plan == nil {
		return nil, errors.New("apps: nil uninstall plan")
	}
	started := nowFunc(opts.Now)
	report := &UninstallReport{
		StartedAt: started,
		DryRun:    opts.DryRun,
		WithData:  plan.WithData,
		Permanent: plan.Permanent,
		Items:     make([]UninstallItemResult, 0, len(plan.Items)),
	}

	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	trashDir := opts.TrashDir
	if trashDir == "" {
		trashDir = filepath.Join(opts.HomeDir, ".Trash")
	}
	guard := opts.Guard
	if guard == nil {
		var err error
		guard, err = safety.NewPathGuard(safety.Options{HomeDir: opts.HomeDir})
		if err != nil {
			return nil, err
		}
	}
	runner := defaultRunner(opts.Runner)

	if !opts.DryRun && opts.Store != nil {
		lock, err := store.TryAcquireProcessLock(store.LockPathForDB(opts.Store.Path()))
		if err != nil {
			return nil, fmt.Errorf("apps: acquire process lock: %w", err)
		}
		defer func() { _ = lock.Release() }()
	}

	for _, pi := range plan.Items {
		ir := UninstallItemResult{
			Item:          pi.Item,
			BlockedReason: pi.BlockedReason,
			Results:       make([]ActionResult, 0, len(pi.Actions)),
		}
		if !pi.Allowed {
			ir.Status = "blocked"
			report.Items = append(report.Items, ir)
			continue
		}
		if opts.DryRun {
			ir.Status = "dry_run"
			for _, act := range pi.Actions {
				st := "dry_run"
				if act.Blocked {
					st = "blocked"
				}
				ir.Results = append(ir.Results, ActionResult{
					Action: act,
					Status: st,
					Error:  act.Reason,
				})
			}
			report.Items = append(report.Items, ir)
			continue
		}

		okCount := 0
		failCount := 0
		for _, act := range pi.Actions {
			ar := executePlannedAction(ctx, act, trashDir, guard, runner)
			ir.Results = append(ir.Results, ar)
			switch ar.Status {
			case "ok":
				okCount++
				ir.BytesReclaimed += ar.BytesReclaimed
			case "failed":
				failCount++
			}
		}
		switch {
		case failCount == 0:
			ir.Status = "ok"
		case okCount > 0:
			ir.Status = "partial"
		default:
			ir.Status = "failed"
		}
		report.BytesReclaimed += ir.BytesReclaimed
		report.Items = append(report.Items, ir)

		if opts.Store != nil {
			metaJSON, _ := json.Marshal(map[string]any{
				"software_kind": pi.Item.Kind,
				"manager":       pi.Item.Manager,
				"version":       pi.Item.Version,
				"with_data":     plan.WithData,
				"permanent":     plan.Permanent,
			})
			rec := store.AuditRecord{
				EntryID:        pi.Item.ID,
				Kind:           "cleanup",
				Action:         "uninstall",
				Risk:           "caution",
				Target:         pi.Item.Path,
				BytesReclaimed: ir.BytesReclaimed,
				Status:         ir.Status,
				DryRun:         false,
				MetadataJSON:   string(metaJSON),
				CreatedAt:      nowFunc(opts.Now),
			}
			if rec.Target == "" {
				rec.Target = pi.Item.Name
			}
			if _, aerr := opts.Store.RecordAudit(ctx, rec); aerr != nil {
				report.Diagnostics = append(report.Diagnostics, Diagnostic{
					Source:  "audit",
					Message: aerr.Error(),
				})
			} else {
				report.AuditRecords++
			}
		}
	}

	report.FinishedAt = nowFunc(opts.Now)
	return report, nil
}

func executePlannedAction(ctx context.Context, act PlannedAction, trashDir string, guard *safety.PathGuard, runner CmdRunner) ActionResult {
	res := ActionResult{Action: act}
	if act.Blocked {
		res.Status = "blocked"
		res.Error = act.Reason
		return res
	}
	switch act.Type {
	case ActionTrash, ActionRemove:
		if err := guard.Check(act.Target); err != nil {
			res.Status = "blocked"
			res.Error = err.Error()
			return res
		}
		if _, err := os.Lstat(act.Target); errors.Is(err, os.ErrNotExist) {
			res.Status = "skipped"
			res.Output = "already removed"
			return res
		}
		sz := pathDiskSize(ctx, act.Target)
		if act.Type == ActionTrash {
			trashPath, err := moveToTrash(act.Target, trashDir)
			if err != nil {
				res.Status = "failed"
				res.Error = err.Error()
				return res
			}
			res.Status = "ok"
			res.TrashPath = trashPath
			res.BytesReclaimed = sz
			res.Output = "moved to " + trashPath
			return res
		}
		if err := os.RemoveAll(act.Target); err != nil {
			res.Status = "failed"
			res.Error = err.Error()
			return res
		}
		res.Status = "ok"
		res.BytesReclaimed = sz
		res.Output = "removed"
		return res

	case ActionCommand:
		var stdout, stderr []byte
		var err error
		if act.Command == "xcrun" && len(act.Args) > 0 && act.Args[0] == "simctl" && runtime.GOOS == "darwin" {
			stdout, stderr, err = runXcrunSimctl(ctx, runner, act.Args[1:])
		} else {
			stdout, stderr, err = runner.Run(ctx, act.Command, act.Args, act.Env)
		}
		outStr := strings.TrimSpace(string(stdout))
		errStr := strings.TrimSpace(string(stderr))
		if outStr != "" && errStr != "" {
			res.Output = outStr + "\n" + errStr
		} else if outStr != "" {
			res.Output = outStr
		} else {
			res.Output = errStr
		}
		if err != nil {
			res.Status = "failed"
			if errStr != "" {
				res.Error = err.Error() + ": " + errStr
			} else {
				res.Error = err.Error()
			}
			return res
		}
		res.Status = "ok"
		res.BytesReclaimed = act.SizeBytes
		return res
	default:
		res.Status = "failed"
		res.Error = fmt.Sprintf("unknown action type %q", act.Type)
		return res
	}
}
