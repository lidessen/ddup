// Command ddup-app is the DDUP macOS desktop application host (M4): a thin
// MyGo shell around the shared Go core (engine, registry, config, store,
// monitor, awake, safety, primitives).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/egoist/mygo"
)

// generateBindOnce binds a reflect-only Bridge service for --generate-ts once
// per process: MyGo allows a service name to be bound only once.
var generateBindOnce sync.Once

// allowedViews is the closed set of main-window views accepted by --open-view.
var allowedViews = map[string]struct{}{
	"overview": {},
	"cleanup":  {},
	"upgrades": {},
	"registry": {},
	"history":  {},
	"settings": {},
	"popover":  {},
}

// parseOpenView validates --open-view and returns the initial window URL.
func parseOpenView(raw string) (string, error) {
	view := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if view == "" {
		return "/", nil
	}
	if _, ok := allowedViews[view]; !ok {
		return "", fmt.Errorf("ddup-app: unknown view %q (want overview, cleanup, upgrades, registry, history, settings, or popover)", raw)
	}
	return "/#" + view, nil
}

// run parses flags and either writes TypeScript bindings (--generate-ts,
// before any GUI or core state starts) or launches the desktop app.
func run(args []string) error {
	flags := flag.NewFlagSet("ddup-app", flag.ContinueOnError)
	generateTS := flags.String("generate-ts", "", "write the TypeScript bridge bindings to this path and exit")
	openView := flags.String("open-view", "", "open a view: overview, cleanup, upgrades, registry, history, settings, or popover")
	configPath := flags.String("config", "", "path to a single DDUP config.yaml/config.yml/config.toml file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("ddup-app: unexpected arguments: %v", flags.Args())
	}

	if *generateTS != "" {
		// TypeScript generation only reflects on the Bridge type; it does not
		// open the store, create windows, or start the event loop.
		generateBindOnce.Do(func() { mygo.Bind(&Bridge{}) })
		return mygo.WriteTypeScript(*generateTS)
	}

	url, err := parseOpenView(*openView)
	if err != nil {
		return err
	}
	sub, err := fs.Sub(frontend, "dist")
	if err != nil {
		return fmt.Errorf("ddup-app: embed frontend: %w", err)
	}
	bridge, err := NewBridge(BridgeOptions{ConfigPath: *configPath})
	if err != nil {
		return err
	}
	defer func() { _ = bridge.close() }()
	mygo.Bind(bridge)
	mygo.SetFrontend(sub)
	mygo.App.SetName(appName)
	mygo.App.SetVersion(appVersion)

	host := &desktopHost{bridge: bridge}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		select {
		case <-signals:
			mygo.RunOnMain(host.quit)
		case <-bridge.ctx.Done():
		}
	}()

	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mainWindowOptions(url))
		host.setup(w)
	})
	if err := mygo.App.Run(); err != nil {
		return fmt.Errorf("ddup-app: run: %w", err)
	}
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		log.Fatal(err)
	}
}
