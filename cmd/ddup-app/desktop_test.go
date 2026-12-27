package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"

	"github.com/lidessen/ddup/internal/monitor"
)

func findMenuItem(menu *mygo.Menu, label string) *mygo.MenuItem {
	if menu == nil {
		return nil
	}
	for _, item := range menu.Items() {
		if item.Label == label {
			return item
		}
	}
	return nil
}

func setupTestDesktop(t *testing.T, bridge *Bridge, opts desktopOptions) (*desktopHost, *mygo.Window, func()) {
	t.Helper()
	apptest.Reset()
	w := mygo.NewWindow(mainWindowOptions("/#overview"))
	h := &desktopHost{bridge: bridge}
	cleanup := h.setupWithOptions(w, opts)
	t.Cleanup(func() {
		if p := h.popoverRef(); p != nil && !p.IsDestroyed() {
			p.Destroy()
		}
		if !w.IsDestroyed() {
			w.Destroy()
		}
	})
	t.Cleanup(cleanup)
	return h, w, cleanup
}

func TestDesktopMainWindowOptionsAndSetup(t *testing.T) {
	opts := mainWindowOptions("/#cleanup")
	if opts.Title != "DDUP" || opts.URL != "/#cleanup" {
		t.Fatalf("title/url = %q %q", opts.Title, opts.URL)
	}
	if opts.Width != 1240 || opts.Height != 800 || opts.MinWidth != 900 || opts.MinHeight != 580 {
		t.Fatalf("size = %dx%d min %dx%d", opts.Width, opts.Height, opts.MinWidth, opts.MinHeight)
	}
	if opts.TitleBarStyle != mygo.TitleBarHidden || opts.TitleBarHeight != 42 {
		t.Fatalf("title bar = %q height %d", opts.TitleBarStyle, opts.TitleBarHeight)
	}
	if opts.TrafficLightPosition == nil || opts.TrafficLightPosition.X != 14 || opts.TrafficLightPosition.Y != 15 {
		t.Fatalf("traffic lights = %+v", opts.TrafficLightPosition)
	}

	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{Emit: rec.emit})
	var quits atomic.Int32
	h, w, _ := setupTestDesktop(t, b, desktopOptions{
		enableTray:        false,
		quitApp:           func() { quits.Add(1) },
		telemetryInterval: 0,
	})
	if got := apptest.Windows(); len(got) < 1 || got[len(got)-1] != w {
		t.Fatalf("window not created: %v", got)
	}
	if w.Title() != "DDUP" {
		t.Fatalf("window title = %q", w.Title())
	}
	if h.mainWindowRef() != w {
		t.Fatal("host did not track main window")
	}
	if tray, menu := h.trayRefs(); tray != nil || menu != nil {
		t.Fatal("tray created with enableTray=false")
	}
	if !w.IsVisible() {
		t.Fatal("main window should start visible")
	}

	// Bridge.OpenMainWindow emits ddup:navigate through the host hook.
	if err := b.OpenMainWindow("history"); err != nil {
		t.Fatalf("OpenMainWindow: %v", err)
	}
	navigations := rec.payloads(EventNavigate)
	if len(navigations) != 1 || navigations[0] != "history" {
		t.Fatalf("navigate events = %v", navigations)
	}
	if err := b.OpenMainWindow(""); err != nil {
		t.Fatalf("OpenMainWindow default: %v", err)
	}
	navigations = rec.payloads(EventNavigate)
	if len(navigations) != 2 || navigations[1] != "overview" {
		t.Fatalf("navigate events = %v", navigations)
	}

	// Closing the window while not quitting hides it (close-to-tray behavior).
	w.Close()
	if quits.Load() != 0 || w.IsDestroyed() || w.IsVisible() {
		t.Fatalf("close-to-hide: quits=%d destroyed=%v visible=%v", quits.Load(), w.IsDestroyed(), w.IsVisible())
	}
	if err := b.OpenMainWindow("overview"); err != nil {
		t.Fatalf("OpenMainWindow show: %v", err)
	}
	if !w.IsVisible() {
		t.Fatal("OpenMainWindow did not show hidden main window")
	}
}

func TestParseOpenView(t *testing.T) {
	cases := map[string]string{
		"":           "/",
		"overview":   "/#overview",
		"#cleanup":   "/#cleanup",
		" upgrades ": "/#upgrades",
		"registry":   "/#registry",
		"history":    "/#history",
		"settings":   "/#settings",
		"popover":    "/#popover",
	}
	for in, want := range cases {
		got, err := parseOpenView(in)
		if err != nil || got != want {
			t.Errorf("parseOpenView(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := parseOpenView("unknown"); err == nil {
		t.Fatal("parseOpenView accepted unknown view")
	}
}

func TestDesktopTrayMenuPopoverAndAwakeToggle(t *testing.T) {
	backend := newFakeAwakeBackend()
	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{AwakeBackend: backend, Emit: rec.emit})
	var quits atomic.Int32
	h, w, _ := setupTestDesktop(t, b, desktopOptions{
		enableTray:        true,
		quitApp:           func() { quits.Add(1) },
		telemetryInterval: 0,
		logf:              func(string, ...any) {},
	})

	tray, menu := h.trayRefs()
	if tray == nil || menu == nil {
		t.Fatal("expected tray and tray menu")
	}
	items := menu.Items()
	if len(items) != 4 {
		t.Fatalf("tray menu items = %d, want 4", len(items))
	}
	openItem := findMenuItem(menu, "Open DDUP")
	awakeItem := findMenuItem(menu, "Start Keep Awake")
	quitItem := findMenuItem(menu, "Quit DDUP")
	if openItem == nil || openItem.Click == nil || awakeItem == nil || awakeItem.Click == nil ||
		quitItem == nil || quitItem.Click == nil {
		t.Fatalf("tray menu items = %+v", items)
	}
	if items[2].Type != mygo.MenuItemSeparator {
		t.Fatalf("third item is not a separator: %+v", items[2])
	}

	// Toggling Keep Awake from the menu updates the status and label.
	awakeItem.Click(awakeItem, nil)
	status, err := b.GetAwakeStatus()
	if err != nil || !status.Active {
		t.Fatalf("awake after menu toggle = %+v err=%v", status, err)
	}
	if backend.startCount() != 1 {
		t.Fatalf("backend starts = %d", backend.startCount())
	}
	if findMenuItem(menu, "Stop Keep Awake") == nil {
		t.Fatalf("menu label did not update: %+v", menu.Items())
	}
	awakeItem.Click(awakeItem, nil)
	status, err = b.GetAwakeStatus()
	if err != nil || status.Active {
		t.Fatalf("awake after second menu toggle = %+v err=%v", status, err)
	}
	if findMenuItem(menu, "Start Keep Awake") == nil {
		t.Fatalf("menu label did not revert: %+v", menu.Items())
	}

	// refreshTrayMenu reconciles a stale label with the live status.
	if _, err := b.SetAwake(SetAwakeRequestDTO{Active: true}); err != nil {
		t.Fatalf("SetAwake: %v", err)
	}
	awakeItem.SetLabel("stale")
	h.refreshTrayMenu()
	if awakeItem.Label != "Stop Keep Awake" {
		t.Fatalf("refreshTrayMenu label = %q", awakeItem.Label)
	}
	if _, err := b.SetAwake(SetAwakeRequestDTO{Active: false}); err != nil {
		t.Fatalf("SetAwake stop: %v", err)
	}

	// Open DDUP shows the hidden main window and navigates to overview.
	w.Hide()
	rec.reset()
	openItem.Click(openItem, nil)
	if !w.IsVisible() {
		t.Fatal("Open DDUP did not show main window")
	}
	nav := rec.payloads(EventNavigate)
	if len(nav) != 1 || nav[0] != "overview" {
		t.Fatalf("navigate events = %v", nav)
	}

	// Popover options match the compact spec.
	popOpts := popoverOptions(tray)
	if popOpts.Tray != tray || popOpts.Placement != mygo.PlacementBottom || popOpts.Gap != 4 ||
		popOpts.Width != 376 || popOpts.Height != 620 || !popOpts.Focusable || !popOpts.Shadow ||
		!popOpts.Popover || popOpts.URL != "/#popover" {
		t.Fatalf("popover options = %+v", popOpts)
	}

	// First left-click opens the popover, second closes it.
	h.togglePopover()
	popover := h.popoverRef()
	if popover == nil || !popover.IsFlyout() || !popover.IsVisible() {
		t.Fatalf("popover = %+v", popover)
	}
	h.togglePopover()
	if h.popoverRef() != nil || !popover.IsDestroyed() {
		t.Fatalf("popover did not close: ref=%v destroyed=%v", h.popoverRef(), popover.IsDestroyed())
	}

	// Opening the main window from the popover closes it and shows main.
	h.togglePopover()
	popover2 := h.popoverRef()
	if popover2 == nil || !popover2.IsVisible() {
		t.Fatal("popover did not reopen")
	}
	w.Hide()
	rec.reset()
	if err := b.OpenMainWindow("settings"); err != nil {
		t.Fatalf("OpenMainWindow: %v", err)
	}
	if !w.IsVisible() {
		t.Fatal("OpenMainWindow did not show main window")
	}
	if h.popoverRef() != nil || !popover2.IsDestroyed() {
		t.Fatal("OpenMainWindow did not close the popover")
	}
	nav = rec.payloads(EventNavigate)
	if len(nav) != 1 || nav[0] != "settings" {
		t.Fatalf("navigate events = %v", nav)
	}

	// App activation shows a hidden main window and restores a minimized one.
	w.Minimize()
	h.handleActivate(false, w)
	if w.IsMinimized() || !w.IsVisible() {
		t.Fatal("activate did not restore minimized window")
	}
	w.Hide()
	h.handleActivate(true, w)
	if w.IsVisible() {
		t.Fatal("activate(true) should not show a hidden window")
	}
	h.handleActivate(false, w)
	if !w.IsVisible() {
		t.Fatal("activate(false) did not show hidden window")
	}
	if quits.Load() != 0 {
		t.Fatalf("quits = %d before quit", quits.Load())
	}
}

func TestDesktopQuitAndCmdQCleanup(t *testing.T) {
	t.Run("quit menu item releases resources once", func(t *testing.T) {
		backend := newFakeAwakeBackend()
		b := newTestBridge(t, BridgeOptions{AwakeBackend: backend})
		if _, err := b.SetAwake(SetAwakeRequestDTO{Active: true}); err != nil {
			t.Fatalf("SetAwake: %v", err)
		}
		assertion := backend.lastAssertion()
		var quits atomic.Int32
		h, w, _ := setupTestDesktop(t, b, desktopOptions{
			enableTray:        true,
			quitApp:           func() { quits.Add(1) },
			telemetryInterval: 0,
			logf:              func(string, ...any) {},
		})
		_, menu := h.trayRefs()
		quitItem := findMenuItem(menu, "Quit DDUP")
		if quitItem == nil || quitItem.Click == nil {
			t.Fatal("missing Quit DDUP menu item")
		}
		quitItem.Click(quitItem, nil)
		if !h.isQuitting() {
			t.Fatal("quitting flag not set")
		}
		if quits.Load() != 1 {
			t.Fatalf("quit callback calls = %d, want 1", quits.Load())
		}
		if assertion == nil || !assertion.isStopped() {
			t.Fatal("quit did not stop Keep Awake assertion")
		}
		status, err := b.GetAwakeStatus()
		if err != nil || status.Active {
			t.Fatalf("awake after quit = %+v err=%v", status, err)
		}
		if _, err := b.GetHistory(HistoryQueryDTO{}); err == nil {
			t.Fatal("quit did not close the store")
		}

		// A second quit attempt is ignored and windows now close for real.
		quitItem.Click(quitItem, nil)
		if quits.Load() != 1 {
			t.Fatalf("quit callback calls = %d after second click, want 1", quits.Load())
		}
		ev := &mygo.QuitEvent{}
		h.handleBeforeQuit(ev, w)
		if ev.DefaultPrevented() {
			t.Fatal("before-quit must not be prevented while quitting")
		}
		w.Close()
		if !w.IsDestroyed() {
			t.Fatal("window did not close while quitting")
		}
		h.handleWillQuit()
		if tray, menu := h.trayRefs(); tray != nil || menu != nil {
			t.Fatal("will-quit did not destroy and clear the tray")
		}
		h.handleWillQuit() // idempotent
	})

	t.Run("cmd+q releases resources and does not block quit", func(t *testing.T) {
		backend := newFakeAwakeBackend()
		b := newTestBridge(t, BridgeOptions{AwakeBackend: backend})
		if _, err := b.SetAwake(SetAwakeRequestDTO{Active: true}); err != nil {
			t.Fatalf("SetAwake: %v", err)
		}
		assertion := backend.lastAssertion()
		var quits atomic.Int32
		h, w, _ := setupTestDesktop(t, b, desktopOptions{
			enableTray:        true,
			quitApp:           func() { quits.Add(1) },
			telemetryInterval: 0,
			logf:              func(string, ...any) {},
		})
		ev := &mygo.QuitEvent{}
		h.handleBeforeQuit(ev, w)
		if ev.DefaultPrevented() {
			t.Fatal("Cmd+Q quit was prevented")
		}
		if !h.isQuitting() {
			t.Fatal("Cmd+Q did not set quitting")
		}
		if assertion == nil || !assertion.isStopped() {
			t.Fatal("Cmd+Q did not stop Keep Awake")
		}
		if _, err := b.GetHistory(HistoryQueryDTO{}); err == nil {
			t.Fatal("Cmd+Q did not close the store")
		}
		if quits.Load() != 0 {
			t.Fatalf("BeforeQuit should let App.Quit proceed, quit callback calls = %d", quits.Load())
		}
		w.Close()
		if !w.IsDestroyed() {
			t.Fatal("window close was blocked after Cmd+Q")
		}
		h.handleWillQuit()
		if tray, _ := h.trayRefs(); tray != nil {
			t.Fatal("will-quit did not clear the tray")
		}
	})
}

func TestDesktopWindowCloseEventHonorsQuittingFlag(t *testing.T) {
	b := newTestBridge(t, BridgeOptions{})
	h, w, _ := setupTestDesktop(t, b, desktopOptions{
		enableTray:        false,
		quitApp:           func() {},
		telemetryInterval: 0,
	})
	ev := &mygo.CloseEvent{Window: w, Quitting: false}
	h.handleWindowClose(ev, w)
	if !ev.DefaultPrevented() {
		t.Fatal("non-quitting close was not prevented")
	}
	ev2 := &mygo.CloseEvent{Window: w, Quitting: true}
	h.handleWindowClose(ev2, w)
	if ev2.DefaultPrevented() {
		t.Fatal("quitting close was prevented")
	}
}

func TestDesktopTelemetryPumpRespectsVisibility(t *testing.T) {
	now := testClock()
	var samples atomic.Int32
	type emission struct {
		window  *mygo.Window
		payload TelemetryEventDTO
	}
	emits := make(chan emission, 32)
	sample := func(context.Context) (TelemetryEventDTO, error) {
		samples.Add(1)
		return TelemetryEventDTO{Snapshot: monitor.Snapshot{Timestamp: now}}, nil
	}
	emit := func(w *mygo.Window, payload TelemetryEventDTO) error {
		emits <- emission{window: w, payload: payload}
		return nil
	}

	apptest.Reset()
	b := newTestBridge(t, BridgeOptions{})
	w := mygo.NewWindow(mainWindowOptions("/#overview"))
	w.Hide() // hidden before the pump starts
	h := &desktopHost{bridge: b}
	cleanup := h.setupWithOptions(w, desktopOptions{
		enableTray:        true,
		quitApp:           func() {},
		telemetryInterval: 10 * time.Millisecond,
		sampleTelemetry:   sample,
		emitTelemetry:     emit,
		logf:              func(string, ...any) {},
	})
	t.Cleanup(func() {
		if p := h.popoverRef(); p != nil && !p.IsDestroyed() {
			p.Destroy()
		}
		if !w.IsDestroyed() {
			w.Destroy()
		}
	})
	t.Cleanup(cleanup)

	// Hidden windows: pump runs but samples nothing.
	time.Sleep(80 * time.Millisecond)
	if got := samples.Load(); got != 0 {
		t.Fatalf("samples while hidden = %d, want 0", got)
	}
	if len(emits) != 0 {
		t.Fatalf("telemetry emitted while hidden: %d", len(emits))
	}

	// Showing the main window starts sampling and emitting to it.
	w.Show()
	var got emission
	waitForTest(t, 2*time.Second, func() bool {
		select {
		case got = <-emits:
			return true
		default:
			return false
		}
	}, "telemetry emission after show")
	if got.window != w {
		t.Fatal("telemetry emitted to the wrong window")
	}
	if !got.payload.Snapshot.Timestamp.Equal(now) {
		t.Fatalf("telemetry timestamp = %v", got.payload.Snapshot.Timestamp)
	}
	if samples.Load() < 1 {
		t.Fatal("sample counter did not increment")
	}

	// Hiding again pauses sampling (allow at most one in-flight tick).
	w.Hide()
	before := samples.Load()
	time.Sleep(80 * time.Millisecond)
	if after := samples.Load(); after > before+1 {
		t.Fatalf("samples continued while hidden: %d -> %d", before, after)
	}

	// A visible popover alone is enough to sample, and receives telemetry.
	h.togglePopover()
	popover := h.popoverRef()
	if popover == nil || !popover.IsVisible() {
		t.Fatal("popover did not open")
	}
	// Drain any pending emissions from the background pump first.
	for {
		select {
		case <-emits:
			continue
		default:
		}
		break
	}
	if got := h.visibleWindows(); len(got) != 1 || got[0] != popover {
		t.Fatalf("visible windows = %v, want popover only", got)
	}
	h.pumpTelemetryOnce(context.Background())
	select {
	case got := <-emits:
		if got.window != popover {
			t.Fatal("telemetry emitted to wrong popover window")
		}
	default:
		t.Fatal("pumpTelemetryOnce emitted nothing with visible popover")
	}

	// No visible windows: pumpTelemetryOnce samples nothing.
	h.togglePopover() // close popover
	if p := h.popoverRef(); p != nil && p.IsVisible() {
		t.Fatal("popover still visible after close")
	}
	before = samples.Load()
	h.pumpTelemetryOnce(context.Background())
	if samples.Load() != before {
		t.Fatal("pumpTelemetryOnce sampled with all windows hidden")
	}

	// Stopping the pump is idempotent.
	h.stopTelemetryPump()
	h.stopTelemetryPump()
}

func TestDesktopQuitWhileTelemetryPumpRunsDoesNotDeadlock(t *testing.T) {
	var samples atomic.Int32
	var emits atomic.Int32
	b := newTestBridge(t, BridgeOptions{})
	h, w, _ := setupTestDesktop(t, b, desktopOptions{
		enableTray:        false,
		quitApp:           func() {},
		telemetryInterval: 5 * time.Millisecond,
		sampleTelemetry: func(context.Context) (TelemetryEventDTO, error) {
			samples.Add(1)
			return TelemetryEventDTO{Snapshot: monitor.Snapshot{Timestamp: testClock()}}, nil
		},
		emitTelemetry: func(*mygo.Window, TelemetryEventDTO) error {
			emits.Add(1)
			return nil
		},
		logf: func(string, ...any) {},
	})

	waitForTest(t, 2*time.Second, func() bool { return emits.Load() >= 1 }, "initial telemetry emission")

	// Block the UI thread. Any Window.IsVisible() query from the background
	// telemetry pump would now block forever, as it does when quit on the UI
	// thread waits for the pump.
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	entered := make(chan struct{})
	blockerDone := make(chan struct{})
	mygo.App.WhenReady(func() {
		close(entered)
		<-release
		close(blockerDone)
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("UI thread did not enter blocking callback")
	}
	// Let the pump tick while the UI thread is blocked.
	time.Sleep(30 * time.Millisecond)

	// Listing visible windows must not query the UI thread.
	windowsDone := make(chan []*mygo.Window, 1)
	go func() { windowsDone <- h.visibleWindows() }()
	select {
	case got := <-windowsDone:
		if len(got) != 1 || got[0] != w {
			t.Fatalf("visible windows = %v, want main window only", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("visibleWindows blocked on a UI-thread visibility query")
	}

	quitDone := make(chan struct{})
	go func() {
		h.quit()
		close(quitDone)
	}()
	select {
	case <-quitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("quit deadlocked while the telemetry pump was running")
	}
	if !h.isQuitting() {
		t.Fatal("quitting flag not set")
	}
	if samples.Load() < 1 {
		t.Fatal("telemetry pump never sampled")
	}
	if _, err := b.GetHistory(HistoryQueryDTO{}); err == nil {
		t.Fatal("quit did not close the store")
	}

	unblock()
	select {
	case <-blockerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("UI thread did not unblock")
	}
}

func TestDesktopTelemetryPumpIgnoresSampleErrors(t *testing.T) {
	var samples atomic.Int32
	var emitted atomic.Int32
	apptest.Reset()
	b := newTestBridge(t, BridgeOptions{})
	w := mygo.NewWindow(mainWindowOptions("/#overview"))
	h := &desktopHost{bridge: b}
	cleanup := h.setupWithOptions(w, desktopOptions{
		enableTray:        false,
		quitApp:           func() {},
		telemetryInterval: 0,
		sampleTelemetry: func(context.Context) (TelemetryEventDTO, error) {
			samples.Add(1)
			return TelemetryEventDTO{}, errTestSample
		},
		emitTelemetry: func(*mygo.Window, TelemetryEventDTO) error {
			emitted.Add(1)
			return nil
		},
		logf: func(string, ...any) {},
	})
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		if !w.IsDestroyed() {
			w.Destroy()
		}
	})
	h.pumpTelemetryOnce(context.Background())
	if samples.Load() != 1 || emitted.Load() != 0 {
		t.Fatalf("samples=%d emitted=%d", samples.Load(), emitted.Load())
	}
}

var errTestSample = errors.New("sample failed")

func waitForTest(t *testing.T, timeout time.Duration, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
