package apps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type brewInfoV2 struct {
	Formulae []brewFormulaInfo `json:"formulae"`
	Casks    []brewCaskInfo    `json:"casks"`
}

type brewFormulaInfo struct {
	Name      string `json:"name"`
	FullName  string `json:"full_name"`
	Desc      string `json:"desc"`
	Installed []struct {
		Version             string `json:"version"`
		Time                int64  `json:"time"`
		InstalledOnRequest  bool   `json:"installed_on_request"`
		RuntimeDependencies []struct {
			FullName string `json:"full_name"`
		} `json:"runtime_dependencies"`
	} `json:"installed"`
}

type brewCaskInfo struct {
	Token     string           `json:"token"`
	Name      []string         `json:"name"`
	Desc      string           `json:"desc"`
	Version   string           `json:"version"`
	Installed string           `json:"installed"`
	Artifacts []map[string]any `json:"artifacts"`
}

type brewScanOutput struct {
	Casks     []SoftwareItem
	Formulae  []SoftwareItem
	AppToCask map[string]brewCaskLink // lowercase .app basename -> cask link
}

type brewCaskLink struct {
	Token    string
	ZapPaths []string
}

func scanHomebrew(ctx context.Context, opts DiscoverOptions, runner CmdRunner, wantCasks, wantFormulae bool) (brewScanOutput, []Diagnostic) {
	var out brewScanOutput
	out.AppToCask = make(map[string]brewCaskLink)

	stdout, stderr, err := runner.Run(ctx, "brew", []string{"info", "--json=v2", "--installed"}, []string{"HOMEBREW_NO_ENV_HINTS=1"})
	if err != nil {
		if len(stdout) == 0 {
			msg := strings.TrimSpace(string(stderr))
			if msg == "" {
				msg = err.Error()
			}
			// Homebrew not installed is not an error.
			if strings.Contains(strings.ToLower(msg), "executable file not found") {
				return out, nil
			}
			return out, []Diagnostic{{Source: "homebrew", Message: "brew info failed: " + msg}}
		}
	}

	var parsed brewInfoV2
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return out, []Diagnostic{{Source: "homebrew", Message: "parse brew json: " + err.Error()}}
	}

	prefix := detectBrewPrefix()
	cellarRoot := filepath.Join(prefix, "Cellar")
	caskroomRoot := filepath.Join(prefix, "Caskroom")

	// Reverse dependency graph across all installed formulae.
	reqBy := make(map[string][]string)
	for _, f := range parsed.Formulae {
		if len(f.Installed) == 0 {
			continue
		}
		for _, dep := range f.Installed[0].RuntimeDependencies {
			depName := formulaShortName(dep.FullName)
			reqBy[depName] = append(reqBy[depName], f.Name)
		}
	}
	for k := range reqBy {
		sort.Strings(reqBy[k])
	}

	// Process casks (always inspect to build AppToCask links for macOS apps!).
	for _, c := range parsed.Casks {
		ver := c.Installed
		if ver == "" {
			ver = c.Version
		}
		caskDir := filepath.Join(caskroomRoot, c.Token)
		appNames, binNames, zapPaths := extractCaskArtifacts(c.Artifacts)
		for _, appName := range appNames {
			out.AppToCask[strings.ToLower(appName)] = brewCaskLink{
				Token:    c.Token,
				ZapPaths: zapPaths,
			}
		}
		if !wantCasks {
			continue
		}
		// GUI casks that install a .app into /Applications are linked onto
		// the corresponding app:* item so they are not double-listed unless
		// the .app does not exist.
		if len(appNames) > 0 && anyAppExists(opts.HomeDir, opts.AppDirs, appNames) {
			continue
		}

		sz := pathDiskSize(ctx, caskDir)
		var lastUsed time.Time
		lastUsedSrc := ""
		for _, bin := range binNames {
			cand := filepath.Join(prefix, "bin", filepath.Base(bin))
			if t, src := fileLastUsed(cand); t.After(lastUsed) {
				lastUsed = t
				lastUsedSrc = src
			}
		}
		if lastUsed.IsZero() {
			if t, src := newestBinAccess(filepath.Join(caskDir, ver)); !t.IsZero() {
				lastUsed = t
				lastUsedSrc = src
			}
		}
		var installedAt time.Time
		if fi, err := os.Stat(caskDir); err == nil {
			installedAt = fi.ModTime()
		}

		displayName := c.Token
		if len(c.Name) > 0 && strings.TrimSpace(c.Name[0]) != "" {
			displayName = c.Name[0]
		}
		var assoc []AssociatedFile
		var dataBytes int64
		if opts.WithLeftovers {
			assoc = resolveZapPaths(ctx, opts.HomeDir, zapPaths, opts.Guard)
			for _, af := range assoc {
				dataBytes += af.SizeBytes
			}
		}
		out.Casks = append(out.Casks, SoftwareItem{
			ID:              "brew-cask:" + c.Token,
			Name:            displayName,
			Kind:            KindBrewCask,
			Manager:         "homebrew",
			Version:         ver,
			BrewCask:        c.Token,
			Path:            caskDir,
			SizeBytes:       sz,
			DataBytes:       dataBytes,
			TotalBytes:      sz + dataBytes,
			LastUsedAt:      lastUsed,
			LastUsedSource:  lastUsedSrc,
			InstalledAt:     installedAt,
			AssociatedFiles: assoc,
			UninstallHint:   "brew uninstall --cask " + c.Token,
			Metadata: map[string]string{
				"token": c.Token,
				"desc":  c.Desc,
			},
		})
	}

	if wantFormulae {
		for _, f := range parsed.Formulae {
			if len(f.Installed) == 0 {
				continue
			}
			inst := f.Installed[0]
			if !opts.IncludeDeps && !inst.InstalledOnRequest {
				continue
			}
			cellarPath := filepath.Join(cellarRoot, f.Name, inst.Version)
			sz := pathDiskSize(ctx, cellarPath)
			lastUsed, lastUsedSrc := newestBinAccess(
				filepath.Join(cellarPath, "bin"),
				filepath.Join(cellarPath, "sbin"),
			)
			var installedAt time.Time
			if inst.Time > 0 {
				installedAt = time.Unix(inst.Time, 0)
			} else if fi, err := os.Stat(cellarPath); err == nil {
				installedAt = fi.ModTime()
			}
			deps := reqBy[f.Name]
			out.Formulae = append(out.Formulae, SoftwareItem{
				ID:             "brew-formula:" + f.Name,
				Name:           f.Name,
				Kind:           KindBrewFormula,
				Manager:        "homebrew",
				Version:        inst.Version,
				Path:           cellarPath,
				SizeBytes:      sz,
				TotalBytes:     sz,
				LastUsedAt:     lastUsed,
				LastUsedSource: lastUsedSrc,
				InstalledAt:    installedAt,
				RequiredBy:     deps,
				UninstallHint:  "brew uninstall --formula " + f.Name,
				Metadata: map[string]string{
					"full_name": f.FullName,
					"desc":      f.Desc,
				},
			})
		}
	}

	return out, nil
}

func detectBrewPrefix() string {
	for _, p := range []string{"/opt/homebrew", "/usr/local"} {
		if fi, err := os.Stat(filepath.Join(p, "Cellar")); err == nil && fi.IsDir() {
			return p
		}
	}
	return "/opt/homebrew"
}

func formulaShortName(full string) string {
	if idx := strings.LastIndex(full, "/"); idx >= 0 {
		return full[idx+1:]
	}
	return full
}

func extractCaskArtifacts(artifacts []map[string]any) (apps []string, bins []string, zaps []string) {
	for _, a := range artifacts {
		if rawApps, ok := a["app"]; ok {
			for _, s := range flattenStrings(rawApps) {
				if strings.HasSuffix(strings.ToLower(s), ".app") {
					apps = append(apps, filepath.Base(s))
				}
			}
		}
		if rawBins, ok := a["binary"]; ok {
			for _, s := range flattenStrings(rawBins) {
				bins = append(bins, s)
			}
		}
		if rawZap, ok := a["zap"]; ok {
			if list, ok := rawZap.([]any); ok {
				for _, entry := range list {
					if m, ok := entry.(map[string]any); ok {
						for _, key := range []string{"trash", "delete", "rmdir"} {
							if v, exists := m[key]; exists {
								zaps = append(zaps, flattenStrings(v)...)
							}
						}
					}
				}
			}
		}
	}
	return apps, bins, zaps
}

func flattenStrings(v any) []string {
	switch tv := v.(type) {
	case string:
		if strings.TrimSpace(tv) != "" {
			return []string{strings.TrimSpace(tv)}
		}
	case []any:
		var out []string
		for _, elem := range tv {
			out = append(out, flattenStrings(elem)...)
		}
		return out
	}
	return nil
}

func anyAppExists(homeDir string, appDirs []string, appNames []string) bool {
	dirs := appDirs
	if len(dirs) == 0 {
		dirs = []string{"/Applications", filepath.Join(homeDir, "Applications")}
	}
	for _, d := range dirs {
		for _, name := range appNames {
			if _, err := os.Lstat(filepath.Join(d, name)); err == nil {
				return true
			}
		}
	}
	return false
}

func resolveZapPaths(ctx context.Context, homeDir string, rawPaths []string, guard interface{ Check(string) error }) []AssociatedFile {
	seen := make(map[string]struct{})
	var out []AssociatedFile
	for _, raw := range rawPaths {
		exp := expandHomePath(homeDir, raw)
		if exp == "" {
			continue
		}
		var matches []string
		if strings.ContainsAny(exp, "*?[") {
			if g, err := filepath.Glob(exp); err == nil {
				matches = g
			}
		} else {
			if _, err := os.Lstat(exp); err == nil {
				matches = []string{exp}
			}
		}
		for _, m := range matches {
			if _, dup := seen[m]; dup {
				continue
			}
			if guard != nil {
				if err := guard.Check(m); err != nil {
					continue
				}
			}
			seen[m] = struct{}{}
			out = append(out, AssociatedFile{
				Path:      m,
				Kind:      AssociatedZap,
				SizeBytes: pathDiskSize(ctx, m),
			})
		}
	}
	return out
}
