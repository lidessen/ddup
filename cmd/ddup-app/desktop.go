package main

import (
	"context"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/lidessen/ddup/internal/awake"
)

const (
	appName                  = "DDUP"
	trayID                   = "ddup.status"
	trayToolTip              = "DDUP — System Health & Maintenance"
	defaultTelemetryInterval = 2 * time.Second
)

// appVersion mirrors version in cmd/ddup-app/mygo.json and is overridden at
// build time via -ldflags "-X main.appVersion=...".
var appVersion = "0.2.0"

// desktopOptions is the testable seam for the desktop host. Zero-ish values
// default to the real MyGo application; tests inject enableTray, quitApp,
// telemetry sampling/emission, and logging so _test runs headless.
type desktopOptions struct {
	enableTray        bool
	quitApp           func()
	telemetryInterval time.Duration
	sampleTelemetry   func(context.Context) (TelemetryEventDTO, error)
	emitTelemetry     func(*mygo.Window, TelemetryEventDTO) error
	logf              func(format string, args ...any)
}

func defaultDesktopOptions() desktopOptions {
	return desktopOptions{
		enableTray:        runtime.GOOS == "darwin",
		quitApp:           mygo.App.Quit,
		telemetryInterval: defaultTelemetryInterval,
	}
}

// mainWindowOptions configures the primary DDUP window.
func mainWindowOptions(url string) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:                appName,
		URL:                  url,
		Width:                1240,
		Height:               800,
		MinWidth:             900,
		MinHeight:            580,
		TitleBarStyle:        mygo.TitleBarHidden,
		TitleBarHeight:       42,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 15},
	}
}

// popoverOptions configures the compact menu bar popover.
func popoverOptions(tray *mygo.Tray) mygo.FlyoutOptions {
	return mygo.FlyoutOptions{
		Tray:      tray,
		Placement: mygo.PlacementBottom,
		Gap:       4,
		Width:     376,
		Height:    620,
		Focusable: true,
		Shadow:    true,
		Popover:   true,
		URL:       "/#popover",
	}
}

func awakeMenuLabel(active bool) string {
	if active {
		return "Stop Keep Awake"
	}
	return "Start Keep Awake"
}

// desktopHost owns the native window, tray icon, popover, quit lifecycle,
// and telemetry pump around a Bridge.
type desktopHost struct {
	bridge *Bridge

	mu              sync.Mutex
	quitting        bool
	mainWindow      *mygo.Window
	popover         *mygo.Window
	mainVisible     atomic.Bool
	popoverVisible  atomic.Bool
	tray            *mygo.Tray
	trayMenu        *mygo.Menu
	toggleAwakeItem *mygo.MenuItem
	quitApp         func()
	logf            func(format string, args ...any)

	telemetryInterval time.Duration
	sampleTelemetry   func(context.Context) (TelemetryEventDTO, error)
	emitTelemetry     func(*mygo.Window, TelemetryEventDTO) error

	pumpMu     sync.Mutex
	pumpCancel context.CancelFunc
	pumpDone   chan struct{}

	quitOnce sync.Once
}

func (h *desktopHost) isQuitting() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.quitting
}

func (h *desktopHost) mainWindowRef() *mygo.Window {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mainWindow
}

func (h *desktopHost) popoverRef() *mygo.Window {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.popover
}

func (h *desktopHost) trayRefs() (*mygo.Tray, *mygo.Menu) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tray, h.trayMenu
}

// setMainVisible records the main window's show/hide state from lifecycle
// callbacks running on the UI thread. Background work reads the atomic flag
// instead of querying the native window, which would block on the UI thread.
func (h *desktopHost) setMainVisible(w *mygo.Window, visible bool) {
	if w == nil {
		return
	}
	h.mu.Lock()
	if h.mainWindow == w {
		h.mainVisible.Store(visible)
	}
	h.mu.Unlock()
}

// setPopoverVisible records the popover's show/hide state for the same reason.
func (h *desktopHost) setPopoverVisible(w *mygo.Window, visible bool) {
	if w == nil {
		return
	}
	h.mu.Lock()
	if h.popover == w {
		h.popoverVisible.Store(visible)
	}
	h.mu.Unlock()
}

func (h *desktopHost) logfMessage(format string, args ...any) {
	h.mu.Lock()
	logf := h.logf
	h.mu.Unlock()
	if logf == nil {
		logf = log.Printf
	}
	logf(format, args...)
}

func (h *desktopHost) setup(w *mygo.Window) {
	_ = h.setupWithOptions(w, defaultDesktopOptions())
}

// setupWithOptions wires window, tray, popover, quit, activate, and
// telemetry behavior. It returns a cleanup function that unregisters the
// listeners, stops the telemetry pump, and destroys the tray.
func (h *desktopHost) setupWithOptions(w *mygo.Window, opts desktopOptions) func() {
	quitApp := opts.quitApp
	if quitApp == nil {
		quitApp = mygo.App.Quit
	}
	logf := opts.logf
	if logf == nil {
		logf = log.Printf
	}
	sample := opts.sampleTelemetry
	if sample == nil && h.bridge != nil {
		sample = h.bridge.sampleTelemetry
	}

	h.mu.Lock()
	h.mainWindow = w
	h.quitApp = quitApp
	h.logf = logf
	h.telemetryInterval = opts.telemetryInterval
	h.sampleTelemetry = sample
	h.emitTelemetry = opts.emitTelemetry
	if h.emitTelemetry == nil {
		h.emitTelemetry = func(win *mygo.Window, payload TelemetryEventDTO) error {
			return telemetryEvent.Emit(win, payload)
		}
	}
	h.mu.Unlock()

	if h.bridge != nil {
		h.bridge.setOpenMainWindow(func(view string) error {
			h.openMainWindow(view)
			return nil
		})
		h.bridge.setAwakeListener(func(st awake.Status) {
			h.updateAwakeMenu(st)
		})
	}

	var offs []func()
	offs = append(offs, w.OnClose(func(e *mygo.CloseEvent) { h.handleWindowClose(e, w) }))
	offs = append(offs, w.OnShow(func() { h.setMainVisible(w, true) }))
	offs = append(offs, w.OnHide(func() { h.setMainVisible(w, false) }))
	offs = append(offs, w.OnClosed(func() { h.setMainVisible(w, false) }))
	offs = append(offs, mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) { h.handleBeforeQuit(e, w) }))
	offs = append(offs, mygo.App.OnWillQuit(func(*mygo.QuitEvent) { h.handleWillQuit() }))
	offs = append(offs, mygo.App.OnWindowAllClosed(func() {}))
	offs = append(offs, mygo.App.OnActivate(func(visible bool) { h.handleActivate(visible, w) }))

	// NewWindow may already have shown the window before these listeners were
	// installed; seed the visibility flag from the UI thread once at setup.
	visible := !w.IsDestroyed() && w.IsVisible()
	h.mu.Lock()
	h.mainVisible.Store(visible)
	h.mu.Unlock()

	if opts.enableTray {
		if err := h.setupTray(); err != nil {
			logf("ddup-app: menu bar tray: %v", err)
		}
	} else {
		// macOS uses the app bundle's .icns for the Dock; other platforms
		// use the embedded icon.
		_ = w.SetIcon(iconPNG)
	}

	h.startTelemetryPump()

	cleanup := func() {
		h.stopTelemetryPump()
		for _, off := range offs {
			if off != nil {
				off()
			}
		}
		h.handleWillQuit()
		if h.bridge != nil {
			h.bridge.setOpenMainWindow(nil)
			h.bridge.setAwakeListener(nil)
		}
	}
	return cleanup
}

func (h *desktopHost) setupTray() error {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             trayID,
		Icon:           trayPNG,
		IconIsTemplate: true,
		ToolTip:        trayToolTip,
	})
	if err != nil {
		return err
	}
	toggle := &mygo.MenuItem{
		ID:    "ddup.keep-awake",
		Label: awakeMenuLabel(false),
		Click: func(*mygo.MenuItem, *mygo.Window) { h.toggleAwakeFromMenu() },
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{
			ID:    "ddup.open",
			Label: "Open DDUP",
			Click: func(*mygo.MenuItem, *mygo.Window) { h.openMainFromMenu() },
		},
		toggle,
		mygo.Separator(),
		{
			ID:    "ddup.quit",
			Label: "Quit DDUP",
			Click: func(*mygo.MenuItem, *mygo.Window) { h.quit() },
		},
	})

	h.mu.Lock()
	h.tray = tray
	h.trayMenu = menu
	h.toggleAwakeItem = toggle
	h.mu.Unlock()

	h.refreshTrayMenu()
	tray.OnMenuWillOpen(func() { h.refreshTrayMenu() })

	if runtime.GOOS == "linux" {
		// Linux panels only show menus and do not report clicks.
		tray.SetMenu(menu)
		return nil
	}
	tray.OnClick(func() { h.togglePopover() })
	tray.OnRightClick(func() {
		h.refreshTrayMenu()
		t, m := h.trayRefs()
		if t == nil || m == nil {
			return
		}
		// A menu for this popup only, so primary clicks keep toggling the
		// compact popover.
		t.SetMenu(m)
		defer t.SetMenu(nil)
		t.PopUpMenu()
	})
	return nil
}

func (h *desktopHost) refreshTrayMenu() {
	h.mu.Lock()
	item := h.toggleAwakeItem
	h.mu.Unlock()
	if item == nil {
		return
	}
	active := false
	if h.bridge != nil {
		if st, err := h.bridge.GetAwakeStatus(); err == nil {
			active = st.Active
		}
	}
	item.SetLabel(awakeMenuLabel(active))
}

func (h *desktopHost) updateAwakeMenu(st awake.Status) {
	h.mu.Lock()
	item := h.toggleAwakeItem
	h.mu.Unlock()
	if item != nil {
		item.SetLabel(awakeMenuLabel(st.Active))
	}
}

func (h *desktopHost) openMainFromMenu() {
	if h.bridge != nil {
		if err := h.bridge.OpenMainWindow("overview"); err != nil {
			h.logfMessage("ddup-app: open main window: %v", err)
		}
		return
	}
	h.showMainWindow(h.mainWindowRef())
}

func (h *desktopHost) toggleAwakeFromMenu() {
	if h.bridge == nil {
		return
	}
	if _, err := h.bridge.ToggleAwake(ToggleAwakeRequestDTO{}); err != nil {
		h.logfMessage("ddup-app: keep awake: %v", err)
	}
}

// togglePopover opens the compact popover next to the tray icon, or closes
// it when it is already showing.
func (h *desktopHost) togglePopover() {
	h.mu.Lock()
	current := h.popover
	visible := h.popoverVisible.Load()
	tray := h.tray
	h.mu.Unlock()
	if current != nil && !current.IsDestroyed() && visible {
		current.Close()
		return
	}
	if tray == nil {
		return
	}
	popover := mygo.NewFlyout(popoverOptions(tray))
	popover.OnShow(func() { h.setPopoverVisible(popover, true) })
	popover.OnHide(func() { h.setPopoverVisible(popover, false) })
	popover.OnClosed(func() {
		h.mu.Lock()
		if h.popover == popover {
			h.popover = nil
			h.popoverVisible.Store(false)
		}
		h.mu.Unlock()
	})
	h.mu.Lock()
	h.popover = popover
	h.popoverVisible.Store(true)
	h.mu.Unlock()
}

func (h *desktopHost) closePopover() {
	h.mu.Lock()
	p := h.popover
	visible := h.popoverVisible.Load()
	h.mu.Unlock()
	if p != nil && !p.IsDestroyed() && visible {
		p.Close()
	}
}

func (h *desktopHost) openMainWindow(view string) {
	h.closePopover()
	h.showMainWindow(h.mainWindowRef())
}

func (h *desktopHost) showMainWindow(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	mygo.App.Dock.Show()
	if w.IsMinimized() {
		w.Restore()
	}
	w.Show()
	h.setMainVisible(w, true)
}

// handleWindowClose closes to the tray: the window hides instead of closing
// unless the app is actually quitting.
func (h *desktopHost) handleWindowClose(e *mygo.CloseEvent, w *mygo.Window) {
	if e == nil || w == nil {
		return
	}
	if !e.Quitting && !h.isQuitting() {
		e.PreventDefault()
		w.Hide()
		h.setMainVisible(w, false)
	}
}

// handleBeforeQuit runs for Cmd+Q and other system quits. It marks the host
// as quitting and releases core resources synchronously (Keep Awake and the
// SQLite store) so the quit proceeds cleanly.
func (h *desktopHost) handleBeforeQuit(e *mygo.QuitEvent, w *mygo.Window) {
	h.beginQuit()
}

func (h *desktopHost) handleActivate(visible bool, w *mygo.Window) {
	if !visible {
		h.showMainWindow(w)
	}
}

func (h *desktopHost) beginQuit() {
	h.mu.Lock()
	already := h.quitting
	h.quitting = true
	h.mu.Unlock()
	if already {
		return
	}
	h.stopTelemetryPump()
	if h.bridge != nil {
		if err := h.bridge.close(); err != nil {
			h.logfMessage("ddup-app: shutdown: %v", err)
		}
	}
}

func (h *desktopHost) quit() {
	h.quitOnce.Do(func() {
		h.beginQuit()
		h.mu.Lock()
		quitApp := h.quitApp
		h.mu.Unlock()
		if quitApp == nil {
			quitApp = mygo.App.Quit
		}
		quitApp()
	})
}

// handleWillQuit stops background work and destroys the tray on the way out.
func (h *desktopHost) handleWillQuit() {
	h.stopTelemetryPump()
	h.mu.Lock()
	tray := h.tray
	h.tray = nil
	h.trayMenu = nil
	h.toggleAwakeItem = nil
	popover := h.popover
	h.popover = nil
	h.mainVisible.Store(false)
	h.popoverVisible.Store(false)
	h.mu.Unlock()
	if popover != nil && !popover.IsDestroyed() {
		popover.Destroy()
	}
	if tray != nil {
		tray.Destroy()
	}
}

// --- telemetry pump --------------------------------------------------------

func (h *desktopHost) startTelemetryPump() {
	h.mu.Lock()
	interval := h.telemetryInterval
	sample := h.sampleTelemetry
	h.mu.Unlock()
	if interval <= 0 || sample == nil {
		return
	}
	h.pumpMu.Lock()
	if h.pumpCancel != nil {
		h.pumpMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.pumpCancel = cancel
	h.pumpDone = done
	h.pumpMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.pumpTelemetryOnce(ctx)
			}
		}
	}()
}

func (h *desktopHost) stopTelemetryPump() {
	h.pumpMu.Lock()
	cancel := h.pumpCancel
	done := h.pumpDone
	h.pumpCancel = nil
	h.pumpDone = nil
	h.pumpMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// pumpTelemetryOnce samples telemetry and emits it to visible windows only.
// When every window is hidden it samples nothing, so idle CPU stays quiet.
// It never queries native window visibility or otherwise waits on the UI
// thread, so quitting from the UI thread cannot deadlock against a tick.
func (h *desktopHost) pumpTelemetryOnce(ctx context.Context) {
	if h.isQuitting() || ctx.Err() != nil {
		return
	}
	windows := h.visibleWindows()
	if len(windows) == 0 {
		return
	}
	h.mu.Lock()
	sample := h.sampleTelemetry
	emit := h.emitTelemetry
	h.mu.Unlock()
	if sample == nil || emit == nil {
		return
	}
	payload, err := sample(ctx)
	if err != nil || h.isQuitting() || ctx.Err() != nil {
		return
	}
	for _, w := range windows {
		if h.isQuitting() || ctx.Err() != nil {
			return
		}
		if w.IsDestroyed() {
			continue
		}
		_ = emit(w, payload)
	}
}

func (h *desktopHost) visibleWindows() []*mygo.Window {
	h.mu.Lock()
	mainW := h.mainWindow
	popover := h.popover
	mainVisible := h.mainVisible.Load()
	popoverVisible := h.popoverVisible.Load()
	h.mu.Unlock()
	windows := make([]*mygo.Window, 0, 2)
	if mainVisible && mainW != nil && !mainW.IsDestroyed() {
		windows = append(windows, mainW)
	}
	if popoverVisible && popover != nil && !popover.IsDestroyed() {
		windows = append(windows, popover)
	}
	return windows
}
