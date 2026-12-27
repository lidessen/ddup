//go:build !darwin

package awake

import (
	"context"
	"fmt"
	"runtime"
)

type unsupportedBackend struct{}

func defaultBackend() Backend { return unsupportedBackend{} }

func (unsupportedBackend) Platform() string { return runtime.GOOS }
func (unsupportedBackend) Name() string     { return "unsupported" }
func (unsupportedBackend) Supported() bool  { return false }
func (unsupportedBackend) Diagnostic() string {
	return fmt.Sprintf("awake: keep-awake requires macOS (caffeinate); running on %s", runtime.GOOS)
}

func (b unsupportedBackend) Start(context.Context, Options) (Assertion, error) {
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedPlatform, b.Diagnostic())
}
