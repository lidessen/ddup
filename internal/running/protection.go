package running

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// hardProtectedBundleIDs are system-critical macOS bundles that sweep must
// never terminate regardless of mode. User apps such as Safari, Calculator,
// TextEdit, and Notes are deliberately absent.
var hardProtectedBundleIDs = map[string]struct{}{
	"com.apple.finder":               {},
	"com.apple.loginwindow":          {},
	"com.apple.dock":                 {},
	"com.apple.windowmanager":        {},
	"com.apple.systemuiserver":       {},
	"com.apple.controlcenter":        {},
	"com.apple.notificationcenterui": {},
	"com.apple.spotlight":            {},
	"com.apple.securityagent":        {},
	"com.apple.coreservicesuiagent":  {},
}

// hostPathAliases supplements bundleID/name matching for known host apps
// whose helper/server executables live under shared Application Support
// directory names (notably Rex Server).
var hostPathAliases = map[string][]string{
	"com.superlogical.rex": {
		"/library/application support/rex",
		"/library/application support/com.superlogical.rex",
		"/rexserver/",
	},
}

// termProgramBundleIDs maps TERM_PROGRAM values to host terminal/app bundle
// IDs. This keeps the host terminal protected when tmux/screen detach the CLI
// process from the original PPID ancestor chain.
var termProgramBundleIDs = map[string]string{
	"Apple_Terminal": "com.apple.Terminal",
	"iTerm.app":      "com.googlecode.iterm2",
	"ghostty":        "com.mitchellh.ghostty",
	"WezTerm":        "com.github.wez.wezterm",
	"WarpTerminal":   "dev.warp.Warp-Stable",
	"vscode":         "com.microsoft.VSCode",
	"Cursor":         "com.todesktop.230313mzl4w4u92",
	"Rex":            "com.superlogical.rex",
}

func hostTerminalBundleID(termProgram string) string {
	return termProgramBundleIDs[strings.TrimSpace(termProgram)]
}

func isHostTerminalEnvProtected(app App, termProgram string) (bool, string) {
	if app.Type != TypeForeground {
		return false, ""
	}
	bundleID := hostTerminalBundleID(termProgram)
	if bundleID == "" {
		return false, ""
	}
	if strings.EqualFold(strings.TrimSpace(app.BundleID), bundleID) {
		return true, "CLI host terminal TERM_PROGRAM=" + strings.TrimSpace(termProgram) + " (" + bundleID + ")"
	}
	return false, ""
}

func isHardProtected(app App, selfPID int) (bool, string) {
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	if app.PID > 0 && app.PID == selfPID {
		return true, "DDUP itself (current process PID)"
	}
	lowID := strings.ToLower(strings.TrimSpace(app.BundleID))
	if lowID == "dev.ddup.app" {
		return true, "DDUP itself (dev.ddup.app)"
	}
	if _, ok := hardProtectedBundleIDs[lowID]; ok {
		return true, "macOS system-critical bundle (" + app.BundleID + ")"
	}
	if app.BundlePath != "" {
		clean := strings.ToLower(filepath.Clean(app.BundlePath))
		if strings.HasPrefix(clean, "/system/library/coreservices/") {
			return true, "macOS system application in /System/Library/CoreServices/"
		}
	}
	return false, ""
}

// isHostTerminalProtected reports whether app is the Foreground host terminal
// or host app that launched the current CLI process. It deliberately uses
// only the direct PPID ancestor chain (never shared coalitions) so a child
// test app sharing a coalition with its parent is not misprotected. Ancestor
// executable paths are also matched against the running app's bundle ID and
// Application Support directory to cover reparented hosts such as Rex Server.
func isHostTerminalProtected(app App, ancestorPIDs map[int]bool, ancestors []processInfo) (bool, string) {
	if app.Type != TypeForeground {
		return false, ""
	}
	if app.PID > 0 && ancestorPIDs[app.PID] {
		return true, "CLI host terminal is a direct PPID ancestor (PID " + strconv.Itoa(app.PID) + ")"
	}
	for _, anc := range ancestors {
		if ancestorMatchesApp(anc.ExecPath, app) {
			return true, "CLI host ancestor executable matches running app (" + anc.ExecPath + ")"
		}
	}
	return false, ""
}

func ancestorMatchesApp(execPath string, app App) bool {
	if strings.TrimSpace(execPath) == "" {
		return false
	}
	candidate := strings.ToLower(filepath.Clean(execPath))
	if candidate == "." || candidate == "/" {
		return false
	}
	bundleID := strings.ToLower(strings.TrimSpace(app.BundleID))
	if bundleID != "" && bundleID != "[ null ]" && strings.Contains(candidate, bundleID) {
		return true
	}
	if app.BundlePath != "" {
		bp := strings.ToLower(filepath.Clean(app.BundlePath))
		if bp != "." && bp != "/" && strings.Contains(candidate, bp) {
			return true
		}
	}
	if app.ExecPath != "" {
		ep := strings.ToLower(filepath.Clean(app.ExecPath))
		if ep != "." && ep != "/" && candidate == ep {
			return true
		}
	}
	baseName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(app.Name)), ".app")
	if baseName == "" && app.BundlePath != "" {
		base := filepath.Base(app.BundlePath)
		baseName = strings.TrimSuffix(strings.ToLower(base), ".app")
	}
	if baseName != "" && baseName != "." && strings.Contains(candidate, "/library/application support/"+baseName) {
		return true
	}
	if aliases, ok := hostPathAliases[bundleID]; ok {
		for _, alias := range aliases {
			if strings.Contains(candidate, alias) {
				return true
			}
		}
	}
	return false
}
