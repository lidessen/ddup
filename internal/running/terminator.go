package running

import (
	"context"
	"time"
)

// Terminator terminates a set of already-verified targets. force=false is the
// graceful AppKit path (shared bounded wait, no automatic SIGKILL escalation);
// force=true skips AppKit and uses SIGKILL plus a short kqueue wait.
type Terminator interface {
	Terminate(ctx context.Context, targets []TerminateTarget, force bool, timeout time.Duration) []TerminateResult
}
