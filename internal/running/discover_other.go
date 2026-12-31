//go:build !darwin

package running

import (
	"context"
	"fmt"
	"runtime"
)

func discoverPlatform(_ context.Context, _ CommandRunner) (discoveryResult, error) {
	return discoveryResult{
		Supported:  false,
		Diagnostic: fmt.Sprintf("running-app discovery and termination require macOS; running on %s", runtime.GOOS),
		Apps:       []App{},
		Procs:      map[int]processInfo{},
	}, nil
}
