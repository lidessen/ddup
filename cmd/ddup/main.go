// Command ddup is the DDUP v2 CLI entrypoint.
package main

import (
	"context"
	"os"

	"github.com/lidessen/ddup/internal/cli"
)

const version = "2.0.0-dev"

func main() {
	// Stage 2 plugs the Bubble Tea TUI into cli.Options.TUIRunner; leaving it
	// nil in Stage 1 makes interactive TUI launches fail with a clear
	// ErrTUINotImplemented error.
	opts := cli.Options{
		Version: version,
	}
	if err := cli.Execute(context.Background(), opts); err != nil {
		os.Exit(1)
	}
}
