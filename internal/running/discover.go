package running

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type processInfo struct {
	PID      int
	PPID     int
	CPU      float64
	RSSBytes int64
	ExecPath string
}

type discoveryResult struct {
	Supported  bool
	Diagnostic string
	Apps       []App
	Procs      map[int]processInfo
}

type rawEntry struct {
	Name          string
	BundleID      string
	BundlePath    string
	ExecPath      string
	PID           int
	Type          AppType
	Hidden        bool
	InFront       bool
	CoalitionID   int
	CoalitionPIDs []int
	HasCoalition  bool
}

var (
	lsEntryHeaderRe = regexp.MustCompile(`^\s*\d+\)\s+"((?:\\.|[^"])*)"\s+ASN:\S+:(.*)$`)
	lsPIDRe         = regexp.MustCompile(`(?:^|\s)pid\s*=\s*(\d+)`)
	lsTypeRe        = regexp.MustCompile(`type="([^"]+)"`)
	lsCoalitionRe   = regexp.MustCompile(`^coalition:\s*(\d+)(?:\s*\{([^}]*)\})?`)
)

func parseLSAppInfoList(data []byte) []rawEntry {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var entries []rawEntry
	var cur *rawEntry
	flush := func() {
		if cur != nil && cur.PID > 0 {
			entries = append(entries, *cur)
		}
		cur = nil
	}
	for _, line := range lines {
		if m := lsEntryHeaderRe.FindStringSubmatch(line); m != nil {
			flush()
			entry := &rawEntry{Name: unescapeQuoted(m[1])}
			suffix := m[2]
			entry.Hidden = strings.Contains(suffix, "(hidden)")
			entry.InFront = strings.Contains(suffix, "(in front)")
			cur = entry
			continue
		}
		if cur == nil {
			continue
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "bundleID="):
			cur.BundleID = parseLSValue(strings.TrimSpace(strings.TrimPrefix(trimmed, "bundleID=")))
		case strings.HasPrefix(trimmed, "bundle path="):
			cur.BundlePath = parseLSValue(strings.TrimSpace(strings.TrimPrefix(trimmed, "bundle path=")))
		case strings.HasPrefix(trimmed, "executable path="):
			cur.ExecPath = parseLSValue(strings.TrimSpace(strings.TrimPrefix(trimmed, "executable path=")))
		case strings.HasPrefix(trimmed, "pid"):
			if m := lsPIDRe.FindStringSubmatch(trimmed); m != nil {
				if pid, err := strconv.Atoi(m[1]); err == nil {
					cur.PID = pid
				}
			}
			if m := lsTypeRe.FindStringSubmatch(trimmed); m != nil {
				cur.Type = AppType(m[1])
			}
		case strings.HasPrefix(trimmed, "coalition:"):
			if m := lsCoalitionRe.FindStringSubmatch(trimmed); m != nil {
				cur.HasCoalition = true
				cur.CoalitionID, _ = strconv.Atoi(m[1])
				if m[2] != "" {
					cur.CoalitionPIDs = parsePIDList(m[2])
				}
			}
		}
	}
	flush()
	return entries
}

func parseLSValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[ NULL ]" || raw == "[NULL]" {
		return ""
	}
	if strings.HasPrefix(raw, "\"") {
		if end := strings.LastIndex(raw, "\""); end > 0 {
			raw = raw[:end+1]
		}
		if u, err := strconv.Unquote(raw); err == nil {
			return u
		}
		if len(raw) >= 2 {
			return raw[1 : len(raw)-1]
		}
	}
	return raw
}

func unescapeQuoted(raw string) string {
	if u, err := strconv.Unquote(`"` + raw + `"`); err == nil {
		return u
	}
	return raw
}

func parsePIDList(raw string) []int {
	fields := strings.Fields(raw)
	out := make([]int, 0, len(fields))
	for _, f := range fields {
		pid, err := strconv.Atoi(strings.Trim(f, ","))
		if err == nil && pid > 0 {
			out = append(out, pid)
		}
	}
	return out
}

func parsePS(data []byte) map[int]processInfo {
	procs := make(map[int]processInfo)
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		proc, ok := parsePSLine(line)
		if ok {
			procs[proc.PID] = proc
		}
	}
	return procs
}

// parsePSLine parses `ps -axo pid=,ppid=,pcpu=,rss=,comm=`. The comm column
// is the executable path and may itself contain spaces, so only the first
// four whitespace-delimited columns are split and the remainder is preserved.
func parsePSLine(line string) (processInfo, bool) {
	rest := strings.TrimLeft(line, " \t")
	if rest == "" {
		return processInfo{}, false
	}
	idx := 0
	fields := make([]string, 0, 4)
	for len(fields) < 4 {
		start := idx
		for idx < len(rest) && rest[idx] != ' ' && rest[idx] != '\t' {
			idx++
		}
		if idx == start {
			return processInfo{}, false
		}
		fields = append(fields, rest[start:idx])
		for idx < len(rest) && (rest[idx] == ' ' || rest[idx] == '\t') {
			idx++
		}
	}
	comm := strings.TrimSpace(rest[idx:])
	if comm == "" {
		return processInfo{}, false
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 0 {
		return processInfo{}, false
	}
	ppid, _ := strconv.Atoi(fields[1])
	cpu, _ := strconv.ParseFloat(fields[2], 64)
	rssKB, _ := strconv.ParseInt(fields[3], 10, 64)
	if rssKB < 0 {
		rssKB = 0
	}
	return processInfo{
		PID:      pid,
		PPID:     ppid,
		CPU:      cpu,
		RSSBytes: rssKB * 1024,
		ExecPath: comm,
	}, true
}

// buildApps turns parsed lsappinfo entries and the ps process table into
// running app records. Coalition metrics are aggregated across the real
// member PIDs with global PID deduplication; each member PID is attributed to
// the nearest app main PID on its direct PPID chain first, so a child app
// launched by a terminal/neowind process is not double-counted as the parent.
func buildApps(entries []rawEntry, procs map[int]processInfo) []App {
	apps := make([]App, 0, len(entries))
	mainByPID := make(map[int]int, len(entries))
	coalitionByApp := make([][]int, 0, len(entries))
	uniquePIDs := make(map[int]struct{})

	for _, entry := range entries {
		if entry.PID <= 0 {
			continue
		}
		if _, dup := mainByPID[entry.PID]; dup {
			continue
		}
		app := App{
			PID:         entry.PID,
			Name:        entry.Name,
			BundleID:    entry.BundleID,
			BundlePath:  entry.BundlePath,
			ExecPath:    entry.ExecPath,
			Type:        entry.Type,
			Hidden:      entry.Hidden,
			InFront:     entry.InFront,
			CoalitionID: entry.CoalitionID,
		}
		if proc, ok := procs[entry.PID]; ok {
			app.PPID = proc.PPID
		}
		app.LockKey = CanonicalLockKey(app.BundleID, app.BundlePath, app.ExecPath)

		memberSet := map[int]struct{}{entry.PID: {}}
		for _, pid := range entry.CoalitionPIDs {
			if pid > 0 {
				memberSet[pid] = struct{}{}
			}
		}
		members := make([]int, 0, len(memberSet))
		for pid := range memberSet {
			members = append(members, pid)
			uniquePIDs[pid] = struct{}{}
		}
		sort.Ints(members)
		// Preserve the raw coalition membership for owner selection below.
		mainByPID[entry.PID] = len(apps)
		apps = append(apps, app)
		coalitionByApp = append(coalitionByApp, members)
	}

	if len(apps) == 0 {
		return apps
	}

	// Build reverse coalition membership for fallback when a coalition PID
	// has no app main PID ancestor in the PPID chain.
	memberApps := make(map[int][]int)
	for appIdx, members := range coalitionByApp {
		for _, pid := range members {
			memberApps[pid] = append(memberApps[pid], appIdx)
		}
	}

	allPIDs := make([]int, 0, len(uniquePIDs))
	for pid := range uniquePIDs {
		allPIDs = append(allPIDs, pid)
	}
	sort.Ints(allPIDs)

	ownedPIDs := make([][]int, len(apps))
	for _, pid := range allPIDs {
		owner, ok := ownerForPID(pid, mainByPID, procs)
		if !ok {
			candidates := memberApps[pid]
			if len(candidates) == 0 {
				continue
			}
			// Deterministic fallback: prefer the entry with the largest main
			// PID (the nested/younger app in a shared coalition).
			owner = candidates[0]
			for _, cand := range candidates[1:] {
				if apps[cand].PID > apps[owner].PID {
					owner = cand
				}
			}
		}
		ownedPIDs[owner] = append(ownedPIDs[owner], pid)
		if proc, exists := procs[pid]; exists {
			apps[owner].CPUPercent += proc.CPU
			apps[owner].RSSBytes += proc.RSSBytes
		}
	}
	for i := range apps {
		sort.Ints(ownedPIDs[i])
		apps[i].CoalitionPIDs = ownedPIDs[i]
	}
	return apps
}

// ownerForPID walks the direct PPID chain from pid upward and returns the
// nearest app main PID owner.
func ownerForPID(pid int, mainByPID map[int]int, procs map[int]processInfo) (int, bool) {
	cur := pid
	seen := make(map[int]struct{})
	for depth := 0; depth < 64 && cur > 0; depth++ {
		if _, cycle := seen[cur]; cycle {
			break
		}
		seen[cur] = struct{}{}
		if owner, ok := mainByPID[cur]; ok {
			return owner, true
		}
		proc, ok := procs[cur]
		if !ok {
			break
		}
		cur = proc.PPID
	}
	return 0, false
}

func buildAncestors(selfPID int, procs map[int]processInfo) (map[int]bool, []processInfo) {
	pids := make(map[int]bool)
	var ancestors []processInfo
	if selfPID <= 0 {
		return pids, ancestors
	}
	seen := map[int]bool{selfPID: true}
	cur := selfPID
	for depth := 0; depth < 64; depth++ {
		proc, ok := procs[cur]
		if !ok {
			break
		}
		ppid := proc.PPID
		if ppid <= 0 || seen[ppid] {
			break
		}
		seen[ppid] = true
		pids[ppid] = true
		if parent, exists := procs[ppid]; exists {
			ancestors = append(ancestors, parent)
			cur = ppid
			continue
		}
		break
	}
	return pids, ancestors
}
