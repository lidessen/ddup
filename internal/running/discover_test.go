package running

import (
	"math"
	"testing"
)

func TestCanonicalLockKey(t *testing.T) {
	cases := []struct {
		name       string
		bundleID   string
		bundlePath string
		execPath   string
		want       string
	}{
		{"bundle lowercased", "com.Example.Demo", "/Applications/Demo.app", "/Applications/Demo.app/Contents/MacOS/Demo", "bundle:com.example.demo"},
		{"bundle trimmed", "  Com.Example.Demo  ", "", "", "bundle:com.example.demo"},
		{"empty bundle uses bundle path", "", "/Applications/Demo.app", "/Applications/Demo.app/Contents/MacOS/Demo", "path:/Applications/Demo.app"},
		{"null bundle uses bundle path", "[ NULL ]", "/Applications/Demo.app/", "/Applications/Demo.app/Contents/MacOS/Demo", "path:/Applications/Demo.app"},
		{"null bundle null path uses exec path", "[ NULL ]", "[ NULL ]", "/opt/tools//my tool/../My Tool", "path:/opt/tools/My Tool"},
		{"empty everything", "", "", "", ""},
		{"null everything", "[ NULL ]", "[ NULL ]", "[ NULL ]", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanonicalLockKey(tc.bundleID, tc.bundlePath, tc.execPath); got != tc.want {
				t.Fatalf("CanonicalLockKey(%q,%q,%q) = %q, want %q", tc.bundleID, tc.bundlePath, tc.execPath, got, tc.want)
			}
		})
	}
}

func TestParseLSAppInfoAndBuildAppsFixture(t *testing.T) {
	entries := parseLSAppInfoList([]byte(fixtureLSAppInfo))
	procs := parsePS([]byte(fixturePS))
	apps := buildApps(entries, procs)

	byPID := make(map[int]App, len(apps))
	for _, app := range apps {
		byPID[app.PID] = app
	}
	if len(byPID) != 11 {
		t.Fatalf("parsed %d apps, want 11 (entries without PID must be skipped)", len(byPID))
	}
	if _, ok := byPID[1]; ok {
		t.Fatal("unexpected app pid 1")
	}

	terminal := byPID[2000]
	if !terminal.Protected && terminal.ProtectReason != "" {
		t.Errorf("unexpected protect reason before service scan: %+v", terminal)
	}
	if terminal.LockKey != "bundle:com.apple.terminal" {
		t.Errorf("terminal lock key = %q", terminal.LockKey)
	}
	if got := terminal.CoalitionPIDs; len(got) != 3 || got[0] != 2000 || got[1] != 2001 || got[2] != 2100 {
		t.Errorf("terminal coalition owned PIDs = %v, want [2000 2001 2100]", got)
	}
	wantTerminalRSS := int64(100000+10000+5000) * 1024
	if terminal.RSSBytes != wantTerminalRSS {
		t.Errorf("terminal RSS = %d, want %d (deduped coalition total)", terminal.RSSBytes, wantTerminalRSS)
	}
	if math.Abs(terminal.CPUPercent-1.3) > 0.0001 {
		t.Errorf("terminal CPU = %v, want 1.3 (deduped coalition total)", terminal.CPUPercent)
	}

	// The child app shares the terminal coalition but is attributed its own
	// PID/subtree, so it is neither double counted nor merged into Terminal.
	testApp := byPID[2200]
	if got := testApp.CoalitionPIDs; len(got) != 1 || got[0] != 2200 {
		t.Errorf("test app coalition PIDs = %v, want [2200]", got)
	}
	if testApp.RSSBytes != 50000*1024 {
		t.Errorf("test app RSS = %d, want %d", testApp.RSSBytes, 50000*1024)
	}
	if math.Abs(testApp.CPUPercent-2.0) > 0.0001 {
		t.Errorf("test app CPU = %v, want 2.0", testApp.CPUPercent)
	}

	hidden := byPID[2300]
	if !hidden.Hidden {
		t.Error("HiddenApp hidden flag not parsed")
	}
	if hidden.InFront {
		t.Error("HiddenApp unexpectedly in front")
	}
	if got := hidden.CoalitionPIDs; len(got) != 2 || got[0] != 2300 || got[1] != 2305 {
		t.Errorf("hidden coalition PIDs = %v, want [2300 2305]", got)
	}
	if hidden.RSSBytes != 35000*1024 {
		t.Errorf("hidden RSS = %d, want %d", hidden.RSSBytes, 35000*1024)
	}

	calc := byPID[710]
	if !calc.InFront {
		t.Error("Calculator (in front) flag not parsed")
	}
	if got := calc.CoalitionPIDs; len(got) != 1 || got[0] != 710 {
		t.Errorf("single-process coalition PIDs = %v, want [710] (must include own pid)", got)
	}

	finder := byPID[500]
	if got := finder.CoalitionPIDs; len(got) != 1 || got[0] != 500 {
		t.Errorf("finder single-process coalition PIDs = %v, want [500]", got)
	}

	safari := byPID[700]
	if safari.BundleID != "com.apple.Safari" {
		t.Errorf("safari bundle id = %q", safari.BundleID)
	}
	if got := safari.CoalitionPIDs; len(got) != 2 || got[0] != 700 || got[1] != 701 {
		t.Errorf("safari coalition PIDs = %v, want [700 701] (relatedCoalition ignored)", got)
	}
	if sci := safari.CoalitionID; sci != 913 {
		t.Errorf("safari coalition id = %d, want 913", sci)
	}

	nullApp := byPID[2410]
	if nullApp.BundleID != "" || nullApp.BundlePath != "" || nullApp.ExecPath != "/opt/tools/My Tool" {
		t.Errorf("NULL bundle parsing mismatch: %+v", nullApp)
	}
	if nullApp.LockKey != "path:/opt/tools/My Tool" {
		t.Errorf("NULL bundle lock key = %q", nullApp.LockKey)
	}

	bg := byPID[2400]
	if bg.Type != TypeBackgroundOnly {
		t.Errorf("background type = %q", bg.Type)
	}
	if bg.BundleID != "" {
		t.Errorf("NULL bundleID = %q, want empty", bg.BundleID)
	}
	if bg.LockKey != "path:/Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor" {
		t.Errorf("background fallback lock key = %q", bg.LockKey)
	}
}

func TestParsePSPreservesSpacesInExecutablePath(t *testing.T) {
	procs := parsePS([]byte("123 45 1.5 2048 /Applications/My App.app/Contents/MacOS/My App Helper\nbad line\n"))
	proc, ok := procs[123]
	if !ok {
		t.Fatal("process 123 not parsed")
	}
	if proc.PPID != 45 || proc.CPU != 1.5 || proc.RSSBytes != 2048*1024 {
		t.Errorf("proc fields = %+v", proc)
	}
	if proc.ExecPath != "/Applications/My App.app/Contents/MacOS/My App Helper" {
		t.Errorf("exec path = %q", proc.ExecPath)
	}
}
