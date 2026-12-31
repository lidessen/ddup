// Command ddup is the DDUP v2 CLI entrypoint.
package main

import (
	"context"
	"os"

	"github.com/lidessen/ddup/internal/cli"
	"github.com/lidessen/ddup/internal/tui"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "2.0.0-dev"

func main() {
	opts := cli.Options{
		Version:   version,
		TUIRunner: runTUI,
	}
	if err := cli.Execute(context.Background(), opts); err != nil {
		os.Exit(1)
	}
}

// runTUI adapts the shared-core dependency bundle handed over by internal/cli
// into the TUI's own options. It keeps internal/tui independent of the CLI
// package and preserves nil collaborators so the TUI can degrade explicitly.
func runTUI(ctx context.Context, deps cli.TUIDeps) error {
	return tui.Run(ctx, tuiOptionsFromDeps(deps))
}

func tuiOptionsFromDeps(deps cli.TUIDeps) tui.Options {
	opts := tui.Options{
		Config:       deps.Config,
		ConfigPath:   deps.ConfigPath,
		ConfigExists: deps.ConfigExists,
		Entries:      deps.Entries,
		StorePath:    deps.StorePath,
		HomeDir:      deps.HomeDir,
		TrashDir:     deps.TrashDir,
		Version:      deps.Version,
		Now:          deps.Now,
	}
	if deps.Engine != nil {
		opts.Engine = deps.Engine
	}
	if deps.Store != nil {
		opts.Store = deps.Store
	}
	if deps.Monitor != nil {
		opts.Monitor = deps.Monitor
	}
	if deps.Awake != nil {
		opts.Awake = deps.Awake
	}
	if deps.Running != nil {
		opts.Running = deps.Running
	}
	return opts
}
