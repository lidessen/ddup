//go:build darwin

package running

import (
	"runtime"
	"testing"
)

func TestLoadAppKitLazyBridge(t *testing.T) {
	rt, err := loadAppKit()
	if err != nil {
		t.Fatalf("loadAppKit: %v", err)
	}
	if rt.nsRunningApplication == 0 || rt.nsWorkspace == 0 || rt.selRunningWithPID == 0 || rt.selTerminate == 0 || rt.selRespondsToSelector == 0 {
		t.Fatalf("incomplete AppKit bridge: %+v", rt)
	}
	if rt.runningAppWithPID == nil || rt.sendObject == nil || rt.sendBool == nil || rt.sendBoolWithSEL == nil || rt.autoreleasePoolPush == nil || rt.autoreleasePoolPop == nil {
		t.Fatal("typed objc_msgSend/autorelease bridge not registered")
	}
}

// TestAppKitRunningApplicationSelectors exercises the real AppKit bridge
// against the host without terminating anything.
func TestAppKitRunningApplicationSelectors(t *testing.T) {
	rt, err := loadAppKit()
	if err != nil {
		t.Fatalf("loadAppKit: %v", err)
	}
	if !rt.respondsToSelector(rt.nsRunningApplication, rt.selRunningWithPID) {
		t.Fatal("NSRunningApplication class does not respond to runningApplicationWithProcessIdentifier:")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := rt.autoreleasePoolPush()
	if pool != 0 {
		defer rt.autoreleasePoolPop(pool)
	}

	workspace := rt.sendObject(rt.nsWorkspace, rt.selSharedWorkspace)
	if workspace == 0 {
		t.Fatal("NSWorkspace sharedWorkspace returned nil")
	}
	frontmost := rt.sendObject(workspace, rt.selFrontmostApp)
	if frontmost == 0 {
		t.Fatal("NSWorkspace frontmostApplication returned nil; no real foreground app available")
	}
	if !rt.respondsToSelector(frontmost, rt.selTerminate) {
		t.Fatal("real foreground NSRunningApplication instance does not respond to terminate")
	}
}
