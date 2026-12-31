//go:build !darwin

package running

import (
	"context"
	"fmt"
	"runtime"
	"time"
)

type unsupportedTerminator struct{}

func defaultTerminator() Terminator { return unsupportedTerminator{} }

func (unsupportedTerminator) Terminate(_ context.Context, targets []TerminateTarget, _ bool, _ time.Duration) []TerminateResult {
	results := make([]TerminateResult, len(targets))
	for i, target := range targets {
		results[i] = TerminateResult{
			PID:     target.PID,
			LockKey: target.LockKey,
			Status:  TerminateFailed,
			Detail:  fmt.Sprintf("running-app termination requires macOS; running on %s", runtime.GOOS),
		}
	}
	return results
}
