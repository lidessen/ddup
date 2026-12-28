package cli

import (
	"fmt"
	"strconv"
	"strings"
)

// formatBytes renders a byte count in human-readable SI units (matching macOS
// Finder, df -H, and Mole) so CLI tables stay scannable.
func formatBytes(n int64) string {
	if n < 0 {
		return "-" + formatBytes(-n)
	}
	const (
		kb = 1000.0
		mb = kb * 1000
		gb = mb * 1000
		tb = gb * 1000
	)
	f := float64(n)
	switch {
	case f >= tb:
		return fmt.Sprintf("%.2f TB", f/tb)
	case f >= gb:
		return fmt.Sprintf("%.2f GB", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.1f MB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.1f KB", f/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// parseSizeFlag parses a human size string such as "100MB", "1.5GB", "500K",
// or plain bytes into an int64 byte count.
func parseSizeFlag(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return 0, nil
	}
	// Split numeric prefix and optional unit suffix.
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("invalid size %q", raw)
	}
	val, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("invalid size %q", raw)
	}
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	var mult float64
	switch unit {
	case "", "B":
		mult = 1
	case "K", "KB":
		mult = 1e3
	case "M", "MB":
		mult = 1e6
	case "G", "GB":
		mult = 1e9
	case "T", "TB":
		mult = 1e12
	case "KI", "KIB":
		mult = 1024
	case "MI", "MIB":
		mult = 1024 * 1024
	case "GI", "GIB":
		mult = 1024 * 1024 * 1024
	case "TI", "TIB":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, fmt.Errorf("unknown size unit %q in %q", unit, raw)
	}
	return int64(val * mult), nil
}
