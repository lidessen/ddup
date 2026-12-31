package running

import "testing"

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
