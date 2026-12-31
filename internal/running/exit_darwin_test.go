//go:build darwin

package running

import "testing"

func TestLoadAppKitLazyBridge(t *testing.T) {
	rt, err := loadAppKit()
	if err != nil {
		t.Fatalf("loadAppKit: %v", err)
	}
	if rt.nsRunningApplication == 0 || rt.selRunningWithPID == 0 || rt.selTerminate == 0 {
		t.Fatalf("incomplete AppKit bridge: %+v", rt)
	}
	if rt.runningAppWithPID == nil || rt.sendBool == nil || rt.autoreleasePoolPush == nil || rt.autoreleasePoolPop == nil {
		t.Fatal("typed objc_msgSend/autorelease bridge not registered")
	}
}
