//go:build darwin

package running

import (
	"context"
	"fmt"
)

const (
	lsappinfoPath = "/usr/bin/lsappinfo"
	psPath        = "/bin/ps"
)

// discoverPlatform performs exactly one `lsappinfo list` and one
// `ps -axo pid=,ppid=,pcpu=,rss=,comm=` snapshot. It intentionally avoids
// lsappinfo's visibleProcessList (which omits Cmd+H hidden Foreground apps).
func discoverPlatform(ctx context.Context, runner CommandRunner) (discoveryResult, error) {
	if runner == nil {
		return discoveryResult{}, fmt.Errorf("running: command runner not configured")
	}
	lsOut, err := runner.Run(ctx, lsappinfoPath, "list")
	if err != nil {
		return discoveryResult{}, fmt.Errorf("running: list applications: %w", err)
	}
	psOut, err := runner.Run(ctx, psPath, "-axo", "pid=,ppid=,pcpu=,rss=,comm=")
	if err != nil {
		return discoveryResult{}, fmt.Errorf("running: snapshot processes: %w", err)
	}
	entries := parseLSAppInfoList(lsOut)
	procs := parsePS(psOut)
	return discoveryResult{
		Supported: true,
		Apps:      buildApps(entries, procs),
		Procs:     procs,
	}, nil
}
