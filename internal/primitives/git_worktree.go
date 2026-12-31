package primitives

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

const defaultGitMaxDepth = 3

// externalManagedRoots are home-relative roots owned by external worktree
// managers (for example ~/.workcells). Worktrees below them stay visible to
// scans, but DDUP marks them externally managed and refuses to remove or prune
// them: doing so directly would bypass the owning tool's state machine.
var externalManagedRoots = []string{"~/.workcells"}

type gitWorktreePrimitive struct {
	deps Dependencies
}

type porcelainWorktree struct {
	Path        string
	HEAD        string
	Branch      string
	Detached    bool
	Bare        bool
	Prunable    bool
	PruneReason string
	Locked      bool
}

const (
	repoNone = iota
	repoMain
	repoLinked
)

func gitSpecFor(entry registry.Entry) (*registry.GitWorktreeSpec, error) {
	if entry.Primitive.GitWorktree == nil || entry.Primitive.Type != registry.PrimitiveGitWorktree {
		return nil, fmt.Errorf("%w: entry %q: missing git_worktree spec", ErrInvalidSpec, entry.ID)
	}
	return entry.Primitive.GitWorktree, nil
}

func runGit(ctx context.Context, runner ExecRunner, dir string, args ...string) (ExecOutput, error) {
	full := make([]string, 0, len(args)+2)
	full = append(full, "-C", dir)
	full = append(full, args...)
	return runDirect(ctx, runner, Command{Name: "git", Args: full})
}

// runGitReadOnly runs a query that must never touch the working tree's state.
// --no-optional-locks stops Git from refreshing or writing .git/index (for
// example the opportunistic index refresh done by `git status`), so neither a
// scan nor a dry-run can mutate a repository.
func runGitReadOnly(ctx context.Context, runner ExecRunner, dir string, args ...string) (ExecOutput, error) {
	full := make([]string, 0, len(args)+3)
	full = append(full, "--no-optional-locks", "-C", dir)
	full = append(full, args...)
	return runDirect(ctx, runner, Command{Name: "git", Args: full})
}

func parseWorktreePorcelain(data []byte) []porcelainWorktree {
	var out []porcelainWorktree
	var cur *porcelainWorktree
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			if cur != nil {
				out = append(out, *cur)
				cur = nil
			}
			continue
		}
		key, val, _ := strings.Cut(line, " ")
		if key == "worktree" {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &porcelainWorktree{Path: val}
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "HEAD":
			cur.HEAD = val
		case "branch":
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Detached = true
		case "bare":
			cur.Bare = true
		case "prunable":
			cur.Prunable = true
			cur.PruneReason = val
		case "locked":
			cur.Locked = true
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func repoKind(dir string) int {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return repoNone
	}
	if info.IsDir() {
		return repoMain
	}
	return repoLinked
}

func boolDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func isZeroSHA(sha string) bool {
	return strings.Trim(sha, "0") == ""
}

func newestTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func isExitError(err error) bool {
	var ee *ExitError
	return errors.As(err, &ee)
}

// externalManagedRoot reports whether path lies under a root owned by an
// external worktree manager, returning that root. Both lexical and
// symlink-resolved spellings are checked so a symlinked workspace cannot hide
// an externally managed checkout.
func externalManagedRoot(guard *safety.PathGuard, path string) (string, bool) {
	if guard == nil || path == "" {
		return "", false
	}
	candidates := scopeVariants(path)
	if assessment, err := guard.Assess(path); err == nil {
		candidates = append(candidates, assessment.Expanded, assessment.Resolved)
	}
	for _, rawRoot := range externalManagedRoots {
		root, err := guard.Expand(rawRoot)
		if err != nil {
			continue
		}
		for _, rootVariant := range scopeVariants(root) {
			for _, candidate := range candidates {
				if underPathFold(rootVariant, candidate) {
					return rootVariant, true
				}
			}
		}
	}
	return "", false
}

func externalManagedReason(root string) string {
	return fmt.Sprintf("worktree is managed by an external tool at %q", root)
}

// patchEquivalentMerged reports whether every commit reachable from head but
// not from upstream is patch-equivalent to a commit in upstream, as reported by
// `git cherry`. This recognizes commits integrated into a linear history via
// rebase or cherry-pick, where the original commit is not an ancestor of
// upstream. `git cherry` skips merge commits entirely, so any merge on
// upstream..head disqualifies the branch: a merge can carry independent
// changes that cherry never sees. It returns false on malformed output so
// callers stay conservative.
func patchEquivalentMerged(ctx context.Context, runner ExecRunner, dir, upstream, head string) (bool, error) {
	mergesOut, err := runGitReadOnly(ctx, runner, dir, "rev-list", "--merges", "--count", upstream+".."+head)
	if err != nil {
		return false, err
	}
	merges, parseErr := strconv.Atoi(strings.TrimSpace(string(mergesOut.Stdout)))
	if parseErr != nil || merges != 0 {
		return false, nil
	}
	out, err := runGitReadOnly(ctx, runner, dir, "cherry", upstream, head)
	if err != nil {
		return false, err
	}
	equivalent := false
	for _, rawLine := range strings.Split(string(out.Stdout), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		// git cherry prefixes each commit with "- " (patch-equivalent) or
		// "+ " (not equivalent). Require the full two-character prefix so
		// malformed output is never mistaken for equivalence.
		if strings.HasPrefix(line, "+ ") {
			return false, nil
		}
		if !strings.HasPrefix(line, "- ") {
			return false, nil
		}
		equivalent = true
	}
	return equivalent, nil
}

// remoteUpstreamRef maps baseRef to its remote-tracking counterpart so
// patch-equivalence checks are measured against commits actually shared with a
// remote, never against a local-only branch.
func (p *gitWorktreePrimitive) remoteUpstreamRef(ctx context.Context, dir, baseRef, remotes string) string {
	if baseRef == "" {
		return ""
	}
	symbolic := func(args ...string) string {
		out, err := runGitReadOnly(ctx, p.deps.ExecRunner, dir, append([]string{"rev-parse", "--symbolic-full-name"}, args...)...)
		if err != nil {
			return ""
		}
		full := strings.TrimSpace(string(out.Stdout))
		if strings.HasPrefix(full, "refs/remotes/") {
			return full
		}
		return ""
	}
	if full := symbolic(baseRef); full != "" {
		return full
	}
	if full := symbolic(baseRef + "@{u}"); full != "" {
		return full
	}
	for _, remote := range strings.Fields(remotes) {
		candidate := "refs/remotes/" + remote + "/" + baseRef
		if out, err := runGitReadOnly(ctx, p.deps.ExecRunner, dir, "rev-parse", "--verify", "--quiet", candidate+"^{commit}"); err == nil && strings.TrimSpace(string(out.Stdout)) != "" {
			return candidate
		}
	}
	return ""
}

func commandErrorDetail(err error, out ExecOutput) string {
	if err == nil {
		return ""
	}
	detail := strings.TrimSpace(combineOutput(out))
	var ee *ExitError
	if errors.As(err, &ee) {
		msg := fmt.Sprintf("exit status %d", ee.Code)
		if detail != "" {
			msg += ": " + detail
		}
		return msg
	}
	if detail != "" {
		return err.Error() + ": " + detail
	}
	return err.Error()
}

func gitActionForCommand(command string) string {
	switch command {
	case "prune":
		return ActionWorktreePrune
	case "remove":
		return ActionWorktreeRemove
	default:
		return ActionWorktreeRemoveAndPrune
	}
}

// discoverRepos walks spec.Paths for main Git repositories, skipping linked
// worktrees so repositories are never double-counted.
func (p *gitWorktreePrimitive) discoverRepos(ctx context.Context, entry registry.Entry, spec *registry.GitWorktreeSpec, addDiag func(Diagnostic)) ([]string, error) {
	maxDepth := spec.MaxDepth
	if maxDepth <= 0 {
		maxDepth = defaultGitMaxDepth
	}
	var repos []string
	seen := make(map[string]struct{})
	addRepo := func(repo string) {
		if _, dup := seen[repo]; dup {
			return
		}
		seen[repo] = struct{}{}
		repos = append(repos, repo)
	}

	for _, raw := range spec.Paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		expanded, err := p.deps.Guard.Expand(raw)
		if err != nil {
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: raw})
			continue
		}
		if err := p.deps.Guard.Check(expanded); err != nil {
			addDiag(guardDiagnostic(entry, expanded, err))
			continue
		}
		info, statErr := os.Stat(expanded)
		if statErr != nil {
			if isMissingErr(statErr) {
				continue
			}
			if isPermissionErr(statErr) {
				addDiag(permissionDiagnostic(entry, expanded, statErr))
				continue
			}
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: statErr.Error(), Target: expanded})
			continue
		}
		if !info.IsDir() {
			continue
		}
		switch repoKind(expanded) {
		case repoMain:
			addRepo(expanded)
			continue
		case repoLinked:
			// A linked worktree is not a repository root.
			continue
		}
		walkRoot := expanded
		if li, lerr := os.Lstat(expanded); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
			if resolved, rerr := filepath.EvalSymlinks(expanded); rerr == nil {
				walkRoot = resolved
			}
		}
		walkErr := filepath.WalkDir(walkRoot, func(current string, d fs.DirEntry, werr error) error {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if werr != nil {
				if isPermissionErr(werr) {
					addDiag(permissionDiagnostic(entry, current, werr))
				} else if !isMissingErr(werr) {
					addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: werr.Error(), Target: current})
				}
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if current == walkRoot {
				return nil
			}
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(walkRoot, current)
			if relErr != nil {
				return nil
			}
			depth := strings.Count(filepath.ToSlash(rel), "/") + 1
			if depth > maxDepth {
				return filepath.SkipDir
			}
			switch repoKind(current) {
			case repoMain:
				addRepo(current)
				return filepath.SkipDir
			case repoLinked:
				return filepath.SkipDir
			}
			return nil
		})
		if walkErr != nil {
			if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
				return nil, walkErr
			}
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: walkErr.Error(), Target: expanded})
		}
	}
	sort.Strings(repos)
	return repos, nil
}

// resolveBaseRef picks the reference used to decide whether a worktree's
// commits are merged or reachable: origin/HEAD, the main worktree's checked-out
// branch, a conventional main/master branch, or the main worktree HEAD commit.
func (p *gitWorktreePrimitive) resolveBaseRef(ctx context.Context, repo string, entries []porcelainWorktree) string {
	runner := p.deps.ExecRunner
	if out, err := runGitReadOnly(ctx, runner, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out.Stdout)); ref != "" {
			return ref
		}
	}
	if out, err := runGitReadOnly(ctx, runner, repo, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out.Stdout)); ref != "" {
			return ref
		}
	}
	for _, ref := range []string{"main", "master"} {
		if out, err := runGitReadOnly(ctx, runner, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil && strings.TrimSpace(string(out.Stdout)) != "" {
			return ref
		}
	}
	if len(entries) > 0 && entries[0].HEAD != "" && !isZeroSHA(entries[0].HEAD) {
		return entries[0].HEAD
	}
	if out, err := runGitReadOnly(ctx, runner, repo, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		if sha := strings.TrimSpace(string(out.Stdout)); sha != "" {
			return sha
		}
	}
	return ""
}

// verifyWorktreeState reports whether a worktree has uncommitted changes or
// unpushed commits. Any failure to verify returns an error and callers must
// treat the worktree as unsafe to remove.
//
// The worktree's HEAD is always resolved live from the worktree itself: a
// worktree can gain commits between scan and execute, and item metadata is
// never trusted for safety decisions.
func (p *gitWorktreePrimitive) verifyWorktreeState(ctx context.Context, repo, wtPath, baseRef string) (dirty bool, unpushed bool, err error) {
	runner := p.deps.ExecRunner
	statusOut, statusErr := runGitReadOnly(ctx, runner, wtPath, "status", "--porcelain")
	if statusErr != nil {
		return false, false, fmt.Errorf("git status: %s", commandErrorDetail(statusErr, statusOut))
	}
	dirty = strings.TrimSpace(string(statusOut.Stdout)) != ""

	headOut, headErr := runGitReadOnly(ctx, runner, wtPath, "rev-parse", "HEAD")
	if headErr != nil {
		if isExitError(headErr) {
			// Unborn branch: no commits to push.
			return dirty, false, nil
		}
		return dirty, false, fmt.Errorf("git rev-parse HEAD: %s", commandErrorDetail(headErr, headOut))
	}
	head := strings.TrimSpace(string(headOut.Stdout))
	if head == "" || isZeroSHA(head) {
		return dirty, false, nil
	}

	// An upstream only proves the commits were pushed when it is a
	// remote-tracking ref. An upstream that points at a local branch
	// (refs/heads/...) says nothing about remotes, so it falls through to
	// the remote reachability check below.
	upOut, upErr := runGitReadOnly(ctx, runner, wtPath, "rev-parse", "--symbolic-full-name", "@{u}")
	if upErr != nil && !isExitError(upErr) {
		return dirty, false, fmt.Errorf("git rev-parse @{u}: %s", commandErrorDetail(upErr, upOut))
	}
	if upErr == nil && strings.HasPrefix(strings.TrimSpace(string(upOut.Stdout)), "refs/remotes/") {
		countOut, countErr := runGitReadOnly(ctx, runner, wtPath, "rev-list", "--count", "@{u}..HEAD")
		if countErr != nil {
			return dirty, false, fmt.Errorf("git rev-list @{u}..HEAD: %s", commandErrorDetail(countErr, countOut))
		}
		n, parseErr := strconv.Atoi(strings.TrimSpace(string(countOut.Stdout)))
		if parseErr != nil {
			return dirty, false, fmt.Errorf("parse rev-list count %q: %w", string(countOut.Stdout), parseErr)
		}
		return dirty, n > 0, nil
	}

	remotesOut, remotesErr := runGitReadOnly(ctx, runner, repo, "remote")
	if remotesErr != nil {
		return dirty, false, fmt.Errorf("git remote: %s", commandErrorDetail(remotesErr, remotesOut))
	}
	remotes := strings.TrimSpace(string(remotesOut.Stdout))
	var args []string
	switch {
	case remotes != "":
		// The repository has remotes, so "pushed" means reachable from a
		// remote-tracking ref. Reachability from a local branch proves
		// nothing: a commit merged into local main but never pushed is
		// still unpushed.
		args = []string{"rev-list", "--count", "HEAD", "--not", "--remotes"}
	case baseRef != "":
		// No remotes at all: local reachability from the base ref is the
		// only available signal, and unmerged commits count as unpushed.
		args = []string{"rev-list", "--count", head, "--not", baseRef}
	default:
		// Nothing can prove the commits were shared anywhere.
		return dirty, true, nil
	}
	countOut, countErr := runGitReadOnly(ctx, runner, wtPath, args...)
	if countErr != nil {
		return dirty, false, fmt.Errorf("git rev-list unpushed: %s", commandErrorDetail(countErr, countOut))
	}
	n, parseErr := strconv.Atoi(strings.TrimSpace(string(countOut.Stdout)))
	if parseErr != nil {
		return dirty, false, fmt.Errorf("parse rev-list count %q: %w", string(countOut.Stdout), parseErr)
	}
	if n > 0 {
		// Commits integrated into a linear history by rebase or cherry-pick
		// are not reachable by hash from the base/remote refs, but their
		// patches are already there. Measure patch equivalence against a
		// remote-tracking ref when remotes exist so a local-only merge can
		// never masquerade as pushed.
		upstream := baseRef
		if remotes != "" {
			upstream = p.remoteUpstreamRef(ctx, wtPath, baseRef, remotes)
		}
		if upstream != "" {
			if equivalent, cherryErr := patchEquivalentMerged(ctx, runner, wtPath, upstream, head); cherryErr == nil && equivalent {
				n = 0
			}
		}
		if ctx.Err() != nil {
			return dirty, false, ctx.Err()
		}
	}
	return dirty, n > 0, nil
}

// Scan discovers linked worktrees for main repositories and reports which are
// eligible, merged, prunable, stale, dirty, or unpushed. Read-only.
func (p *gitWorktreePrimitive) Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error) {
	spec, err := gitSpecFor(entry)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	repos, err := p.discoverRepos(ctx, entry, spec, addDiag)
	if err != nil {
		return nil, err
	}
	now := nowFunc(p.deps)
	includeMerged := boolDefault(spec.IncludeMerged, true)
	includePrunable := boolDefault(spec.IncludePrunable, true)
	includeStale := boolDefault(spec.IncludeStale, true)
	seen := make(map[string]struct{})

	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		listOut, listErr := runGitReadOnly(ctx, p.deps.ExecRunner, repo, "worktree", "list", "--porcelain")
		if listErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: fmt.Sprintf("git worktree list in %s: %s", repo, commandErrorDetail(listErr, listOut)), Target: repo})
			continue
		}
		entries := parseWorktreePorcelain(listOut.Stdout)
		if len(entries) == 0 {
			continue
		}
		mainPath := entries[0].Path
		if mainPath == "" {
			mainPath = repo
		}
		baseRef := p.resolveBaseRef(ctx, repo, entries)

		for i, wt := range entries {
			if i == 0 || wt.Path == "" || wt.Bare {
				continue
			}
			if sameCleanPath(wt.Path, repo) || sameCleanPath(wt.Path, mainPath) {
				continue
			}
			if _, dup := seen[wt.Path]; dup {
				continue
			}
			seen[wt.Path] = struct{}{}
			if guardErr := p.deps.Guard.Check(wt.Path); guardErr != nil {
				addDiag(guardDiagnostic(entry, wt.Path, guardErr))
				continue
			}

			prunable := wt.Prunable
			var dirTime time.Time
			var inspectErr error
			protectedRoot := ""
			if info, statErr := os.Lstat(wt.Path); statErr != nil {
				if isMissingErr(statErr) {
					prunable = true
				} else if isPermissionErr(statErr) {
					addDiag(permissionDiagnostic(entry, wt.Path, statErr))
					inspectErr = statErr
				} else {
					inspectErr = statErr
				}
			} else {
				dirTime = info.ModTime()
				// Removing the checkout would take everything inside it,
				// including any core or user-configured protected path.
				if root, protected := protectedDescendant(p.deps.Guard, wt.Path); protected {
					protectedRoot = root
					addDiag(Diagnostic{
						Level:   LevelWarn,
						Code:    CodePathProtected,
						Message: fmt.Sprintf("worktree %q contains protected path %q", wt.Path, root),
						Target:  wt.Path,
					})
				}
			}

			var commitTime time.Time
			if wt.HEAD != "" && !isZeroSHA(wt.HEAD) {
				if out, err := runGitReadOnly(ctx, p.deps.ExecRunner, repo, "show", "-s", "--format=%ct", wt.HEAD); err == nil {
					if secs, perr := strconv.ParseInt(strings.TrimSpace(string(out.Stdout)), 10, 64); perr == nil && secs > 0 {
						commitTime = time.Unix(secs, 0)
					}
				}
			}
			modTime := newestTime(commitTime, dirTime)

			stale := false
			if spec.OlderThanDays > 0 && !modTime.IsZero() {
				cutoff := now.Add(-time.Duration(spec.OlderThanDays) * 24 * time.Hour)
				stale = modTime.Before(cutoff)
			}

			merged := false
			if !prunable && baseRef != "" && wt.HEAD != "" && !isZeroSHA(wt.HEAD) {
				_, mergeErr := runGitReadOnly(ctx, p.deps.ExecRunner, repo, "merge-base", "--is-ancestor", wt.HEAD, baseRef)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				merged = mergeErr == nil
				if !merged {
					if equivalent, cherryErr := patchEquivalentMerged(ctx, p.deps.ExecRunner, repo, baseRef, wt.HEAD); cherryErr == nil && equivalent {
						merged = true
					}
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
				}
			}
			externalRoot, externalManaged := externalManagedRoot(p.deps.Guard, wt.Path)

			matched := false
			var reasons []string
			switch spec.Command {
			case "prune":
				if prunable && includePrunable {
					matched = true
					reasons = append(reasons, "prunable")
				}
			case "remove":
				if !prunable {
					if merged && includeMerged {
						matched = true
						reasons = append(reasons, "merged")
					}
					if stale && includeStale {
						matched = true
						reasons = append(reasons, "stale")
					}
				}
			case "remove-and-prune":
				if prunable {
					if includePrunable {
						matched = true
						reasons = append(reasons, "prunable")
					}
				} else {
					if merged && includeMerged {
						matched = true
						reasons = append(reasons, "merged")
					}
					if stale && includeStale {
						matched = true
						reasons = append(reasons, "stale")
					}
				}
			default:
				return nil, fmt.Errorf("%w: entry %q: unknown git_worktree command %q", ErrInvalidSpec, entry.ID, spec.Command)
			}
			if !matched {
				continue
			}

			var dirty, unpushed bool
			var verifyErr error
			if inspectErr != nil {
				verifyErr = inspectErr
			} else if !prunable {
				dirty, unpushed, verifyErr = p.verifyWorktreeState(ctx, repo, wt.Path, baseRef)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}

			blocked := false
			var blockReasons []string
			if protectedRoot != "" {
				blocked = true
				blockReasons = append(blockReasons, fmt.Sprintf("worktree contains protected path %q", protectedRoot))
			}
			if externalManaged {
				blocked = true
				blockReasons = append(blockReasons, externalManagedReason(externalRoot))
			}
			if verifyErr != nil {
				blocked = true
				blockReasons = append(blockReasons, "unable to verify worktree state: "+verifyErr.Error())
			} else {
				if dirty {
					blocked = true
					blockReasons = append(blockReasons, "worktree has uncommitted changes")
				}
				if unpushed {
					blocked = true
					blockReasons = append(blockReasons, "worktree has unpushed commits")
				}
			}
			if blocked {
				addDiag(Diagnostic{
					Level:   LevelWarn,
					Code:    CodeWorktreeBlocked,
					Message: strings.Join(blockReasons, "; "),
					Target:  wt.Path,
				})
			}

			var wtBytes int64
			if !prunable && inspectErr == nil {
				wtBytes = worktreeDirSize(ctx, wt.Path)
			}

			res.Items = append(res.Items, Item{
				ID:          wt.Path,
				Title:       filepath.Base(wt.Path),
				Target:      wt.Path,
				Kind:        entry.Kind,
				Bytes:       wtBytes,
				ModTime:     modTime,
				Reason:      strings.Join(reasons, ","),
				Blocked:     blocked,
				BlockReason: strings.Join(blockReasons, "; "),
				Metadata: map[string]string{
					"repo":             repo,
					"branch":           wt.Branch,
					"head":             wt.HEAD,
					"prunable":         boolStr(prunable),
					"merged":           boolStr(merged),
					"stale":            boolStr(stale),
					"dirty":            boolStr(dirty),
					"unpushed":         boolStr(unpushed),
					"external_managed": boolStr(externalManaged),
					"command":          spec.Command,
				},
			})
		}
	}

	sortItems(res.Items)
	res.TotalBytes = totalItemBytes(res.Items)
	return res, nil
}

func sameCleanPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// worktreeDirSize estimates the recursive disk usage of a linked worktree
// checkout without following symlinks. It matches internal/analyze: physical
// allocated blocks (allocatedBytes) are counted, and hard-linked files sharing
// one inode are counted once.
func worktreeDirSize(ctx context.Context, root string) int64 {
	var total int64
	seen := make(map[fileIdentity]struct{})
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			if id, ok := statIdentity(info); ok {
				if _, dup := seen[id]; dup {
					return nil
				}
				seen[id] = struct{}{}
			}
			total += allocatedBytes(info)
		} else if info.Mode()&os.ModeSymlink != 0 {
			total += allocatedBytes(info)
		}
		return nil
	})
	return total
}

func (p *gitWorktreePrimitive) resolveRepoForWorktree(ctx context.Context, wtPath string) (string, error) {
	out, err := runGitReadOnly(ctx, p.deps.ExecRunner, wtPath, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("resolve repository for worktree %q: %s", wtPath, commandErrorDetail(err, out))
	}
	common := strings.TrimSpace(string(out.Stdout))
	if common == "" {
		return "", fmt.Errorf("resolve repository for worktree %q: empty git common dir", wtPath)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(wtPath, common)
	}
	return filepath.Dir(filepath.Clean(common)), nil
}

// repoWorktrees returns the repository's live worktree list. Unconditional
// verification keeps `git worktree remove/prune` scoped to real linked
// worktrees of the resolved repository, so an ordinary directory or a
// stale/tampered plan can never trigger metadata changes in a repository that
// does not own it.
func (p *gitWorktreePrimitive) repoWorktrees(ctx context.Context, repo string) ([]porcelainWorktree, error) {
	out, err := runGitReadOnly(ctx, p.deps.ExecRunner, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("git worktree list in %s: %s", repo, commandErrorDetail(err, out))
	}
	return parseWorktreePorcelain(out.Stdout), nil
}

// externalPrunableWorktree reports the external-manager root of any prunable
// linked worktree in the repository, if one exists. A repository-wide `git
// worktree prune` deletes metadata for every prunable entry, so it must not
// run while an externally managed prunable entry is listed: that would silently
// destroy the owning tool's state.
func (p *gitWorktreePrimitive) externalPrunableWorktree(entries []porcelainWorktree) (string, bool) {
	for i, wt := range entries {
		if i == 0 || !wt.Prunable {
			continue
		}
		if root, ok := externalManagedRoot(p.deps.Guard, wt.Path); ok {
			return root, true
		}
	}
	return "", false
}

// samePathVariants compares two paths lexically and, when both resolve, by
// their symlink-resolved forms.
func samePathVariants(a, b string) bool {
	if sameCleanPath(a, b) {
		return true
	}
	resolve := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		return p
	}
	return sameCleanPath(resolve(a), resolve(b))
}

func (p *gitWorktreePrimitive) removeCommandArgs(target string, force bool) []string {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	return append(args, target)
}

func (p *gitWorktreePrimitive) dryRunRemoveOutput(repo, target string, force bool, command string, skipPrune bool, skipReason string) string {
	remove := formatCommandLine("git", append([]string{"-C", repo}, p.removeCommandArgs(target, force)...))
	if command == "remove-and-prune" {
		if skipPrune {
			return remove + " (repository-wide prune skipped: " + skipReason + ")"
		}
		return remove + "; " + formatCommandLine("git", []string{"-C", repo, "worktree", "prune"})
	}
	return remove
}

func externalPrunableReason(root string) string {
	return fmt.Sprintf("repository lists a prunable worktree managed by an external tool at %q; repository-wide prune would delete its metadata", root)
}

// Execute re-checks every guardrail and worktree state before mutating.
func (p *gitWorktreePrimitive) Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error) {
	spec, err := gitSpecFor(entry)
	if err != nil {
		return nil, err
	}
	switch spec.Command {
	case "prune", "remove", "remove-and-prune":
	default:
		return nil, fmt.Errorf("%w: entry %q: unknown git_worktree command %q", ErrInvalidSpec, entry.ID, spec.Command)
	}
	res := &ExecuteResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	scope := newRootScope(p.deps.Guard, spec.Paths)

	for _, it := range items {
		if err := ctx.Err(); err != nil {
			// Completed removals are never discarded: return them with the
			// cancellation so callers can still audit what already happened.
			return res, err
		}
		if len(opts.SelectedItemIDs) > 0 && !opts.SelectedItemIDs[it.ID] {
			res.Results = append(res.Results, skippedResult(it, gitActionForCommand(spec.Command)))
			continue
		}
		r := p.executeItem(ctx, entry, spec, it, opts, scope, addDiag)
		res.Results = append(res.Results, r)
		res.BytesReclaimed += r.BytesReclaimed
	}
	return res, nil
}

func (p *gitWorktreePrimitive) executeItem(ctx context.Context, entry registry.Entry, spec *registry.GitWorktreeSpec, it Item, opts ExecuteOptions, scope pathScope, addDiag func(Diagnostic)) ItemResult {
	r := ItemResult{Item: it, Action: gitActionForCommand(spec.Command)}
	target := it.Target
	if target == "" {
		target = it.ID
	}
	if err := p.deps.Guard.Check(target); err != nil {
		switch {
		case isProtectedErr(err):
			r.Status = StatusBlocked
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelWarn, Code: CodePathProtected, Message: err.Error(), Target: target})
		case isPermissionErr(err):
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(permissionDiagnostic(entry, target, err))
		default:
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: target})
		}
		return r
	}
	// Externally managed worktrees belong to another tool's state machine.
	// Refuse before touching the checkout or repository metadata, even for
	// stale/tampered plans or forced execution.
	if externalRoot, externalManaged := externalManagedRoot(p.deps.Guard, target); externalManaged {
		r.Status = StatusBlocked
		r.Error = externalManagedReason(externalRoot)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
		return r
	}
	// Re-validate the worktree against the descriptor's own scope: items may
	// come from a stale or tampered plan.
	if !scope.contains(target) {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("worktree %q is outside the scope of entry %q", target, entry.ID)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeOutOfScope, Message: r.Error, Target: target})
		return r
	}

	prunableNow := false
	checkoutExists := false
	if info, statErr := os.Lstat(target); statErr != nil {
		if isMissingErr(statErr) {
			prunableNow = true
		} else if isPermissionErr(statErr) {
			r.Status = StatusFailed
			r.Error = statErr.Error()
			addDiag(permissionDiagnostic(entry, target, statErr))
			return r
		} else {
			r.Status = StatusFailed
			r.Error = statErr.Error()
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: statErr.Error(), Target: target})
			return r
		}
	} else if !info.IsDir() {
		r.Status = StatusBlocked
		r.Error = "worktree path is not a directory"
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
		return r
	} else {
		checkoutExists = true
		// Removing the checkout would take everything inside it, including
		// any core or user-configured protected path.
		if root, protected := protectedDescendant(p.deps.Guard, target); protected {
			r.Status = StatusBlocked
			r.Error = fmt.Sprintf("worktree %q contains protected path %q", target, root)
			addDiag(Diagnostic{Level: LevelWarn, Code: CodePathProtected, Message: r.Error, Target: target})
			return r
		}
	}

	var repo string
	if checkoutExists {
		// An existing checkout must resolve its own repository live; plan
		// metadata is never a fallback for it.
		derived, err := p.resolveRepoForWorktree(ctx, target)
		if err != nil {
			r.Status = StatusFailed
			r.Error = err.Error()
			if ctx.Err() == nil {
				addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: err.Error(), Target: target})
			}
			return r
		}
		repo = derived
	} else {
		// The checkout is gone, so only metadata names a candidate
		// repository. It is verified below against the live worktree list.
		candidate := strings.TrimSpace(it.Metadata["repo"])
		if candidate == "" {
			r.Status = StatusBlocked
			r.Error = fmt.Sprintf("cannot determine the repository for missing worktree %q", target)
			addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
			return r
		}
		repo = filepath.Clean(candidate)
	}
	if repoKind(repo) == repoNone {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("repository %q for worktree %q is not a Git repository", repo, target)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: repo})
		return r
	}
	// The repository must itself be allowed and in scope: `git worktree
	// remove/prune` runs inside it.
	if err := p.deps.Guard.Check(repo); err != nil {
		switch {
		case isProtectedErr(err):
			r.Status = StatusBlocked
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelWarn, Code: CodePathProtected, Message: err.Error(), Target: repo})
		case isPermissionErr(err):
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(permissionDiagnostic(entry, repo, err))
		default:
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: repo})
		}
		return r
	}
	if !scope.contains(repo) {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("repository %q is outside the scope of entry %q", repo, entry.ID)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeOutOfScope, Message: r.Error, Target: repo})
		return r
	}
	// The target must be a linked worktree of repo according to its live
	// worktree list, whether or not the checkout still exists on disk.
	repoEntries, err := p.repoWorktrees(ctx, repo)
	if err != nil {
		r.Status = StatusFailed
		r.Error = err.Error()
		if ctx.Err() == nil {
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: err.Error(), Target: repo})
		}
		return r
	}
	listed := false
	listedPrunable := false
	for i, wt := range repoEntries {
		if i == 0 {
			continue
		}
		if samePathVariants(wt.Path, target) {
			listed = true
			listedPrunable = wt.Prunable
			break
		}
	}
	if !listed {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("repository %q does not list worktree %q as a linked worktree", repo, target)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
		return r
	}
	if (spec.Command == "prune" || prunableNow) && !listedPrunable {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("repository %q does not list worktree %q as prunable", repo, target)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
		return r
	}

	runRemove := false
	runPrune := false
	switch spec.Command {
	case "prune":
		r.Action = ActionWorktreePrune
		runPrune = true
	case "remove":
		r.Action = ActionWorktreeRemove
		if prunableNow {
			r.Status = StatusSkipped
			r.Output = "worktree checkout is missing; prune is required"
			return r
		}
		runRemove = true
	case "remove-and-prune":
		if prunableNow {
			r.Action = ActionWorktreePrune
			runPrune = true
		} else {
			r.Action = ActionWorktreeRemoveAndPrune
			runRemove = true
			runPrune = true
		}
	}

	// A repository-wide `git worktree prune` removes metadata for every
	// prunable entry, including externally managed worktrees whose checkout is
	// missing. Never run it in that situation: for a local remove-and-prune the
	// local removal still proceeds and only the prune is skipped; a prune-only
	// action is blocked because skipping the prune would leave nothing to do.
	skipRepoPrune := false
	skipPruneReason := ""
	if runPrune {
		if root, ok := p.externalPrunableWorktree(repoEntries); ok {
			if !runRemove {
				r.Status = StatusBlocked
				r.Error = "refusing repository-wide worktree prune: " + externalPrunableReason(root)
				addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
				return r
			}
			skipRepoPrune = true
			skipPruneReason = externalPrunableReason(root)
			runPrune = false
			if r.Action == ActionWorktreeRemoveAndPrune {
				r.Action = ActionWorktreeRemove
			}
		}
	}

	forceAllowed := opts.Force && spec.Force

	if runRemove {
		baseRef := p.resolveBaseRef(ctx, repo, nil)
		dirty, unpushed, verifyErr := p.verifyWorktreeState(ctx, repo, target, baseRef)
		if ctx.Err() != nil {
			r.Status = StatusFailed
			r.Error = ctx.Err().Error()
			return r
		}
		if verifyErr != nil && !forceAllowed {
			r.Status = StatusBlocked
			r.Error = "unable to verify worktree state: " + verifyErr.Error()
			addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
			return r
		}
		if (dirty || unpushed) && !forceAllowed {
			var reasons []string
			if dirty {
				reasons = append(reasons, "worktree has uncommitted changes")
			}
			if unpushed {
				reasons = append(reasons, "worktree has unpushed commits")
			}
			r.Status = StatusBlocked
			r.Error = strings.Join(reasons, "; ")
			addDiag(Diagnostic{Level: LevelWarn, Code: CodeWorktreeBlocked, Message: r.Error, Target: target})
			return r
		}
		if opts.DryRun {
			r.Status = StatusDryRun
			r.Output = p.dryRunRemoveOutput(repo, target, forceAllowed, spec.Command, skipRepoPrune, skipPruneReason)
			return r
		}
		removeOut, removeErr := runGit(ctx, p.deps.ExecRunner, repo, p.removeCommandArgs(target, forceAllowed)...)
		if removeErr != nil {
			if ctx.Err() != nil {
				r.Status = StatusFailed
				r.Error = ctx.Err().Error()
				return r
			}
			r.Status = StatusFailed
			r.Error = commandErrorDetail(removeErr, removeOut)
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: r.Error, Target: target})
			return r
		}
		r.Output = combineOutput(removeOut)
		if !runPrune {
			if skipRepoPrune {
				note := "repository-wide prune skipped: " + skipPruneReason
				if r.Output == "" {
					r.Output = note
				} else {
					r.Output += "\n" + note
				}
				addDiag(Diagnostic{Level: LevelInfo, Code: CodeWorktreeBlocked, Message: note, Target: repo})
			}
			r.Status = StatusOK
			return r
		}
		pruneOut, pruneErr := runGit(ctx, p.deps.ExecRunner, repo, "worktree", "prune")
		if pruneErr != nil {
			if ctx.Err() != nil {
				r.Status = StatusFailed
				r.Error = ctx.Err().Error()
				return r
			}
			r.Status = StatusFailed
			r.Error = "worktree removed but prune failed: " + commandErrorDetail(pruneErr, pruneOut)
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: r.Error, Target: repo})
			return r
		}
		if po := combineOutput(pruneOut); po != "" {
			if r.Output == "" {
				r.Output = po
			} else {
				r.Output += "\n" + po
			}
		}
		r.Status = StatusOK
		return r
	}

	if runPrune {
		if opts.DryRun {
			r.Status = StatusDryRun
			r.Output = formatCommandLine("git", []string{"-C", repo, "worktree", "prune"})
			return r
		}
		pruneOut, pruneErr := runGit(ctx, p.deps.ExecRunner, repo, "worktree", "prune")
		if pruneErr != nil {
			if ctx.Err() != nil {
				r.Status = StatusFailed
				r.Error = ctx.Err().Error()
				return r
			}
			r.Status = StatusFailed
			r.Error = commandErrorDetail(pruneErr, pruneOut)
			addDiag(Diagnostic{Level: LevelError, Code: CodeGitError, Message: r.Error, Target: repo})
			return r
		}
		r.Status = StatusOK
		r.Output = combineOutput(pruneOut)
		return r
	}

	r.Status = StatusSkipped
	return r
}
