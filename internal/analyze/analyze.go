package analyze

import (
	"container/heap"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lidessen/ddup/internal/registry"
)

const (
	defaultTopN           = 20
	defaultLargeFileLimit = 15
	defaultTimeout        = 30 * time.Second
	cacheDirTagFileName   = "CACHEDIR.TAG"
	cacheDirTagSignature  = "Signature: 8a477f597d28d172789f06886806bc55"
	cacheDirTagReadLimit  = 1024
)

// AnalyzePath performs a strictly read-only, mount-safe disk usage analysis
// of targetPath, returning its immediate children sorted by allocated disk
// bytes descending along with the largest files discovered beneath it.
func AnalyzePath(ctx context.Context, targetPath string, opts Options) (*Report, error) {
	started := time.Now()
	opts = normalizeOptions(opts)

	expanded, err := expandHome(targetPath, opts.HomeDir)
	if err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(expanded)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, err
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	matcher := newRegistryMatcher(opts.HomeDir, opts.RegistryEntries)
	report := &Report{
		Path:       absPath,
		Overview:   false,
		ScanStatus: StatusComplete,
		Volume:     volumeInfo(absPath),
		Entries:    make([]Entry, 0),
		LargeFiles: make([]LargeFile, 0),
	}

	if !info.IsDir() {
		sz := allocatedBytes(info)
		e := Entry{
			Name:    filepath.Base(absPath),
			Path:    absPath,
			Size:    sz,
			Files:   1,
			IsDir:   false,
			Status:  StatusComplete,
			ModTime: info.ModTime(),
		}
		annotateEntry(&e, matcher)
		if e.Size >= opts.MinBytes {
			report.Entries = append(report.Entries, e)
		}
		report.TotalBytes = sz
		report.TotalFiles = 1
		report.DurationMS = time.Since(started).Milliseconds()
		return report, nil
	}

	rootDev, hasRootDev := statDevice(info)
	dirEntries, readErr := os.ReadDir(absPath)
	if readErr != nil {
		report.ScanStatus = StatusUnavailable
		report.DurationMS = time.Since(started).Milliseconds()
		return report, readErr
	}

	var seenInodes sync.Map
	largeTracker := newLargeFileTracker(opts.LargeFileLimit)
	results := make([]Entry, len(dirEntries))
	var anyPartial atomic.Bool

	sem := make(chan struct{}, opts.MaxWorkers)
	var wg sync.WaitGroup

	for i, de := range dirEntries {
		childPath := filepath.Join(absPath, de.Name())
		cinfo, lerr := os.Lstat(childPath)
		if lerr != nil {
			anyPartial.Store(true)
			results[i] = Entry{
				Name:   de.Name(),
				Path:   childPath,
				IsDir:  de.IsDir(),
				Status: StatusUnavailable,
				Error:  lerr.Error(),
			}
			continue
		}
		if cinfo.Mode()&os.ModeSymlink != 0 {
			sz := allocatedBytes(cinfo)
			e := Entry{
				Name:    de.Name(),
				Path:    childPath,
				Size:    sz,
				Files:   1,
				IsDir:   false,
				Status:  StatusComplete,
				ModTime: cinfo.ModTime(),
			}
			results[i] = e
			continue
		}
		if !cinfo.IsDir() {
			sz := countFileSize(cinfo, &seenInodes)
			if sz > 0 {
				largeTracker.add(LargeFile{
					Name:    de.Name(),
					Path:    childPath,
					Size:    sz,
					ModTime: cinfo.ModTime(),
				})
			}
			e := Entry{
				Name:    de.Name(),
				Path:    childPath,
				Size:    sz,
				Files:   1,
				IsDir:   false,
				Status:  StatusComplete,
				ModTime: cinfo.ModTime(),
			}
			annotateEntry(&e, matcher)
			results[i] = e
			continue
		}
		// Skip cross-device mount points (e.g. ~/OrbStack virtiofs/FUSE).
		if hasRootDev {
			if cdev, ok := statDevice(cinfo); ok && cdev != rootDev {
				results[i] = Entry{
					Name:    de.Name(),
					Path:    childPath,
					IsDir:   true,
					Status:  StatusComplete,
					ModTime: cinfo.ModTime(),
				}
				continue
			}
		}

		wg.Add(1)
		go func(idx int, name, full string, fi os.FileInfo) {
			defer wg.Done()
			sz, files, partial := measureDirConcurrent(ctx, full, rootDev, hasRootDev, &seenInodes, largeTracker, sem)
			st := StatusComplete
			if partial {
				st = StatusPartial
				anyPartial.Store(true)
			}
			e := Entry{
				Name:    name,
				Path:    full,
				Size:    sz,
				Files:   files,
				IsDir:   true,
				Status:  st,
				ModTime: fi.ModTime(),
			}
			annotateEntry(&e, matcher)
			results[idx] = e
		}(i, de.Name(), childPath, cinfo)
	}
	wg.Wait()

	var totalBytes, totalFiles int64
	filtered := make([]Entry, 0, len(results))
	for _, e := range results {
		totalBytes += e.Size
		totalFiles += e.Files
		if e.Size >= opts.MinBytes || e.Status == StatusUnavailable {
			filtered = append(filtered, e)
		}
	}
	sortEntries(filtered)
	if opts.TopN > 0 && len(filtered) > opts.TopN {
		filtered = filtered[:opts.TopN]
	}

	if anyPartial.Load() || ctx.Err() != nil {
		report.ScanStatus = StatusPartial
	}
	report.Entries = filtered
	report.LargeFiles = largeTracker.sorted()
	report.TotalBytes = totalBytes
	report.TotalFiles = totalFiles
	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

// AnalyzeOverview scans top-level user directories, optional system roots
// (on macOS/Unix), and curated developer/AI/container insight hotspots.
func AnalyzeOverview(ctx context.Context, opts Options, includeSystemRoots bool) (*Report, error) {
	started := time.Now()
	opts = normalizeOptions(opts)
	home := opts.HomeDir
	if home == "" {
		return nil, errors.New("analyze: home directory is empty")
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	matcher := newRegistryMatcher(home, opts.RegistryEntries)
	report := &Report{
		Path:       home,
		Overview:   true,
		ScanStatus: StatusComplete,
		Volume:     volumeInfo(home),
		Entries:    make([]Entry, 0),
		Insights:   make([]Entry, 0),
	}

	// Build top-level scan targets: every immediate child of Home (mount-safe)
	// plus optional system roots that do not overlap with Home.
	type scanTarget struct {
		name      string
		path      string
		isInsight bool
	}

	var topTargets []scanTarget
	homeInfo, err := os.Lstat(home)
	if err != nil {
		return nil, err
	}
	homeDev, hasHomeDev := statDevice(homeInfo)

	if children, err := os.ReadDir(home); err == nil {
		for _, de := range children {
			full := filepath.Join(home, de.Name())
			fi, lerr := os.Lstat(full)
			if lerr != nil || fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if fi.IsDir() && hasHomeDev {
				if cdev, ok := statDevice(fi); ok && cdev != homeDev {
					// Cross-filesystem mount (e.g. ~/OrbStack virtiofs); skip
					// so overview never hangs or double-counts VM mounts.
					continue
				}
			}
			topTargets = append(topTargets, scanTarget{
				name: "~/" + de.Name(),
				path: full,
			})
		}
	}
	if includeSystemRoots {
		for _, sysRoot := range []string{"/Applications", "/opt", "/Library", "/private/var/folders"} {
			if fi, serr := os.Lstat(sysRoot); serr == nil && fi.IsDir() {
				topTargets = append(topTargets, scanTarget{
					name: sysRoot,
					path: sysRoot,
				})
			}
		}
	}

	// Curated developer / AI / container / macOS insight hotspots.
	insightTargets := buildInsightTargets(home)

	var dockerHintCh chan string
	if hasContainerRuntimeInsight(insightTargets) {
		dockerHintCh = make(chan string, 1)
		go func() {
			dockerHintCh <- dockerDFSummary(ctx, opts.CommandRunner)
		}()
	}

	sem := make(chan struct{}, opts.MaxWorkers)
	var anyPartial atomic.Bool

	topEntries := make([]Entry, len(topTargets))
	insightEntries := make([]Entry, len(insightTargets))

	var wg sync.WaitGroup
	for i, t := range topTargets {
		wg.Add(1)
		go func(idx int, tgt scanTarget) {
			defer wg.Done()
			e := measureSingleTarget(ctx, tgt.name, tgt.path, false, sem, matcher)
			if e.Status != StatusComplete {
				anyPartial.Store(true)
			}
			topEntries[idx] = e
		}(i, t)
	}
	for i, t := range insightTargets {
		wg.Add(1)
		go func(idx int, name, path string) {
			defer wg.Done()
			e := measureSingleTarget(ctx, name, path, true, sem, matcher)
			if e.Status != StatusComplete {
				anyPartial.Store(true)
			}
			insightEntries[idx] = e
		}(i, t.name, t.path)
	}
	wg.Wait()

	if dockerHintCh != nil {
		if hint := <-dockerHintCh; hint != "" {
			for i, t := range insightTargets {
				if isContainerRuntimeInsightName(t.name) {
					insightEntries[i].Hint = hint
				}
			}
		}
	}

	var totalBytes, totalFiles int64
	filteredTop := make([]Entry, 0, len(topEntries))
	for _, e := range topEntries {
		totalBytes += e.Size
		totalFiles += e.Files
		if e.Size >= opts.MinBytes {
			filteredTop = append(filteredTop, e)
		}
	}
	sortEntries(filteredTop)
	if opts.TopN > 0 && len(filteredTop) > opts.TopN {
		filteredTop = filteredTop[:opts.TopN]
	}

	filteredInsights := make([]Entry, 0, len(insightEntries))
	for _, e := range insightEntries {
		if e.Size > 0 && e.Size >= opts.MinBytes {
			filteredInsights = append(filteredInsights, e)
		}
	}
	sortEntries(filteredInsights)

	if anyPartial.Load() || ctx.Err() != nil {
		report.ScanStatus = StatusPartial
	}
	report.Entries = filteredTop
	report.Insights = filteredInsights
	report.TotalBytes = totalBytes
	report.TotalFiles = totalFiles
	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

type insightSpec struct {
	name string
	path string
}

func isContainerRuntimeInsightName(name string) bool {
	return name == "Docker Desktop Data" || name == "OrbStack Data"
}

func hasContainerRuntimeInsight(specs []insightSpec) bool {
	for _, spec := range specs {
		if isContainerRuntimeInsightName(spec.name) {
			return true
		}
	}
	return false
}

func buildInsightTargets(home string) []insightSpec {
	candidates := []insightSpec{
		{"Docker Desktop Data", filepath.Join(home, "Library", "Containers", "com.docker.docker", "Data")},
		{"Lima VMs", filepath.Join(home, ".lima")},
		{"Xcode DerivedData", filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData")},
		{"Xcode iOS DeviceSupport", filepath.Join(home, "Library", "Developer", "Xcode", "iOS DeviceSupport")},
		{"Xcode Simulators", filepath.Join(home, "Library", "Developer", "CoreSimulator", "Devices")},
		{"Xcode Archives", filepath.Join(home, "Library", "Developer", "Xcode", "Archives")},
		{"iOS Device Backups", filepath.Join(home, "Library", "Application Support", "MobileSync", "Backup")},
		{"Android SDK", filepath.Join(home, "Library", "Android", "sdk")},
		{"Gradle Cache", filepath.Join(home, ".gradle", "caches")},
		{"Homebrew Cache", filepath.Join(home, "Library", "Caches", "Homebrew")},
		{"Go Build Cache", filepath.Join(home, "Library", "Caches", "go-build")},
		{"Go Module Cache", filepath.Join(home, "go", "pkg", "mod", "cache")},
		{"Playwright Browsers", filepath.Join(home, "Library", "Caches", "ms-playwright")},
		{"Chrome On-Device AI Model", filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "OptGuideOnDeviceModel")},
		{"Cursor Snapshots", filepath.Join(home, "Library", "Application Support", "Cursor", "snapshots", "codebases")},
		{"Codex Runtimes Cache", filepath.Join(home, ".cache", "codex-runtimes")},
		{"Codex Cache", filepath.Join(home, "Library", "Caches", "Codex")},
		{"Hugging Face Models", filepath.Join(home, ".cache", "huggingface", "hub")},
		{"Ollama Models", filepath.Join(home, ".ollama", "models")},
		{"User Caches", filepath.Join(home, "Library", "Caches")},
		{"User Logs", filepath.Join(home, "Library", "Logs")},
		{"Trash", filepath.Join(home, ".Trash")},
	}
	if matches, err := filepath.Glob(filepath.Join(home, "Library", "Group Containers", "*dev.orbstack", "data")); err == nil {
		for _, m := range matches {
			candidates = append(candidates, insightSpec{name: "OrbStack Data", path: m})
			break
		}
	}
	var existing []insightSpec
	for _, c := range candidates {
		if fi, err := os.Lstat(c.path); err == nil && fi.IsDir() {
			existing = append(existing, c)
		}
	}
	return existing
}

func measureSingleTarget(ctx context.Context, name, full string, isInsight bool, sem chan struct{}, matcher *registryMatcher) Entry {
	fi, err := os.Lstat(full)
	if err != nil {
		return Entry{
			Name:    name,
			Path:    full,
			Insight: isInsight,
			Status:  StatusUnavailable,
			Error:   err.Error(),
		}
	}
	if !fi.IsDir() {
		e := Entry{
			Name:    name,
			Path:    full,
			Size:    allocatedBytes(fi),
			Files:   1,
			IsDir:   false,
			Insight: isInsight,
			Status:  StatusComplete,
			ModTime: fi.ModTime(),
		}
		annotateEntry(&e, matcher)
		return e
	}
	dev, hasDev := statDevice(fi)
	var seen sync.Map
	sz, files, partial := measureDirConcurrent(ctx, full, dev, hasDev, &seen, nil, sem)
	st := StatusComplete
	if partial {
		st = StatusPartial
	}
	e := Entry{
		Name:    name,
		Path:    full,
		Size:    sz,
		Files:   files,
		IsDir:   true,
		Insight: isInsight,
		Status:  st,
		ModTime: fi.ModTime(),
	}
	annotateEntry(&e, matcher)
	return e
}

// measureDirConcurrent walks root recursively while fanning out child
// directories across sem when workers are available, staying strictly on the
// same filesystem device.
func measureDirConcurrent(
	ctx context.Context,
	root string,
	rootDev uint64,
	hasRootDev bool,
	seenInodes *sync.Map,
	large *largeFileTracker,
	sem chan struct{},
) (int64, int64, bool) {
	var totalBytes atomic.Int64
	var totalFiles atomic.Int64
	var partial atomic.Bool

	var walk func(dir string)
	walk = func(dir string) {
		if ctx.Err() != nil {
			partial.Store(true)
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				partial.Store(true)
			}
			return
		}

		var subWg sync.WaitGroup
		for _, de := range entries {
			if ctx.Err() != nil {
				partial.Store(true)
				break
			}
			full := filepath.Join(dir, de.Name())
			dt := de.Type()
			if dt&fs.ModeSymlink != 0 {
				if info, ierr := de.Info(); ierr == nil {
					totalBytes.Add(allocatedBytes(info))
					totalFiles.Add(1)
				}
				continue
			}
			if dt.IsDir() {
				if hasRootDev {
					if info, ierr := de.Info(); ierr == nil {
						if cdev, ok := statDevice(info); ok && cdev != rootDev {
							continue
						}
					}
				}
				// Try to offload subdirectory to a spare worker without deadlocking.
				select {
				case sem <- struct{}{}:
					subWg.Add(1)
					go func(sub string) {
						defer func() {
							<-sem
							subWg.Done()
						}()
						walk(sub)
					}(full)
				default:
					walk(full)
				}
				continue
			}

			info, ierr := de.Info()
			if ierr != nil {
				if !errors.Is(ierr, os.ErrNotExist) {
					partial.Store(true)
				}
				continue
			}
			if info.IsDir() {
				if hasRootDev {
					if cdev, ok := statDevice(info); ok && cdev != rootDev {
						continue
					}
				}
				walk(full)
				continue
			}
			sz := countFileSize(info, seenInodes)
			totalBytes.Add(sz)
			totalFiles.Add(1)
			if large != nil && sz > 0 {
				large.add(LargeFile{
					Name:    de.Name(),
					Path:    full,
					Size:    sz,
					ModTime: info.ModTime(),
				})
			}
		}
		subWg.Wait()
	}

	// Acquire one top-level slot if available.
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
		walk(root)
	case <-ctx.Done():
		partial.Store(true)
	}
	return totalBytes.Load(), totalFiles.Load(), partial.Load()
}

func countFileSize(info os.FileInfo, seenInodes *sync.Map) int64 {
	if id, ok := statIdentity(info); ok {
		if _, dup := seenInodes.LoadOrStore(id, struct{}{}); dup {
			return 0
		}
	}
	return allocatedBytes(info)
}

func normalizeOptions(opts Options) Options {
	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	if opts.HomeDir != "" {
		opts.HomeDir = filepath.Clean(opts.HomeDir)
	}
	if opts.TopN == 0 {
		opts.TopN = defaultTopN
	} else if opts.TopN < 0 {
		opts.TopN = 0 // explicitly unlimited
	}
	if opts.LargeFileLimit == 0 {
		opts.LargeFileLimit = defaultLargeFileLimit
	} else if opts.LargeFileLimit < 0 {
		opts.LargeFileLimit = 0 // explicitly disabled
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxWorkers <= 0 {
		w := runtime.NumCPU() * 2
		if w < 4 {
			w = 4
		}
		if w > 16 {
			w = 16
		}
		opts.MaxWorkers = w
	}
	return opts
}

func expandHome(raw, home string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("analyze: empty path")
	}
	switch {
	case p == "~" || p == "$HOME" || p == "${HOME}":
		return home, nil
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:]), nil
	case strings.HasPrefix(p, "$HOME/"):
		return filepath.Join(home, p[len("$HOME/"):]), nil
	case strings.HasPrefix(p, "${HOME}/"):
		return filepath.Join(home, p[len("${HOME}/"):]), nil
	default:
		return p, nil
	}
}

func sortEntries(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Size != entries[j].Size {
			return entries[i].Size > entries[j].Size
		}
		return entries[i].Path < entries[j].Path
	})
}

// ---- Registry cross-reference & artifact detection ----

type registryRule struct {
	entryID string
	path    string
	isGlob  bool
}

type registryMatcher struct {
	rules []registryRule
}

func newRegistryMatcher(home string, entries []registry.Entry) *registryMatcher {
	m := &registryMatcher{}
	for _, e := range entries {
		if e.Kind != registry.KindCleanup || e.Primitive.Type != registry.PrimitiveFS || e.Primitive.FS == nil {
			continue
		}
		for _, raw := range e.Primitive.FS.Paths {
			exp, err := expandHome(raw, home)
			if err != nil {
				continue
			}
			exp = filepath.Clean(exp)
			m.rules = append(m.rules, registryRule{
				entryID: e.ID,
				path:    exp,
				isGlob:  strings.ContainsAny(exp, "*?["),
			})
		}
	}
	return m
}

func (m *registryMatcher) match(target string) []string {
	if m == nil || target == "" {
		return nil
	}
	clean := filepath.Clean(target)
	seen := make(map[string]struct{})
	var ids []string
	for _, r := range m.rules {
		matched := false
		if r.isGlob {
			if ok, err := filepath.Match(r.path, clean); err == nil && ok {
				matched = true
			}
		} else {
			if clean == r.path || strings.HasPrefix(clean, r.path+string(filepath.Separator)) {
				matched = true
			}
		}
		if matched {
			if _, dup := seen[r.entryID]; !dup {
				seen[r.entryID] = struct{}{}
				ids = append(ids, r.entryID)
			}
		}
	}
	sort.Strings(ids)
	return ids
}

var dependencyDirs = map[string]bool{
	"node_modules":     true,
	"bower_components": true,
	".pnpm-store":      true,
	"venv":             true,
	".venv":            true,
	"virtualenv":       true,
	"Pods":             true,
	"Carthage":         true,
	".dart_tool":       true,
}

var buildOutputDirs = map[string]bool{
	"target":         true,
	"dist":           true,
	"build":          true,
	".next":          true,
	".nuxt":          true,
	".output":        true,
	".parcel-cache":  true,
	".turbo":         true,
	".vite":          true,
	".nx":            true,
	".svelte-kit":    true,
	".astro":         true,
	".build":         true,
	"DerivedData":    true,
	"__pycache__":    true,
	".pytest_cache":  true,
	".mypy_cache":    true,
	".ruff_cache":    true,
	"coverage":       true,
}

func annotateEntry(e *Entry, matcher *registryMatcher) {
	if ids := matcher.match(e.Path); len(ids) > 0 {
		e.MatchedEntries = ids
		e.Cleanable = true
		return
	}
	if !e.IsDir {
		return
	}
	base := filepath.Base(e.Path)
	switch {
	case dependencyDirs[base]:
		e.Cleanable = true
		e.ArtifactKind = "dependencies"
	case buildOutputDirs[base]:
		e.Cleanable = true
		e.ArtifactKind = "build-output"
	case hasBuildToolCacheDirTag(e.Path):
		e.Cleanable = true
		e.ArtifactKind = "build-output"
	}
}

func hasBuildToolCacheDirTag(dir string) bool {
	tagPath := filepath.Join(dir, cacheDirTagFileName)
	info, err := os.Lstat(tagPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(tagPath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head, err := io.ReadAll(io.LimitReader(f, cacheDirTagReadLimit))
	if err != nil {
		return false
	}
	text := string(head)
	if !strings.HasPrefix(text, cacheDirTagSignature) {
		return false
	}
	return strings.Contains(text, "created by cargo") || strings.Contains(text, "Swift Package Manager")
}

// ---- Bounded top-K large file tracker ----

type largeFileHeap []LargeFile

func (h largeFileHeap) Len() int { return len(h) }
func (h largeFileHeap) Less(i, j int) bool {
	if h[i].Size != h[j].Size {
		return h[i].Size < h[j].Size
	}
	return h[i].Path > h[j].Path
}
func (h largeFileHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *largeFileHeap) Push(x any)   { *h = append(*h, x.(LargeFile)) }
func (h *largeFileHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type largeFileTracker struct {
	mu    sync.Mutex
	limit int
	h     largeFileHeap
}

func newLargeFileTracker(limit int) *largeFileTracker {
	if limit <= 0 {
		return nil
	}
	return &largeFileTracker{limit: limit}
}

func (t *largeFileTracker) add(lf LargeFile) {
	if t == nil || t.limit <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.h) < t.limit {
		heap.Push(&t.h, lf)
		return
	}
	if lf.Size > t.h[0].Size {
		t.h[0] = lf
		heap.Fix(&t.h, 0)
	}
}

func (t *largeFileTracker) sorted() []LargeFile {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]LargeFile, len(t.h))
	copy(out, t.h)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return out[i].Path < out[j].Path
	})
	return out
}
