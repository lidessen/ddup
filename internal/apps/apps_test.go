package apps_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/apps"
	"github.com/lidessen/ddup/internal/store"
)

type stubRunner struct {
	fn func(ctx context.Context, name string, args []string, env []string) ([]byte, []byte, error)
}

func (s *stubRunner) Run(ctx context.Context, name string, args []string, env []string) ([]byte, []byte, error) {
	if s.fn == nil {
		return nil, nil, nil
	}
	return s.fn(ctx, name, args, env)
}

func writeTestApp(t *testing.T, dir, name, bundleID, ver string, payloadBytes int) string {
	t.Helper()
	appPath := filepath.Join(dir, name+".app")
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleIdentifier</key><string>` + bundleID + `</string>
	<key>CFBundleDisplayName</key><string>` + name + `</string>
	<key>CFBundleShortVersionString</key><string>` + ver + `</string>
	<key>CFBundleExecutable</key><string>` + name + `</string>
</dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", name), bytes.Repeat([]byte("x"), payloadBytes), 0o755); err != nil {
		t.Fatal(err)
	}
	return appPath
}

func TestDiscoverAppsLeftoversAndUninstallTrashFirst(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(home, "Applications")
	trashDir := filepath.Join(home, ".Trash")

	demoApp := writeTestApp(t, appDir, "DemoTool", "com.example.demotool", "1.2.3", 32*1024)
	_ = writeTestApp(t, appDir, "Safari", "com.apple.Safari", "18.0", 4096)

	// Associated cache + user data in ~/Library.
	cacheDir := filepath.Join(home, "Library", "Caches", "com.example.demotool")
	dataDir := filepath.Join(home, "Library", "Application Support", "DemoTool")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "c.bin"), bytes.Repeat([]byte("c"), 16*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "settings.json"), bytes.Repeat([]byte("d"), 8*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	// Standalone binary in ~/.local/bin.
	localBin := filepath.Join(home, ".local", "bin", "mytool")
	if err := os.MkdirAll(filepath.Dir(localBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localBin, bytes.Repeat([]byte("b"), 12*1024), 0o755); err != nil {
		t.Fatal(err)
	}

	runner := &stubRunner{
		fn: func(_ context.Context, name string, args []string, _ []string) ([]byte, []byte, error) {
			if name == "mise" && len(args) >= 2 && args[0] == "ls" {
				installDir := filepath.Join(home, ".local", "share", "mise", "installs", "node", "20.0.0")
				_ = os.MkdirAll(installDir, 0o755)
				_ = os.WriteFile(filepath.Join(installDir, "node"), bytes.Repeat([]byte("n"), 20*1024), 0o755)
				return []byte(`{"node":[{"version":"20.0.0","install_path":"` + installDir + `","installed":true,"active":false}]}`), nil, nil
			}
			return nil, nil, nil
		},
	}

	inv, err := apps.Discover(context.Background(), apps.DiscoverOptions{
		HomeDir:       home,
		AppDirs:       []string{appDir},
		WithLeftovers: true,
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if inv.TotalItems < 4 {
		t.Fatalf("TotalItems = %d, want >= 4: %+v", inv.TotalItems, inv.Items)
	}

	// Protected system app (Safari) must be blocked by PlanUninstall.
	safPlan, err := apps.PlanUninstall(context.Background(), []string{"app:safari"}, apps.UninstallOptions{
		HomeDir: home,
		AppDirs: []string{appDir},
		DryRun:  true,
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("PlanUninstall(safari): %v", err)
	}
	if safPlan.BlockedItems != 1 || safPlan.AllowedItems != 0 {
		t.Fatalf("Safari should be blocked: %+v", safPlan.Items)
	}

	// Default uninstall for DemoTool removes app + cache, keeps Application Support data.
	plan, err := apps.PlanUninstall(context.Background(), []string{"DemoTool"}, apps.UninstallOptions{
		HomeDir:  home,
		TrashDir: trashDir,
		AppDirs:  []string{appDir},
		WithData: false,
		DryRun:   true,
		Runner:   runner,
	})
	if err != nil {
		t.Fatalf("PlanUninstall(DemoTool): %v", err)
	}
	if plan.AllowedItems != 1 || len(plan.Items[0].KeptData) != 1 {
		t.Fatalf("expected 1 allowed item with 1 kept data dir: %+v", plan.Items)
	}

	// Execute Trash-first with audit store.
	st, err := store.Open(filepath.Join(home, ".ddup", "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	rep, err := apps.ExecuteUninstall(context.Background(), plan, apps.UninstallOptions{
		HomeDir:  home,
		TrashDir: trashDir,
		DryRun:   false,
		Runner:   runner,
		Store:    st,
		Now:      func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("ExecuteUninstall: %v", err)
	}
	if rep.AuditRecords != 1 || rep.BytesReclaimed == 0 || rep.Items[0].Status != "ok" {
		t.Fatalf("unexpected execute report: %+v", rep)
	}
	if _, err := os.Stat(demoApp); !os.IsNotExist(err) {
		t.Fatalf("demoApp still exists after trash: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("cacheDir still exists after trash: %v", err)
	}
	// User data must remain untouched when WithData=false.
	if _, err := os.Stat(dataDir); err != nil {
		t.Fatalf("dataDir was deleted without --with-data: %v", err)
	}
	// Verify moved into Trash.
	trashEntries, err := os.ReadDir(trashDir)
	if err != nil || len(trashEntries) < 2 {
		t.Fatalf("expected trashed app and cache in %s, got %v (err=%v)", trashDir, trashEntries, err)
	}
}

func TestBrewReverseDepBlocksWithoutForce(t *testing.T) {
	home := t.TempDir()
	var ranArgs []string
	runner := &stubRunner{
		fn: func(_ context.Context, name string, args []string, _ []string) ([]byte, []byte, error) {
			if name == "brew" && len(args) > 0 && args[0] == "info" {
				return []byte(`{
					"formulae": [
						{"name":"openssl@3","full_name":"openssl@3","installed":[{"version":"3.3.0","time":1700000000,"installed_on_request":true,"runtime_dependencies":[]}]},
						{"name":"curl","full_name":"curl","installed":[{"version":"8.9.0","time":1700000000,"installed_on_request":true,"runtime_dependencies":[{"full_name":"openssl@3"}]}]}
					],
					"casks": []
				}`), nil, nil
			}
			if name == "brew" && len(args) > 0 && args[0] == "uninstall" {
				ranArgs = append([]string(nil), args...)
				return []byte("Uninstalling openssl@3..."), nil, nil
			}
			return nil, nil, nil
		},
	}

	blocked, err := apps.PlanUninstall(context.Background(), []string{"brew-formula:openssl@3"}, apps.UninstallOptions{
		HomeDir: home,
		AppDirs: []string{filepath.Join(home, "NoApps")},
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if blocked.BlockedItems != 1 || !strings.Contains(blocked.Items[0].BlockedReason, "curl") {
		t.Fatalf("expected reverse-dep block mentioning curl, got %+v", blocked.Items)
	}

	forced, err := apps.PlanUninstall(context.Background(), []string{"brew-formula:openssl@3"}, apps.UninstallOptions{
		HomeDir: home,
		AppDirs: []string{filepath.Join(home, "NoApps")},
		Force:   true,
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("PlanUninstall(--force): %v", err)
	}
	if forced.AllowedItems != 1 {
		t.Fatalf("expected allowed with --force: %+v", forced.Items)
	}
	rep, err := apps.ExecuteUninstall(context.Background(), forced, apps.UninstallOptions{
		HomeDir: home,
		DryRun:  false,
		Runner:  runner,
	})
	if err != nil || rep.Items[0].Status != "ok" {
		t.Fatalf("ExecuteUninstall(--force): %v %+v", err, rep)
	}
	if strings.Join(ranArgs, " ") != "uninstall --formula --ignore-dependencies openssl@3" {
		t.Fatalf("brew args = %v", ranArgs)
	}
}
