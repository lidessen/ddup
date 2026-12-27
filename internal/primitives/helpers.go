package primitives

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// defaultFSMaxDepth bounds recursive fs traversal when MaxDepth is unset.
const defaultFSMaxDepth = 3

// sortItems orders items deterministically by ID then Target.
func sortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].ID != items[j].ID {
			return items[i].ID < items[j].ID
		}
		return items[i].Target < items[j].Target
	})
}

// totalItemBytes sums item byte sizes.
func totalItemBytes(items []Item) int64 {
	var total int64
	for _, it := range items {
		if it.Bytes > 0 {
			total += it.Bytes
		}
	}
	return total
}

// combineOutput renders captured stdout/stderr into a single trimmed string.
func combineOutput(out ExecOutput) string {
	stdout := strings.TrimSpace(string(out.Stdout))
	stderr := strings.TrimSpace(string(out.Stderr))
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

// formatCommandLine renders an argv for human-readable dry-run output. Values
// containing whitespace or quotes are quoted for clarity; this is display only
// and never parsed by a shell.
func formatCommandLine(name string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteArg(name))
	for _, a := range args {
		parts = append(parts, quoteArg(a))
	}
	return strings.Join(parts, " ")
}

func quoteArg(arg string) string {
	if arg == "" {
		return `""`
	}
	if strings.ContainsAny(arg, " \t\n\r\"'\\") {
		return strconv.Quote(arg)
	}
	return arg
}

// runDirect invokes runner directly, falling back to the OS runner.
func runDirect(ctx context.Context, runner ExecRunner, cmd Command) (ExecOutput, error) {
	if runner == nil {
		runner = osExecRunner{}
	}
	return runner.Run(ctx, cmd)
}

// isTimeoutErr reports whether err is a deadline exceeded error.
func isTimeoutErr(err error) bool {
	return errors.Is(err, context.DeadlineExceeded)
}

// nowFunc returns the injected clock.
func nowFunc(deps Dependencies) time.Time {
	if deps.Now != nil {
		return deps.Now()
	}
	return time.Now()
}

// maxCollisionAttempts bounds unique trash name probing.
const maxCollisionAttempts = 100000

func collisionName(stem, ext string, n int) string {
	return fmt.Sprintf("%s %d%s", stem, n, ext)
}
