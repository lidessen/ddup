package primitives

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lidessen/ddup/internal/registry"
)

const defaultProbeTimeout = 30 * time.Second

type cmdPrimitive struct {
	deps Dependencies
}

type probeRecord struct {
	Name     string
	Current  string
	Latest   string
	Size     int64
	Metadata map[string]string
}

type cmdRunPlan struct {
	command        string
	args           []string
	workdir        string
	timeoutSeconds int
	perItem        bool
}

func cmdSpecFor(entry registry.Entry) (*registry.CmdSpec, error) {
	if entry.Primitive.Cmd == nil || entry.Primitive.Type != registry.PrimitiveCmd {
		return nil, fmt.Errorf("%w: entry %q: missing cmd spec", ErrInvalidSpec, entry.ID)
	}
	return entry.Primitive.Cmd, nil
}

var shellBinaries = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true,
	"dash": true, "ksh": true, "csh": true, "tcsh": true, "ash": true,
}

func isShellSuffix(base string) bool {
	for shell := range shellBinaries {
		if strings.HasSuffix(base, shell) {
			return true
		}
	}
	return false
}

// validateNoShell rejects direct shell binaries and any argv that smuggles a
// shell "-c" wrapper. Execution never goes through a shell interpreter.
func validateNoShell(command string, args []string) error {
	c := strings.TrimSpace(command)
	if c == "" {
		return fmt.Errorf("%w: empty command", ErrInvalidSpec)
	}
	if strings.ContainsRune(c, 0) {
		return fmt.Errorf("%w: command contains NUL byte", ErrInvalidSpec)
	}
	base := strings.ToLower(filepath.Base(c))
	if shellBinaries[base] {
		return fmt.Errorf("%w: %q", ErrShellExecution, command)
	}
	hasDashC := false
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("%w: argument contains NUL byte", ErrInvalidSpec)
		}
		if a == "-c" {
			hasDashC = true
		}
	}
	if hasDashC {
		for _, a := range args {
			if a == "-c" {
				continue
			}
			ab := strings.ToLower(filepath.Base(a))
			if shellBinaries[ab] || isShellSuffix(ab) {
				return fmt.Errorf("%w: %q -c wrapper", ErrShellExecution, a)
			}
		}
	}
	if base == "env" {
		for _, a := range args {
			if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
				continue
			}
			if shellBinaries[strings.ToLower(filepath.Base(a))] {
				return fmt.Errorf("%w: %q via env", ErrShellExecution, a)
			}
			break
		}
	}
	return nil
}

func (p *cmdPrimitive) runPlan(spec *registry.CmdSpec) (cmdRunPlan, error) {
	var plan cmdRunPlan
	if spec.Run != nil {
		plan = cmdRunPlan{
			command:        spec.Run.Command,
			args:           append([]string(nil), spec.Run.Args...),
			workdir:        spec.Run.WorkingDir,
			timeoutSeconds: spec.Run.TimeoutSeconds,
			perItem:        spec.Run.PerItem,
		}
		if plan.workdir == "" {
			plan.workdir = spec.WorkingDir
		}
		if plan.timeoutSeconds == 0 {
			plan.timeoutSeconds = spec.TimeoutSeconds
		}
	} else {
		plan = cmdRunPlan{
			command:        spec.Command,
			args:           append([]string(nil), spec.Args...),
			workdir:        spec.WorkingDir,
			timeoutSeconds: spec.TimeoutSeconds,
		}
	}
	if strings.TrimSpace(plan.command) == "" {
		return plan, fmt.Errorf("%w: no run command configured", ErrInvalidSpec)
	}
	if err := validateNoShell(plan.command, plan.args); err != nil {
		return plan, err
	}
	return plan, nil
}

// Scan performs read-only discovery. With no probe it reports a single planned
// item without executing anything; with a probe it runs only the read-only
// probe command.
func (p *cmdPrimitive) Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error) {
	spec, err := cmdSpecFor(entry)
	if err != nil {
		return nil, err
	}
	if spec.Probe == nil {
		return p.scanPlanned(entry, spec)
	}
	return p.scanProbe(ctx, entry, spec)
}

func (p *cmdPrimitive) scanPlanned(entry registry.Entry, spec *registry.CmdSpec) (*ScanResult, error) {
	plan, err := p.runPlan(spec)
	if err != nil {
		return nil, err
	}
	md := map[string]string{
		"command":  plan.command,
		"per_item": boolStr(plan.perItem),
	}
	item := Item{
		ID:       entry.ID,
		Title:    entry.Name,
		Target:   plan.command,
		Kind:     entry.Kind,
		Reason:   "planned",
		Metadata: md,
	}
	return &ScanResult{EntryID: entry.ID, Items: []Item{item}}, nil
}

func (p *cmdPrimitive) scanProbe(ctx context.Context, entry registry.Entry, spec *registry.CmdSpec) (*ScanResult, error) {
	probe := spec.Probe
	res := &ScanResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	if err := validateNoShell(probe.Command, probe.Args); err != nil {
		return nil, err
	}
	workdir := probe.WorkingDir
	if workdir == "" {
		workdir = spec.WorkingDir
	}
	if workdir != "" {
		if guardErr := p.deps.Guard.Check(workdir); guardErr != nil {
			diag := guardDiagnostic(entry, workdir, guardErr)
			addDiag(diag)
			res.Skipped = true
			res.SkipReason = "working directory blocked: " + diag.Message
			return res, nil
		}
	}

	tctx, cancel := withTimeout(ctx, probe.TimeoutSeconds, defaultProbeTimeout)
	defer cancel()
	out, runErr := runWithXcrunFallback(tctx, p.deps.ExecRunner, Command{Name: probe.Command, Args: probe.Args, Dir: workdir})
	if runErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(tctx.Err(), context.DeadlineExceeded) {
			msg := fmt.Sprintf("probe timed out after %s", probeTimeout(probe.TimeoutSeconds))
			addDiag(Diagnostic{Level: LevelError, Code: CodeTimeout, Message: msg, Target: probe.Command})
			res.Skipped = true
			res.SkipReason = msg
			return res, nil
		}
		_, isExit := exitCodeOf(runErr, out)
		if !isExit || !probe.AllowNonZeroExit {
			msg := probeErrorDetail(runErr, out)
			addDiag(Diagnostic{Level: LevelError, Code: CodeProbeFailed, Message: msg, Target: probe.Command})
			res.Skipped = true
			res.SkipReason = msg
			return res, nil
		}
	}

	records, parseErr := parseProbeOutput(out.Stdout, probe, entry.Name)
	if parseErr != nil {
		msg := "parse probe output: " + parseErr.Error()
		addDiag(Diagnostic{Level: LevelError, Code: CodeParseFailed, Message: msg, Target: probe.Command})
		res.Skipped = true
		res.SkipReason = msg
		return res, nil
	}
	items := buildProbeItems(entry, records)
	sortItems(items)
	res.Items = items
	res.TotalBytes = totalItemBytes(items)
	return res, nil
}

// runWithXcrunFallback runs cmd directly and, on macOS when `xcrun simctl ...`
// fails because xcode-select points to Command Line Tools instead of Xcode.app,
// retries once with DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer.
func runWithXcrunFallback(ctx context.Context, runner ExecRunner, cmd Command) (ExecOutput, error) {
	out, err := runDirect(ctx, runner, cmd)
	if err == nil || runtime.GOOS != "darwin" {
		return out, err
	}
	if filepath.Base(cmd.Name) != "xcrun" || len(cmd.Args) == 0 || cmd.Args[0] != "simctl" {
		return out, err
	}
	if os.Getenv("DEVELOPER_DIR") != "" {
		return out, err
	}
	const xcodeDevDir = "/Applications/Xcode.app/Contents/Developer"
	if _, statErr := os.Stat(filepath.Join(xcodeDevDir, "usr", "bin", "simctl")); statErr != nil {
		return out, err
	}
	retry := cmd
	retry.Env = append(append([]string(nil), cmd.Env...), "DEVELOPER_DIR="+xcodeDevDir)
	return runDirect(ctx, runner, retry)
}

func probeTimeout(seconds int) string {
	if seconds > 0 {
		return fmt.Sprintf("%d seconds", seconds)
	}
	return defaultProbeTimeout.String()
}

func probeErrorDetail(err error, out ExecOutput) string {
	stderr := strings.TrimSpace(string(out.Stderr))
	if code, ok := exitCodeOf(err, out); ok {
		msg := fmt.Sprintf("probe exited with status %d", code)
		if stderr != "" {
			msg += ": " + stderr
		}
		return msg
	}
	if stderr != "" {
		return err.Error() + ": " + stderr
	}
	return err.Error()
}

func buildProbeItems(entry registry.Entry, records []probeRecord) []Item {
	items := make([]Item, 0, len(records))
	seen := make(map[string]int)
	for i, rec := range records {
		metadata := cloneMetadata(rec.Metadata)
		if metadata == nil {
			metadata = make(map[string]string)
		}
		if rec.Name != "" {
			metadata["name"] = rec.Name
		}
		if rec.Current != "" {
			metadata["current_version"] = rec.Current
		}
		if rec.Latest != "" {
			metadata["latest_version"] = rec.Latest
		}
		if rec.Size > 0 {
			metadata["size_bytes"] = strconv.FormatInt(rec.Size, 10)
		}
		id := rec.Name
		if id == "" {
			id = fmt.Sprintf("%s#%d", entry.ID, i+1)
		}
		if seen[id] > 0 {
			base := id
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s#%d", base, n)
				if seen[candidate] == 0 {
					id = candidate
					break
				}
			}
		}
		seen[id]++

		title := rec.Name
		if title == "" {
			title = entry.Name
		}
		target := rec.Name
		if target == "" {
			target = entry.ID
		}
		reason := ""
		if rec.Current != "" && rec.Latest != "" && CompareVersions(rec.Latest, rec.Current) > 0 {
			reason = "update available"
		}
		items = append(items, Item{
			ID:             id,
			Title:          title,
			Target:         target,
			Kind:           entry.Kind,
			Bytes:          rec.Size,
			CurrentVersion: rec.Current,
			LatestVersion:  rec.Latest,
			Reason:         reason,
			Metadata:       metadata,
		})
	}
	return items
}

func parseProbeOutput(data []byte, probe *registry.CmdProbeSpec, entryName string) ([]probeRecord, error) {
	text := string(data)
	switch probe.Parser {
	case "", "lines":
		return extractLines(text, probe)
	case "json":
		return extractJSONRecords(data, probe)
	case "regex":
		return extractRegex(text, probe)
	case "semver":
		return extractSemver(text, probe, entryName)
	default:
		return nil, fmt.Errorf("unsupported parser %q", probe.Parser)
	}
}

// --- JSON parser ---

func decodeJSONValue(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("unexpected trailing JSON value")
		}
		return nil, err
	}
	return v, nil
}

func normalizeJSONPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "$" {
		return ""
	}
	p = strings.TrimPrefix(p, "$.")
	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")
	return p
}

func lookupJSONPath(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	cur := v
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			continue
		}
		switch tv := cur.(type) {
		case map[string]any:
			next, ok := tv[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(tv) {
				return nil, false
			}
			cur = tv[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func extractJSONRecords(data []byte, probe *registry.CmdProbeSpec) ([]probeRecord, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var roots []any
	if v, err := decodeJSONValue(trimmed); err == nil {
		roots = []any{v}
	} else {
		var parsed []any
		for _, rawLine := range strings.Split(string(trimmed), "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			lv, lerr := decodeJSONValue([]byte(line))
			if lerr != nil {
				return nil, fmt.Errorf("invalid JSON: %v", err)
			}
			parsed = append(parsed, lv)
		}
		if len(parsed) == 0 {
			return nil, fmt.Errorf("invalid JSON: %v", err)
		}
		roots = parsed
	}

	path := normalizeJSONPath(probe.JSONPath)
	var records []probeRecord
	for _, root := range roots {
		selected := root
		if path != "" {
			v, ok := lookupJSONPath(root, path)
			if !ok {
				return nil, fmt.Errorf("json_path %q not found", probe.JSONPath)
			}
			selected = v
		}
		recs, err := recordsFromJSONValue(selected, probe, "")
		if err != nil {
			return nil, err
		}
		records = append(records, recs...)
	}
	return records, nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func lookupField(m map[string]any, field string) (any, bool) {
	if field == "" {
		return nil, false
	}
	if v, ok := m[field]; ok {
		return v, true
	}
	for _, k := range sortedKeys(m) {
		if strings.EqualFold(k, field) {
			return m[k], true
		}
	}
	return nil, false
}

func valueToString(v any) string {
	switch tv := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(tv)
	case []any:
		parts := make([]string, 0, len(tv))
		for _, elem := range tv {
			if s := valueToString(elem); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func isSingleJSONRecord(m map[string]any, probe *registry.CmdProbeSpec) bool {
	if len(m) == 0 {
		return true
	}
	for _, f := range []string{probe.NameField, probe.CurrentField, probe.LatestField, probe.SizeField} {
		if f == "" {
			continue
		}
		if _, ok := lookupField(m, f); ok {
			return true
		}
	}
	for _, generic := range []string{"name", "id", "title", "package", "type"} {
		if _, ok := lookupField(m, generic); ok {
			return true
		}
	}
	for _, v := range m {
		switch v.(type) {
		case map[string]any, []any:
			return false
		}
	}
	return true
}

func recordsFromJSONValue(v any, probe *registry.CmdProbeSpec, fallbackName string) ([]probeRecord, error) {
	switch tv := v.(type) {
	case nil:
		return nil, nil
	case []any:
		var out []probeRecord
		for _, elem := range tv {
			recs, err := recordsFromJSONValue(elem, probe, fallbackName)
			if err != nil {
				return nil, err
			}
			out = append(out, recs...)
		}
		return out, nil
	case map[string]any:
		if len(tv) == 0 {
			return nil, nil
		}
		if isSingleJSONRecord(tv, probe) {
			if probe.FilterField != "" {
				if !strings.EqualFold(jsonFieldString(tv, probe.FilterField), probe.FilterValue) {
					return nil, nil
				}
			}
			rec := recordFromJSONMap(tv, probe, fallbackName)
			if probe.SkipZeroSize && rec.Size <= 0 {
				return nil, nil
			}
			return []probeRecord{rec}, nil
		}
		var out []probeRecord
		for _, k := range sortedKeys(tv) {
			val := tv[k]
			switch val.(type) {
			case map[string]any, []any:
				recs, err := recordsFromJSONValue(val, probe, k)
				if err != nil {
					return nil, err
				}
				out = append(out, recs...)
			default:
				out = append(out, probeRecord{
					Name:     k,
					Metadata: map[string]string{"value": valueToString(val)},
				})
			}
		}
		return out, nil
	default:
		return nil, nil
	}
}

func recordFromJSONMap(m map[string]any, probe *registry.CmdProbeSpec, fallbackName string) probeRecord {
	name := jsonFieldString(m, probe.NameField)
	if name == "" {
		for _, generic := range []string{"name", "id", "title", "package", "type"} {
			if v, ok := lookupField(m, generic); ok {
				if s := valueToString(v); s != "" {
					name = s
					break
				}
			}
		}
	}
	if name == "" {
		name = fallbackName
	}
	currentField := probe.CurrentField
	if currentField == "" {
		currentField = "current"
	}
	latestField := probe.LatestField
	if latestField == "" {
		latestField = "latest"
	}
	sizeField := probe.SizeField
	if sizeField == "" {
		sizeField = "size"
	}
	metadata := make(map[string]string)
	for _, k := range sortedKeys(m) {
		if _, nested := m[k].(map[string]any); nested {
			continue
		}
		if s := valueToString(m[k]); s != "" {
			metadata[k] = s
		}
	}
	return probeRecord{
		Name:     name,
		Current:  jsonFieldString(m, currentField),
		Latest:   jsonFieldString(m, latestField),
		Size:     parseByteSize(jsonFieldString(m, sizeField)),
		Metadata: metadata,
	}
}

func jsonFieldString(m map[string]any, field string) string {
	if field == "" {
		return ""
	}
	v, ok := lookupField(m, field)
	if !ok {
		return ""
	}
	return valueToString(v)
}

var byteSizeRE = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]*)`)

func parseByteSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	m := byteSizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	var mult float64
	switch strings.ToUpper(m[2]) {
	case "", "B":
		mult = 1
	case "K", "KB":
		mult = 1e3
	case "M", "MB":
		mult = 1e6
	case "G", "GB":
		mult = 1e9
	case "T", "TB":
		mult = 1e12
	case "KI", "KIB":
		mult = 1024
	case "MI", "MIB":
		mult = 1024 * 1024
	case "GI", "GIB":
		mult = 1024 * 1024 * 1024
	case "TI", "TIB":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0
	}
	return int64(f * mult)
}

// --- lines / regex / semver parsers ---

func extractLines(text string, probe *registry.CmdProbeSpec) ([]probeRecord, error) {
	var re *regexp.Regexp
	if probe.Pattern != "" {
		compiled, err := regexp.Compile(probe.Pattern)
		if err != nil {
			return nil, fmt.Errorf("compile pattern: %w", err)
		}
		re = compiled
	}
	var out []probeRecord
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" {
			continue
		}
		if re == nil {
			out = append(out, probeRecord{Name: line})
			continue
		}
		match := re.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		rec := recordFromMatch(re, match, probe)
		if rec.Name == "" {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func extractRegex(text string, probe *registry.CmdProbeSpec) ([]probeRecord, error) {
	if probe.Pattern == "" {
		return nil, errors.New("regex parser requires pattern")
	}
	re, err := regexp.Compile(probe.Pattern)
	if err != nil {
		return nil, fmt.Errorf("compile pattern: %w", err)
	}
	var out []probeRecord
	addMatches := func(matches [][]string) {
		for _, m := range matches {
			rec := recordFromMatch(re, m, probe)
			if rec.Name == "" && rec.Current == "" && rec.Latest == "" {
				continue
			}
			out = append(out, rec)
		}
	}
	multiline := strings.Contains(probe.Pattern, `\n`) || strings.Contains(probe.Pattern, "\n") ||
		strings.Contains(probe.Pattern, "(?s)") || strings.Contains(probe.Pattern, "(?m)")
	if multiline {
		addMatches(re.FindAllStringSubmatch(text, -1))
		return out, nil
	}
	for _, raw := range strings.Split(text, "\n") {
		addMatches(re.FindAllStringSubmatch(strings.TrimRight(raw, "\r"), -1))
	}
	return out, nil
}

func recordFromMatch(re *regexp.Regexp, match []string, probe *registry.CmdProbeSpec) probeRecord {
	names := re.SubexpNames()
	named := false
	for i := 1; i < len(names); i++ {
		if names[i] != "" {
			named = true
			break
		}
	}
	group := func(configured, standard string) string {
		if configured != "" {
			if idx := re.SubexpIndex(configured); idx > 0 && idx < len(match) {
				return strings.TrimSpace(match[idx])
			}
		}
		if standard != "" && standard != configured {
			if idx := re.SubexpIndex(standard); idx > 0 && idx < len(match) {
				return strings.TrimSpace(match[idx])
			}
		}
		return ""
	}
	var name, current, latest, sizeStr string
	if named {
		name = group(probe.NameField, "name")
		current = group(probe.CurrentField, "current")
		latest = group(probe.LatestField, "latest")
		sizeStr = group(probe.SizeField, "size")
	} else if len(match) > 1 {
		positional := func(n int) string {
			if n < len(match) {
				return strings.TrimSpace(match[n])
			}
			return ""
		}
		name, current, latest, sizeStr = positional(1), positional(2), positional(3), positional(4)
	}
	if name == "" {
		name = strings.TrimSpace(match[0])
	}
	var metadata map[string]string
	if named {
		metadata = make(map[string]string)
		for i, n := range names {
			if i == 0 || n == "" || i >= len(match) {
				continue
			}
			if v := strings.TrimSpace(match[i]); v != "" {
				metadata[n] = v
			}
		}
	}
	return probeRecord{
		Name:     name,
		Current:  current,
		Latest:   latest,
		Size:     parseByteSize(sizeStr),
		Metadata: metadata,
	}
}

var semverRE = regexp.MustCompile(`v?\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?`)

func isVersionLeadChar(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '.' || b == '+' || b == '-'
}

func isVersionTailChar(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '.'
}

func findSemverMatches(text string) []string {
	idxs := semverRE.FindAllStringIndex(text, -1)
	var out []string
	for _, idx := range idxs {
		start, end := idx[0], idx[1]
		if start > 0 && isVersionLeadChar(text[start-1]) {
			continue
		}
		if end < len(text) && isVersionTailChar(text[end]) {
			continue
		}
		v := strings.TrimPrefix(strings.TrimPrefix(text[start:end], "v"), "V")
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func findNamedVersionGroup(re *regexp.Regexp, match []string) string {
	for _, name := range []string{"version", "current", "current_version"} {
		if idx := re.SubexpIndex(name); idx > 0 && idx < len(match) {
			if v := strings.TrimSpace(match[idx]); v != "" {
				return v
			}
		}
	}
	return ""
}

func extractSemver(text string, probe *registry.CmdProbeSpec, defaultName string) ([]probeRecord, error) {
	var versions []string
	if probe.Pattern != "" {
		re, err := regexp.Compile(probe.Pattern)
		if err != nil {
			return nil, fmt.Errorf("compile pattern: %w", err)
		}
		for _, match := range re.FindAllStringSubmatch(text, -1) {
			matched := match[0]
			if named := findNamedVersionGroup(re, match); named != "" {
				matched = named
			}
			versions = append(versions, findSemverMatches(matched)...)
		}
	} else {
		versions = findSemverMatches(text)
	}
	if len(versions) == 0 {
		return nil, nil
	}
	out := make([]probeRecord, 0, len(versions))
	for _, v := range versions {
		out = append(out, probeRecord{
			Name:     defaultName,
			Current:  v,
			Metadata: map[string]string{"version": v},
		})
	}
	return out, nil
}

// --- execution ---

func isSelected(it Item, opts ExecuteOptions) bool {
	return len(opts.SelectedItemIDs) == 0 || opts.SelectedItemIDs[it.ID]
}

// Execute runs the configured command without a shell. Dry-run resolves the
// exact argv and returns it without executing anything.
func (p *cmdPrimitive) Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error) {
	spec, err := cmdSpecFor(entry)
	if err != nil {
		return nil, err
	}
	plan, err := p.runPlan(spec)
	if err != nil {
		return nil, err
	}
	if !plan.perItem {
		for _, a := range plan.args {
			if strings.Contains(a, "{{") || strings.Contains(a, "}}") {
				return nil, fmt.Errorf("%w: argument %q uses a placeholder but per_item is false", ErrUnresolvedPlaceholder, a)
			}
		}
	}
	res := &ExecuteResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }

	if plan.workdir != "" {
		if guardErr := p.deps.Guard.Check(plan.workdir); guardErr != nil {
			diag := guardDiagnostic(entry, plan.workdir, guardErr)
			addDiag(diag)
			for _, it := range items {
				if !isSelected(it, opts) {
					res.Results = append(res.Results, skippedResult(it, ActionRun))
					continue
				}
				r := ItemResult{Item: it, Action: ActionRun, Error: guardErr.Error()}
				if isProtectedErr(guardErr) {
					r.Status = StatusBlocked
				} else {
					r.Status = StatusFailed
				}
				res.Results = append(res.Results, r)
			}
			return res, nil
		}
	}

	if plan.perItem {
		return p.executePerItem(ctx, entry, plan, items, opts, res, addDiag)
	}
	return p.executeBatch(ctx, entry, plan, items, opts, res, addDiag)
}

func (p *cmdPrimitive) executePerItem(ctx context.Context, entry registry.Entry, plan cmdRunPlan, items []Item, opts ExecuteOptions, res *ExecuteResult, addDiag func(Diagnostic)) (*ExecuteResult, error) {
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			// Completed runs are never discarded: return them with the
			// cancellation so callers can still audit what already happened.
			return res, err
		}
		if !isSelected(it, opts) {
			res.Results = append(res.Results, skippedResult(it, ActionRun))
			continue
		}
		args, subErr := substituteArgs(plan.args, it)
		if subErr != nil {
			addDiag(Diagnostic{Level: LevelWarn, Code: CodeUnsafeArgument, Message: subErr.Error(), Target: it.ID})
			res.Results = append(res.Results, ItemResult{
				Item:   it,
				Action: ActionRun,
				Status: StatusBlocked,
				Error:  subErr.Error(),
			})
			continue
		}
		if opts.DryRun {
			res.Results = append(res.Results, ItemResult{
				Item:   it,
				Action: ActionRun,
				Status: StatusDryRun,
				Output: formatCommandLine(plan.command, args),
			})
			continue
		}
		r := p.runOnce(ctx, entry, plan, args, it, addDiag)
		res.Results = append(res.Results, r)
		res.BytesReclaimed += r.BytesReclaimed
	}
	return res, nil
}

func (p *cmdPrimitive) executeBatch(ctx context.Context, entry registry.Entry, plan cmdRunPlan, items []Item, opts ExecuteOptions, res *ExecuteResult, addDiag func(Diagnostic)) (*ExecuteResult, error) {
	selected := false
	for _, it := range items {
		if isSelected(it, opts) {
			selected = true
			break
		}
	}
	if !selected {
		for _, it := range items {
			res.Results = append(res.Results, skippedResult(it, ActionRun))
		}
		return res, nil
	}
	if opts.DryRun {
		line := formatCommandLine(plan.command, plan.args)
		for _, it := range items {
			if !isSelected(it, opts) {
				res.Results = append(res.Results, skippedResult(it, ActionRun))
				continue
			}
			res.Results = append(res.Results, ItemResult{
				Item:   it,
				Action: ActionRun,
				Status: StatusDryRun,
				Output: line,
			})
		}
		return res, nil
	}

	tctx, cancel := withTimeout(ctx, plan.timeoutSeconds, 0)
	defer cancel()
	out, runErr := runWithXcrunFallback(tctx, p.deps.ExecRunner, Command{Name: plan.command, Args: plan.args, Dir: plan.workdir})
	status := StatusOK
	errMsg := ""
	output := combineOutput(out)
	if runErr != nil {
		status = StatusFailed
		switch {
		case ctx.Err() != nil:
			errMsg = ctx.Err().Error()
		case errors.Is(runErr, context.DeadlineExceeded) || errors.Is(tctx.Err(), context.DeadlineExceeded):
			errMsg = fmt.Sprintf("command timed out after %s", planTimeout(plan.timeoutSeconds))
			addDiag(Diagnostic{Level: LevelError, Code: CodeTimeout, Message: errMsg, Target: plan.command})
		case errors.Is(runErr, context.Canceled):
			errMsg = runErr.Error()
		default:
			errMsg = commandErrorDetail(runErr, out)
			addDiag(Diagnostic{Level: LevelError, Code: CodeCommandFailed, Message: errMsg, Target: plan.command})
		}
	}
	for _, it := range items {
		if !isSelected(it, opts) {
			res.Results = append(res.Results, skippedResult(it, ActionRun))
			continue
		}
		var reclaimed int64
		if status == StatusOK && entry.Kind == registry.KindCleanup && it.Bytes > 0 {
			reclaimed = it.Bytes
			res.BytesReclaimed += reclaimed
		}
		res.Results = append(res.Results, ItemResult{
			Item:           it,
			Action:         ActionRun,
			Status:         status,
			BytesReclaimed: reclaimed,
			Output:         output,
			Error:          errMsg,
		})
	}
	return res, nil
}

func planTimeout(seconds int) string {
	if seconds > 0 {
		return fmt.Sprintf("%d seconds", seconds)
	}
	return "deadline"
}

func (p *cmdPrimitive) runOnce(ctx context.Context, entry registry.Entry, plan cmdRunPlan, args []string, it Item, addDiag func(Diagnostic)) ItemResult {
	r := ItemResult{Item: it, Action: ActionRun}
	tctx, cancel := withTimeout(ctx, plan.timeoutSeconds, 0)
	defer cancel()
	out, runErr := runWithXcrunFallback(tctx, p.deps.ExecRunner, Command{Name: plan.command, Args: args, Dir: plan.workdir})
	r.Output = combineOutput(out)
	if runErr == nil {
		r.Status = StatusOK
		if entry.Kind == registry.KindCleanup && it.Bytes > 0 {
			r.BytesReclaimed = it.Bytes
		}
		return r
	}
	r.Status = StatusFailed
	switch {
	case ctx.Err() != nil:
		r.Error = ctx.Err().Error()
	case errors.Is(runErr, context.DeadlineExceeded) || errors.Is(tctx.Err(), context.DeadlineExceeded):
		r.Error = fmt.Sprintf("command timed out after %s", planTimeout(plan.timeoutSeconds))
		addDiag(Diagnostic{Level: LevelError, Code: CodeTimeout, Message: r.Error, Target: it.ID})
	case errors.Is(runErr, context.Canceled):
		r.Error = runErr.Error()
	default:
		r.Error = commandErrorDetail(runErr, out)
		addDiag(Diagnostic{Level: LevelError, Code: CodeCommandFailed, Message: r.Error, Target: it.ID})
	}
	return r
}

var placeholderRE = regexp.MustCompile(`^\{\{([A-Za-z0-9_]+)\}\}$`)

func substituteArgs(args []string, it Item) ([]string, error) {
	out := make([]string, len(args))
	for i, arg := range args {
		resolved, err := substituteArg(arg, it)
		if err != nil {
			return nil, fmt.Errorf("argument %d (%q): %w", i, arg, err)
		}
		out[i] = resolved
	}
	return out, nil
}

func substituteArg(arg string, it Item) (string, error) {
	if !strings.Contains(arg, "{{") && !strings.Contains(arg, "}}") {
		return arg, nil
	}
	m := placeholderRE.FindStringSubmatch(arg)
	if m == nil {
		return "", fmt.Errorf("%w: placeholder must fill the entire argument: %q", ErrUnresolvedPlaceholder, arg)
	}
	varName := m[1]
	value, found := itemVariable(it, varName)
	if !found {
		return "", fmt.Errorf("%w: %q", ErrUnresolvedPlaceholder, "{{"+varName+"}}")
	}
	if value == "" {
		return "", fmt.Errorf("%w: empty value for %q", ErrUnsafeArgument, "{{"+varName+"}}")
	}
	if err := validateSubstitutedValue(value); err != nil {
		return "", fmt.Errorf("%w: %q: %v", ErrUnsafeArgument, "{{"+varName+"}}", err)
	}
	return value, nil
}

func itemVariable(it Item, name string) (string, bool) {
	switch name {
	case "name":
		if v, ok := it.Metadata["name"]; ok && v != "" {
			return v, true
		}
		return it.Title, true
	case "title":
		return it.Title, true
	case "id":
		return it.ID, true
	case "target":
		return it.Target, true
	case "current_version":
		return it.CurrentVersion, true
	case "latest_version":
		return it.LatestVersion, true
	default:
		v, ok := it.Metadata[name]
		return v, ok
	}
}

func validateSubstitutedValue(v string) error {
	if v == "" {
		return errors.New("empty value")
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("value contains control character %q", r)
		}
	}
	if strings.HasPrefix(v, "-") || strings.HasPrefix(strings.TrimSpace(v), "-") {
		return errors.New("value must not start with '-'")
	}
	return nil
}

// tokenizeCommandLine splits a command line string into argv without invoking
// a shell. Single/double quotes and backslash escapes group tokens.
func tokenizeCommandLine(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		switch {
		case quote != 0:
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
		case r == '\\':
			escaped = true
			inToken = true
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case unicode.IsSpace(r):
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped {
		return nil, errors.New("dangling escape in command line")
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote in command line")
	}
	if inToken {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, errors.New("empty command line")
	}
	return args, nil
}
