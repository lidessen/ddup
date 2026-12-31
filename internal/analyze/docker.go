package analyze

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	dockerSystemDFTimeout = 3 * time.Second
	dockerSystemDFHint    = "docker system df"
)

// CommandRunner executes read-only helper commands. It is injectable so tests
// can drive optional probes deterministically without spawning processes.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// CommandRunnerFunc adapts a function to CommandRunner.
type CommandRunnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// Run implements CommandRunner.
func (f CommandRunnerFunc) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if f == nil {
		return nil, context.Canceled
	}
	return f(ctx, name, args...)
}

type osCommandRunner struct{}

func (osCommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// dockerDFSummary returns a read-only summary hint derived from
// `docker system df --format "{{json .}}"`. Any failure (docker not installed,
// daemon unavailable, timeout, or unparseable output) silently degrades to an
// empty hint so disk analysis is never blocked by optional container tooling.
func dockerDFSummary(ctx context.Context, runner CommandRunner) string {
	if ctx.Err() != nil {
		return ""
	}
	if runner == nil {
		runner = osCommandRunner{}
	}
	tctx, cancel := context.WithTimeout(ctx, dockerSystemDFTimeout)
	defer cancel()

	out, err := runner.Run(tctx, "docker", "system", "df", "--format", "{{json .}}")
	if err != nil || tctx.Err() != nil {
		return ""
	}
	rows := parseDockerDFRows(out)
	if len(rows) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		if part := formatDockerDFRow(row); part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return dockerSystemDFHint + ": " + strings.Join(parts, "; ")
}

func parseDockerDFRows(data []byte) []map[string]any {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err == nil {
		var extra any
		if err := dec.Decode(&extra); err == io.EOF {
			return dockerDFRecordMaps(root)
		}
	}
	var rows []map[string]any
	for _, rawLine := range strings.Split(string(trimmed), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lazyDec := json.NewDecoder(strings.NewReader(line))
		lazyDec.UseNumber()
		var rec map[string]any
		if err := lazyDec.Decode(&rec); err != nil {
			return nil
		}
		rows = append(rows, rec)
	}
	return rows
}

func dockerDFRecordMaps(root any) []map[string]any {
	switch v := root.(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		rows := make([]map[string]any, 0, len(v))
		for _, elem := range v {
			if m, ok := elem.(map[string]any); ok {
				rows = append(rows, m)
			}
		}
		return rows
	default:
		return nil
	}
}

func dockerDFField(m map[string]any, name string) string {
	for k, v := range m {
		if !strings.EqualFold(k, name) {
			continue
		}
		switch tv := v.(type) {
		case string:
			return strings.TrimSpace(tv)
		case json.Number:
			return tv.String()
		case float64:
			return strconv.FormatFloat(tv, 'f', -1, 64)
		case bool:
			if tv {
				return "true"
			}
			return "false"
		default:
			return ""
		}
	}
	return ""
}

func formatDockerDFRow(m map[string]any) string {
	typ := dockerDFField(m, "Type")
	if typ == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(typ)
	total := dockerDFField(m, "TotalCount")
	active := dockerDFField(m, "Active")
	switch {
	case total != "" && active != "":
		b.WriteString(" (" + total + " total, " + active + " active)")
	case total != "":
		b.WriteString(" (" + total + " total)")
	case active != "":
		b.WriteString(" (" + active + " active)")
	}
	if size := dockerDFField(m, "Size"); size != "" {
		b.WriteString(" " + size)
	}
	if reclaim := dockerDFField(m, "Reclaimable"); reclaim != "" {
		b.WriteString(", reclaimable " + reclaim)
	}
	return b.String()
}
