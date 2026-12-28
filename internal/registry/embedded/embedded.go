// Package embedded provides DDUP's built-in declarative Registry, compiled into
// the binary as strict YAML descriptors. Every descriptor is parsed and
// validated with internal/registry, and no Go adapter code is needed to add or
// adjust a built-in cleanup or upgrade capability.
package embedded

import (
	"embed"
	"fmt"
	"sort"

	"github.com/lidessen/ddup/internal/registry"
)

//go:embed upgrades.yaml cleanup_system.yaml cleanup_dev.yaml cleanup_containers_ios.yaml cleanup_apps_ai.yaml
var builtinFS embed.FS

// builtinFiles lists the embedded descriptor documents in stable load order.
var builtinFiles = []string{
	"upgrades.yaml",
	"cleanup_system.yaml",
	"cleanup_dev.yaml",
	"cleanup_containers_ios.yaml",
	"cleanup_apps_ai.yaml",
}

// LoadBuiltins parses, merges, validates, and deterministically sorts all
// embedded built-in entries. Each call returns freshly parsed entries that
// share no mutable state with previous or later calls.
func LoadBuiltins() (*registry.Registry, error) {
	var entries []registry.Entry
	for _, name := range builtinFiles {
		data, err := builtinFS.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("embedded registry: read %s: %w", name, err)
		}
		reg, err := registry.ParseYAML(data)
		if err != nil {
			return nil, fmt.Errorf("embedded registry: parse %s: %w", name, err)
		}
		entries = append(entries, reg.Entries...)
	}
	if err := registry.ValidateEntries(entries); err != nil {
		return nil, fmt.Errorf("embedded registry: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return &registry.Registry{Version: registry.Version, Entries: entries}, nil
}

// BuiltinEntries returns all embedded built-in entries sorted by ID. Each call
// returns freshly parsed entries.
func BuiltinEntries() ([]registry.Entry, error) {
	reg, err := LoadBuiltins()
	if err != nil {
		return nil, err
	}
	return reg.Entries, nil
}

// Resolve merges user overrides and custom entries onto the embedded built-in
// entries using the registry's safety-preserving Resolve rules.
func Resolve(overrides map[string]registry.Override, custom []registry.Entry) ([]registry.Entry, error) {
	reg, err := LoadBuiltins()
	if err != nil {
		return nil, err
	}
	return reg.Resolve(overrides, custom)
}
