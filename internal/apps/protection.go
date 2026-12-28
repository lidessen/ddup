package apps

import (
	"path/filepath"
	"strings"
)

// systemCriticalBundles mirrors Mole's macOS system-critical bundle blocklist:
// core macOS apps and system daemons that must never be uninstalled, while
// deliberately allowing user-installed Apple apps such as Xcode or Final Cut.
var systemCriticalBundlePrefixes = []string{
	"com.apple.finder",
	"com.apple.dock",
	"com.apple.safari",
	"com.apple.mail",
	"com.apple.systempreferences",
	"com.apple.systemsettings",
	"com.apple.settings",
	"com.apple.controlcenter",
	"com.apple.spotlight",
	"com.apple.notificationcenterui",
	"com.apple.loginwindow",
	"com.apple.preview",
	"com.apple.textedit",
	"com.apple.notes",
	"com.apple.reminders",
	"com.apple.ical",
	"com.apple.addressbook",
	"com.apple.photos",
	"com.apple.appstore",
	"com.apple.calculator",
	"com.apple.dictionary",
	"com.apple.screensharing",
	"com.apple.activitymonitor",
	"com.apple.console",
	"com.apple.diskutility",
	"com.apple.keychainaccess",
	"com.apple.terminal",
	"com.apple.scripteditor2",
	"com.apple.systemprofiler",
	"com.apple.fontbook",
	"com.apple.facetime",
	"com.apple.findmy",
	"com.apple.maps",
	"com.apple.mobilesms",
	"com.apple.passwords",
	"com.apple.shortcuts",
	"com.apple.siri",
	"com.apple.stocks",
	"com.apple.tv",
	"com.apple.weather",
	"com.apple.coreservices",
	"com.apple.security",
	"com.apple.keychain",
	"com.apple.inputmethod.",
	"com.apple.textinput",
}

// isProtectedApp reports whether an application bundle is a critical macOS
// system app or DDUP itself and therefore must not be uninstalled.
func isProtectedApp(bundleID, appPath string) (bool, string) {
	resolved := appPath
	if r, err := filepath.EvalSymlinks(appPath); err == nil {
		resolved = r
	}
	clean := filepath.Clean(resolved)
	if strings.HasPrefix(clean, "/System/") || clean == "/System" {
		return true, "macOS system application in /System"
	}
	lowID := strings.ToLower(strings.TrimSpace(bundleID))
	if lowID == "dev.ddup.app" {
		return true, "DDUP itself cannot be uninstalled via ddup"
	}
	for _, prefix := range systemCriticalBundlePrefixes {
		if lowID == prefix || (strings.HasSuffix(prefix, ".") && strings.HasPrefix(lowID, prefix)) {
			return true, "macOS system-critical bundle (" + bundleID + ")"
		}
	}
	return false, ""
}

// isProtectedCLI reports whether a standalone CLI binary is DDUP itself.
func isProtectedCLI(name string) (bool, string) {
	if strings.EqualFold(strings.TrimSpace(name), "ddup") {
		return true, "DDUP itself cannot be uninstalled via ddup"
	}
	return false, ""
}
