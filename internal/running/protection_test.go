package running

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestHardProtectionTable(t *testing.T) {
	protectedIDs := []string{
		"com.apple.finder",
		"com.apple.loginwindow",
		"com.apple.dock",
		"com.apple.WindowManager",
		"com.apple.systemuiserver",
		"com.apple.controlcenter",
		"com.apple.notificationcenterui",
		"com.apple.Spotlight",
		"com.apple.securityagent",
		"com.apple.coreservicesuiagent",
		"dev.ddup.app",
	}
	for _, id := range protectedIDs {
		if protected, _ := isHardProtected(App{PID: 4000, BundleID: id}, 9999); !protected {
			t.Errorf("%s should be hard protected", id)
		}
	}
	if protected, _ := isHardProtected(App{PID: 4000, BundlePath: "/System/Library/CoreServices/Whatever.app"}, 9999); !protected {
		t.Error("app under /System/Library/CoreServices/ should be hard protected")
	}
	if protected, _ := isHardProtected(App{PID: 9999, BundleID: "com.example.demo"}, 9999); !protected {
		t.Error("current process PID should be hard protected")
	}
	for _, id := range []string{"com.apple.Safari", "com.apple.calculator", "com.apple.TextEdit", "com.apple.Notes"} {
		app := App{PID: 4000, BundleID: id, BundlePath: "/System/Applications/App.app"}
		if protected, reason := isHardProtected(app, 9999); protected {
			t.Errorf("user app %s must not be hard protected (reason %q)", id, reason)
		}
	}
}

func TestHostTerminalProtectionDirectAncestorAndPath(t *testing.T) {
	procs := parsePS([]byte(`
2000 1 0 100 /Applications/Utilities/Terminal.app/Contents/MacOS/Terminal
2801 2000 0 100 /opt/homebrew/bin/tmux
2800 2801 0 100 /usr/local/bin/ddup
2200 2801 0 100 /Applications/Test.app/Contents/MacOS/Test
`))
	ancestorPIDs, ancestors := buildAncestors(2800, procs)
	terminal := App{PID: 2000, Name: "Terminal", BundleID: "com.apple.Terminal", Type: TypeForeground, BundlePath: "/Applications/Utilities/Terminal.app"}
	if protected, reason := isHostTerminalProtected(terminal, ancestorPIDs, ancestors); !protected {
		t.Fatalf("terminal behind tmux should be protected, reason=%q", reason)
	}
	// Shared-coalition child test app is not an ancestor and must not be
	// protected merely for belonging to the terminal's app coalition.
	testApp := App{PID: 2200, Name: "Test App", BundleID: "local.test.app", Type: TypeForeground, BundlePath: "/Applications/Test.app"}
	if protected, reason := isHostTerminalProtected(testApp, ancestorPIDs, ancestors); protected {
		t.Fatalf("child test app wrongly protected: %q", reason)
	}
	ui := App{PID: 2000, BundleID: "com.apple.Terminal", Type: TypeUIElement}
	if protected, _ := isHostTerminalProtected(ui, ancestorPIDs, ancestors); protected {
		t.Fatal("UIElement should not be host-terminal protected")
	}
}

func TestAncestorPathMatchesRexAndApplicationSupport(t *testing.T) {
	rex := App{
		PID:        879,
		Name:       "Rex",
		BundleID:   "com.superlogical.rex",
		BundlePath: "/Applications/Rex.app",
		ExecPath:   "/Applications/Rex.app/Contents/MacOS/Rex",
		Type:       TypeForeground,
	}
	matches := []string{
		"/Users/u/Library/Application Support/com.superlogical.rex/RexServer/Versions/1/RexServer",
		"/Users/u/Library/Application Support/rex/terminal/agent",
		"/Applications/Rex.app/Contents/MacOS/Rex",
	}
	for _, path := range matches {
		if !ancestorMatchesApp(path, rex) {
			t.Errorf("ancestor path %q should match Rex", path)
		}
	}
	if ancestorMatchesApp("/usr/bin/python3", rex) {
		t.Error("unrelated ancestor path matched Rex")
	}
	if ancestorMatchesApp("/tmp/rex-unrelated/tool", rex) {
		t.Error("unrelated /tmp/rex path matched Rex")
	}
}

func TestHostTerminalEnvProtectionMapping(t *testing.T) {
	mappings := []struct {
		termProgram string
		bundleID    string
	}{
		{"Apple_Terminal", "com.apple.Terminal"},
		{"iTerm.app", "com.googlecode.iterm2"},
		{"ghostty", "com.mitchellh.ghostty"},
		{"WezTerm", "com.github.wez.wezterm"},
		{"WarpTerminal", "dev.warp.Warp-Stable"},
		{"vscode", "com.microsoft.VSCode"},
		{"Cursor", "com.todesktop.230313mzl4w4u92"},
		{"Rex", "com.superlogical.rex"},
	}
	for _, tc := range mappings {
		app := App{PID: 4000, BundleID: tc.bundleID, Type: TypeForeground}
		protected, reason := isHostTerminalEnvProtected(app, tc.termProgram)
		if !protected {
			t.Errorf("TERM_PROGRAM=%s should protect %s", tc.termProgram, tc.bundleID)
			continue
		}
		if !strings.Contains(reason, tc.termProgram) {
			t.Errorf("protect reason %q does not mention TERM_PROGRAM %s", reason, tc.termProgram)
		}
		other := App{PID: 4001, BundleID: "com.example.unrelated", Type: TypeForeground}
		if protected, _ := isHostTerminalEnvProtected(other, tc.termProgram); protected {
			t.Errorf("TERM_PROGRAM=%s wrongly protected unrelated app", tc.termProgram)
		}
		ui := App{PID: 4000, BundleID: tc.bundleID, Type: TypeUIElement}
		if protected, _ := isHostTerminalEnvProtected(ui, tc.termProgram); protected {
			t.Errorf("TERM_PROGRAM=%s wrongly protected UIElement", tc.termProgram)
		}
	}
	if got := hostTerminalBundleID("tmux"); got != "" {
		t.Errorf("tmux TERM_PROGRAM mapped to unexpected bundle %q", got)
	}
	if got := hostTerminalBundleID(" screen "); got != "" {
		t.Errorf("screen TERM_PROGRAM mapped to unexpected bundle %q", got)
	}
}

func TestScanTermProgramProtectsDetachedHostTerminal(t *testing.T) {
	requireDarwin(t)
	mappings := []struct {
		termProgram string
		bundleID    string
	}{
		{"Apple_Terminal", "com.apple.Terminal"},
		{"iTerm.app", "com.googlecode.iterm2"},
		{"ghostty", "com.mitchellh.ghostty"},
		{"WezTerm", "com.github.wez.wezterm"},
		{"WarpTerminal", "dev.warp.Warp-Stable"},
		{"vscode", "com.microsoft.VSCode"},
		{"Cursor", "com.todesktop.230313mzl4w4u92"},
		{"Rex", "com.superlogical.rex"},
	}
	var ls strings.Builder
	var ps strings.Builder
	for i, tc := range mappings {
		pid := 3000 + i
		path := "/Applications/" + strings.ReplaceAll(tc.termProgram, "_", "") + ".app"
		fmt.Fprintf(&ls, " %d) \"Host %d\" ASN:0x0-0x%x: \n", i+1, i, i+1)
		fmt.Fprintf(&ls, "    bundleID=%q\n", tc.bundleID)
		fmt.Fprintf(&ls, "    bundle path=%q\n", path)
		fmt.Fprintf(&ls, "    executable path=%q\n", path+"/Contents/MacOS/Host")
		fmt.Fprintf(&ls, "    pid = %d token=[sess=100 pid=%d] type=\"Foreground\" flavor=3 Version=\"1\" fileType=\"APPL\"\n", pid, pid)
		fmt.Fprintf(&ls, "    coalition: %d\n", pid)
		fmt.Fprintf(&ps, "%d 1 0.1 1000 %s/Contents/MacOS/Host\n", pid, path)
	}
	// Self PID 2800 descends from a detached tmux/screen server (parent 1),
	// not from any host terminal in the PPID chain.
	ps.WriteString("2801 1 0.1 1000 /usr/bin/tmux\n")
	ps.WriteString("2800 2801 0.1 1000 /usr/local/bin/ddup\n")
	ps.WriteString("1 0 0.0 100 /sbin/launchd\n")

	runner := &fakeRunner{ls: []byte(ls.String()), ps: []byte(ps.String())}

	for i, tc := range mappings {
		t.Run(tc.termProgram, func(t *testing.T) {
			svc, _, _ := newTestService(t, runner, &fakeTerminator{}, WithSelfPID(2800), WithGetenv(func(key string) string {
				if key == "TERM_PROGRAM" {
					return tc.termProgram
				}
				return ""
			}))
			result, err := svc.Scan(context.Background())
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			for j, other := range mappings {
				app := appByPID(t, result.Apps, 3000+j)
				if j == i {
					if !app.Protected || !strings.Contains(app.ProtectReason, "TERM_PROGRAM") {
						t.Errorf("matching terminal %s not TERM_PROGRAM-protected: %+v", tc.bundleID, app)
					}
				} else if app.Protected {
					t.Errorf("unrelated terminal %s wrongly protected by TERM_PROGRAM=%s: %+v", other.bundleID, tc.termProgram, app)
				}
			}
		})
	}
}

func TestScanTermProgramDetachedTmuxAndScreen(t *testing.T) {
	requireDarwin(t)
	const ls = ` 1) "Terminal" ASN:0x0-0x3003: 
    bundleID="com.apple.Terminal"
    bundle path="/Applications/Utilities/Terminal.app"
    executable path="/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal"
    pid = 2000 token=[sess=100 pid=2000] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2000
 2) "Calculator" ASN:0x0-0x6006: 
    bundleID="com.apple.calculator"
    bundle path="/System/Applications/Calculator.app"
    executable path="/System/Applications/Calculator.app/Contents/MacOS/Calculator"
    pid = 710 token=[sess=100 pid=710] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 710
`
	const ps = `2000 1 0.1 1000 /Applications/Utilities/Terminal.app/Contents/MacOS/Terminal
710 1 0.1 1000 /System/Applications/Calculator.app/Contents/MacOS/Calculator
2801 1 0.1 1000 /usr/bin/tmux
2800 2801 0.1 1000 /usr/local/bin/ddup
1 0 0.0 100 /sbin/launchd
`
	for _, wrapper := range []string{"tmux", "screen"} {
		t.Run(wrapper, func(t *testing.T) {
			runner := &fakeRunner{ls: []byte(ls), ps: []byte(ps)}
			withoutEnv, _, _ := newTestService(t, runner, &fakeTerminator{}, WithSelfPID(2800), WithGetenv(func(string) string { return "" }))
			resNoEnv, err := withoutEnv.Scan(context.Background())
			if err != nil {
				t.Fatalf("Scan without TERM_PROGRAM: %v", err)
			}
			if appByPID(t, resNoEnv.Apps, 2000).Protected {
				t.Fatalf("%s detached terminal should not match ancestor chain alone", wrapper)
			}

			withEnv, _, _ := newTestService(t, runner, &fakeTerminator{}, WithSelfPID(2800), WithGetenv(func(key string) string {
				if key == "TERM_PROGRAM" {
					return "Apple_Terminal"
				}
				return ""
			}))
			resEnv, err := withEnv.Scan(context.Background())
			if err != nil {
				t.Fatalf("Scan with TERM_PROGRAM: %v", err)
			}
			terminal := appByPID(t, resEnv.Apps, 2000)
			if !terminal.Protected || !strings.Contains(terminal.ProtectReason, "TERM_PROGRAM") {
				t.Errorf("%s detached terminal not protected via TERM_PROGRAM: %+v", wrapper, terminal)
			}
			if appByPID(t, resEnv.Apps, 710).Protected {
				t.Errorf("%s TERM_PROGRAM wrongly protected Calculator", wrapper)
			}
		})
	}
}
