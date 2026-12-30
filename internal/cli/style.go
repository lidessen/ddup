package cli

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// cliPalette applies restrained, scannable ANSI styling for interactive TTY
// output and becomes a strict no-op when color is disabled (pipes, --json,
// NO_COLOR, TERM=dumb, or non-TTY buffers in tests).
type cliPalette struct {
	enabled bool

	title     lipgloss.Style
	heading   lipgloss.Style
	bold      lipgloss.Style
	muted     lipgloss.Style
	accent    lipgloss.Style
	ok        lipgloss.Style
	warn      lipgloss.Style
	danger    lipgloss.Style
	safeBadge lipgloss.Style
	cautBadge lipgloss.Style
	dangBadge lipgloss.Style
}

func newCLIPalette(enabled bool) cliPalette {
	if !enabled {
		return cliPalette{}
	}
	return cliPalette{
		enabled:   true,
		title:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("75")),
		heading:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252")),
		bold:      lipgloss.NewStyle().Bold(true),
		muted:     lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		accent:    lipgloss.NewStyle().Foreground(lipgloss.Color("81")),
		ok:        lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		warn:      lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		danger:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")),
		safeBadge: lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		cautBadge: lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		dangBadge: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")),
	}
}

func (s *cliState) useColor() bool {
	if s.jsonOutput {
		return false
	}
	if !isTerminal(s.opts.Out) {
		return false
	}
	if s.getenv("NO_COLOR") != "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(s.getenv("TERM")), "dumb") {
		return false
	}
	return true
}

func (s *cliState) useProgress() bool {
	if s.jsonOutput {
		return false
	}
	if !isTerminal(s.opts.Err) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(s.getenv("TERM")), "dumb") {
		return false
	}
	return true
}

func (s *cliState) palette() cliPalette {
	return newCLIPalette(s.useColor())
}

func (p cliPalette) render(st lipgloss.Style, text string) string {
	if !p.enabled || text == "" {
		return text
	}
	return st.Render(text)
}

func (p cliPalette) Title(s string) string   { return p.render(p.title, s) }
func (p cliPalette) Heading(s string) string { return p.render(p.heading, s) }
func (p cliPalette) Bold(s string) string    { return p.render(p.bold, s) }
func (p cliPalette) Muted(s string) string   { return p.render(p.muted, s) }
func (p cliPalette) Accent(s string) string  { return p.render(p.accent, s) }
func (p cliPalette) Ok(s string) string      { return p.render(p.ok, s) }
func (p cliPalette) Warn(s string) string    { return p.render(p.warn, s) }
func (p cliPalette) Danger(s string) string  { return p.render(p.danger, s) }

func (p cliPalette) RiskBadge(risk string) string {
	tag := "[" + risk + "]"
	switch risk {
	case "destructive":
		return p.render(p.dangBadge, tag)
	case "caution":
		return p.render(p.cautBadge, tag)
	case "safe":
		return p.render(p.safeBadge, tag)
	default:
		return p.Muted(tag)
	}
}

// RiskBadgePadded renders a colorized risk badge padded to a fixed width so
// vertical columns stay aligned even when ANSI escape sequences are present.
func (p cliPalette) RiskBadgePadded(risk string, width int) string {
	tag := "[" + risk + "]"
	pad := ""
	if len(tag) < width {
		pad = strings.Repeat(" ", width-len(tag))
	}
	return p.RiskBadge(risk) + pad
}

// displayHome returns the real user's home directory for ~ shortening in human
// output, or "" when HomeDir was overridden (e.g. in tests using t.TempDir).
func (s *cliState) displayHome() string {
	if s.opts.HomeDir != "" {
		return ""
	}
	home, err := s.homeDir()
	if err != nil {
		return ""
	}
	return home
}

// shortenHome replaces a leading home directory prefix with "~" for cleaner
// human-readable terminal paths.
func shortenHome(path, home string) string {
	if home == "" || path == "" {
		return path
	}
	home = strings.TrimRight(home, "/")
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+"/") {
		return "~" + path[len(home):]
	}
	return path
}

// truncateRunes trims s to at most maxRunes Unicode code points (appending "…"
// when truncated) so multi-byte UTF-8 names are never sliced mid-character.
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func (p cliPalette) DiagLevel(level string) string {
	tag := "[" + level + "]"
	switch level {
	case "error":
		return p.Danger(tag)
	case "warn", "degraded":
		return p.Warn(tag)
	default:
		return p.Muted(tag)
	}
}

// formatVersionSpan renders a clean version transition without dangling arrows
// when only one side is known.
func formatVersionSpan(current, latest string) string {
	cur := strings.TrimSpace(current)
	lat := strings.TrimSpace(latest)
	switch {
	case cur != "" && lat != "":
		return cur + " → " + lat
	case cur != "":
		return cur
	case lat != "":
		return "→ " + lat
	default:
		return ""
	}
}

func (p cliPalette) VersionSpan(current, latest string) string {
	cur := strings.TrimSpace(current)
	lat := strings.TrimSpace(latest)
	switch {
	case cur != "" && lat != "":
		return p.Muted(cur) + " " + p.Muted("→") + " " + p.Accent(lat)
	case cur != "":
		return p.Muted(cur)
	case lat != "":
		return p.Muted("→") + " " + p.Accent(lat)
	default:
		return ""
	}
}

// formatShortDuration renders a concise elapsed time like "420ms", "3.4s", "1m12s".
func formatShortDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	total := int(d.Round(time.Second).Seconds())
	m := total / 60
	s := total % 60
	if m >= 60 {
		h := m / 60
		m = m % 60
		return fmt.Sprintf("%dh%dm", h, m)
	}
	if s == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm%ds", m, s)
}

// formatRate renders bytes/sec in human-readable SI units.
func formatRate(bps float64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	return formatBytes(int64(bps)) + "/s"
}

// renderMeter draws a compact 10-cell bar for percentages (0..100).
func (p cliPalette) Meter(pct float64, width int) string {
	if width <= 0 {
		width = 10
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int((pct/100.0)*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	switch {
	case pct >= 85:
		return p.Danger(bar)
	case pct >= 70:
		return p.Warn(bar)
	default:
		return p.Ok(bar)
	}
}
