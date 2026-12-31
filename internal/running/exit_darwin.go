//go:build darwin

package running

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// ---- Purego AppKit bridge (lazy, typed objc_msgSend) ----

type appkitRuntime struct {
	nsRunningApplication  uintptr
	nsWorkspace           uintptr
	selRunningWithPID     uintptr
	selTerminate          uintptr
	selRespondsToSelector uintptr
	selSharedWorkspace    uintptr
	selFrontmostApp       uintptr

	// runningAppWithPID is objc_msgSend typed with an int32 PID argument.
	runningAppWithPID func(uintptr, uintptr, int32) uintptr
	// sendObject is objc_msgSend typed for a no-argument id-returning method.
	sendObject func(uintptr, uintptr) uintptr
	// sendBool is objc_msgSend typed to return bool, avoiding garbage in the
	// upper 56 bits of the raw register return value.
	sendBool func(uintptr, uintptr) bool
	// sendBoolWithSEL is objc_msgSend typed for BOOL(id, SEL, SEL) methods
	// such as respondsToSelector:.
	sendBoolWithSEL func(uintptr, uintptr, uintptr) bool

	autoreleasePoolPush func() uintptr
	autoreleasePoolPop  func(uintptr)
}

func (rt *appkitRuntime) respondsToSelector(obj, sel uintptr) bool {
	if rt == nil || obj == 0 || sel == 0 || rt.selRespondsToSelector == 0 || rt.sendBoolWithSEL == nil {
		return false
	}
	return rt.sendBoolWithSEL(obj, rt.selRespondsToSelector, sel)
}

var (
	appkitOnce sync.Once
	appkitRT   *appkitRuntime
	appkitErr  error
)

func loadAppKit() (*appkitRuntime, error) {
	appkitOnce.Do(func() {
		appkitRT, appkitErr = initAppKit()
	})
	return appkitRT, appkitErr
}

func initAppKit() (*appkitRuntime, error) {
	libobjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("running: dlopen libobjc: %w", err)
	}
	// Loading AppKit ensures NSRunningApplication and its selectors are
	// registered with the Objective-C runtime.
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return nil, fmt.Errorf("running: dlopen AppKit: %w", err)
	}

	var objcGetClass func(string) uintptr
	var selRegisterName func(string) uintptr
	purego.RegisterLibFunc(&objcGetClass, libobjc, "objc_getClass")
	purego.RegisterLibFunc(&selRegisterName, libobjc, "sel_registerName")

	rt := &appkitRuntime{}
	purego.RegisterLibFunc(&rt.runningAppWithPID, libobjc, "objc_msgSend")
	purego.RegisterLibFunc(&rt.sendObject, libobjc, "objc_msgSend")
	purego.RegisterLibFunc(&rt.sendBool, libobjc, "objc_msgSend")
	purego.RegisterLibFunc(&rt.sendBoolWithSEL, libobjc, "objc_msgSend")
	purego.RegisterLibFunc(&rt.autoreleasePoolPush, libobjc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&rt.autoreleasePoolPop, libobjc, "objc_autoreleasePoolPop")

	rt.nsRunningApplication = objcGetClass("NSRunningApplication")
	if rt.nsRunningApplication == 0 {
		return nil, errors.New("running: NSRunningApplication class not found")
	}
	rt.nsWorkspace = objcGetClass("NSWorkspace")
	if rt.nsWorkspace == 0 {
		return nil, errors.New("running: NSWorkspace class not found")
	}
	rt.selRunningWithPID = selRegisterName("runningApplicationWithProcessIdentifier:")
	rt.selTerminate = selRegisterName("terminate")
	rt.selRespondsToSelector = selRegisterName("respondsToSelector:")
	rt.selSharedWorkspace = selRegisterName("sharedWorkspace")
	rt.selFrontmostApp = selRegisterName("frontmostApplication")
	if rt.selRunningWithPID == 0 || rt.selTerminate == 0 || rt.selRespondsToSelector == 0 || rt.selSharedWorkspace == 0 || rt.selFrontmostApp == 0 {
		return nil, errors.New("running: failed to register Objective-C selectors")
	}
	return rt, nil
}

func terminateViaAppKit(pid int) (bool, error) {
	if pid <= 0 {
		return false, fmt.Errorf("running: invalid PID %d", pid)
	}
	rt, err := loadAppKit()
	if err != nil {
		return false, err
	}
	return terminateViaAppKitWithRuntime(rt, pid), nil
}

func terminateViaAppKitWithRuntime(rt *appkitRuntime, pid int) bool {
	if pid <= 0 || rt == nil {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := rt.autoreleasePoolPush()
	if pool != 0 {
		defer rt.autoreleasePoolPop(pool)
	}
	app := rt.runningAppWithPID(rt.nsRunningApplication, rt.selRunningWithPID, int32(pid))
	if app == 0 {
		return false
	}
	return rt.sendBool(app, rt.selTerminate)
}

// ---- Darwin kqueue terminator ----

type darwinTerminator struct{}

func defaultTerminator() Terminator { return darwinTerminator{} }

func (darwinTerminator) Terminate(ctx context.Context, targets []TerminateTarget, force bool, timeout time.Duration) []TerminateResult {
	results := make([]TerminateResult, len(targets))
	for i, target := range targets {
		results[i] = TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: TerminateFailed}
	}
	if len(targets) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		if force {
			timeout = DefaultForceTimeout
		} else {
			timeout = DefaultGracefulTimeout
		}
	}
	if force {
		terminateForce(ctx, targets, timeout, results)
	} else {
		terminateGraceful(ctx, targets, timeout, results)
	}
	return results
}

func terminateGraceful(ctx context.Context, targets []TerminateTarget, timeout time.Duration, results []TerminateResult) {
	kq, err := unix.Kqueue()
	if err != nil {
		for i := range results {
			results[i].Status = TerminateFailed
			results[i].Detail = "kqueue unavailable: " + err.Error()
		}
		return
	}
	defer unix.Close(kq)

	seenPID := make(map[int]bool, len(targets))
	alive := make([]int, 0, len(targets))
	// Register every target's exit event before sending any terminate call.
	for i, target := range targets {
		if target.PID <= 0 {
			results[i].Detail = "invalid PID"
			continue
		}
		if seenPID[target.PID] {
			results[i].Status = TerminateSkipped
			results[i].Detail = "duplicate PID"
			continue
		}
		seenPID[target.PID] = true
		if err := registerExitEvent(kq, target.PID); err != nil {
			if errors.Is(err, unix.ESRCH) {
				results[i].Status = TerminateAlreadyExited
				results[i].Detail = "process already exited (ESRCH)"
				continue
			}
			results[i].Status = TerminateFailed
			results[i].Detail = "kqueue register: " + err.Error()
			continue
		}
		alive = append(alive, i)
	}
	if len(alive) == 0 {
		return
	}

	// Load AppKit once before waiting so a bridge load failure is reported
	// directly on every target instead of masquerading as a timeout.
	rt, appErr := loadAppKit()
	if appErr != nil {
		for _, idx := range alive {
			results[idx].Status = TerminateFailed
			results[idx].Detail = "AppKit load failed: " + appErr.Error()
		}
		return
	}

	// Send graceful terminate() concurrently to all still-live targets.
	sends := make([]bool, len(targets))
	var wg sync.WaitGroup
	for _, idx := range alive {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sends[idx] = terminateViaAppKitWithRuntime(rt, targets[idx].PID)
		}(idx)
	}
	wg.Wait()

	pending := make(map[int]int, len(alive))
	for _, idx := range alive {
		pending[targets[idx].PID] = idx
	}
	exited, waitErr := waitExitEvents(ctx, kq, pending, timeout)
	for _, idx := range alive {
		pid := targets[idx].PID
		if exited[pid] {
			results[idx].Status = TerminateTerminated
			continue
		}
		switch {
		case waitErr != nil:
			results[idx].Status = TerminateNeedsAttention
			results[idx].Detail = "exit wait interrupted: " + waitErr.Error()
		case !sends[idx]:
			results[idx].Status = TerminateNeedsAttention
			results[idx].Detail = "terminate request was not accepted before timeout"
		default:
			results[idx].Status = TerminateNeedsAttention
			results[idx].Detail = fmt.Sprintf("still running after %s timeout", timeout)
		}
	}
}

func terminateForce(ctx context.Context, targets []TerminateTarget, timeout time.Duration, results []TerminateResult) {
	kq, err := unix.Kqueue()
	if err != nil {
		for i := range results {
			results[i].Status = TerminateFailed
			results[i].Detail = "kqueue unavailable: " + err.Error()
		}
		return
	}
	defer unix.Close(kq)

	seenPID := make(map[int]bool, len(targets))
	alive := make([]int, 0, len(targets))
	for i, target := range targets {
		if target.PID <= 0 {
			results[i].Detail = "invalid PID"
			continue
		}
		if seenPID[target.PID] {
			results[i].Status = TerminateSkipped
			results[i].Detail = "duplicate PID"
			continue
		}
		seenPID[target.PID] = true
		if err := registerExitEvent(kq, target.PID); err != nil {
			if errors.Is(err, unix.ESRCH) {
				results[i].Status = TerminateAlreadyExited
				results[i].Detail = "process already exited (ESRCH)"
				continue
			}
			results[i].Status = TerminateFailed
			results[i].Detail = "kqueue register: " + err.Error()
			continue
		}
		alive = append(alive, i)
	}

	pending := make(map[int]int, len(alive))
	signaled := make([]int, 0, len(alive))
	for _, idx := range alive {
		pid := targets[idx].PID
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				results[idx].Status = TerminateAlreadyExited
				results[idx].Detail = "process already exited (ESRCH)"
				continue
			}
			results[idx].Status = TerminateFailed
			results[idx].Detail = "SIGKILL: " + err.Error()
			continue
		}
		pending[pid] = idx
		signaled = append(signaled, idx)
	}
	if len(pending) == 0 {
		return
	}
	exited, waitErr := waitExitEvents(ctx, kq, pending, timeout)
	for _, idx := range signaled {
		pid := targets[idx].PID
		if exited[pid] {
			results[idx].Status = TerminateForceQuit
			continue
		}
		if waitErr != nil {
			results[idx].Status = TerminateFailed
			results[idx].Detail = "exit wait interrupted: " + waitErr.Error()
			continue
		}
		results[idx].Status = TerminateFailed
		results[idx].Detail = fmt.Sprintf("still alive after %s SIGKILL wait", timeout)
	}
}

func registerExitEvent(kq, pid int) error {
	ev := unix.Kevent_t{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	zero := unix.Timespec{}
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		_, err = unix.Kevent(kq, []unix.Kevent_t{ev}, nil, &zero)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
	return err
}

// waitExitEvents waits for NOTE_EXIT events on already-registered PIDs using a
// shared deadline. It never polls NSRunningApplication.isTerminated.
func waitExitEvents(ctx context.Context, kq int, pending map[int]int, timeout time.Duration) (map[int]bool, error) {
	exited := make(map[int]bool, len(pending))
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	events := make([]unix.Kevent_t, len(pending)+1)
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return exited, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		// Slice the shared deadline so context cancellation stays responsive
		// while still using kqueue's blocking event wait.
		step := remaining
		const maxSlice = 100 * time.Millisecond
		if step > maxSlice {
			step = maxSlice
		}
		ts := unix.NsecToTimespec(step.Nanoseconds())
		n, err := unix.Kevent(kq, nil, events, &ts)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return exited, err
		}
		for i := 0; i < n; i++ {
			pid := int(events[i].Ident)
			if _, ok := pending[pid]; ok {
				exited[pid] = true
				delete(pending, pid)
			}
		}
	}
	return exited, nil
}
