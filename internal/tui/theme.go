package tui

import "charm.land/lipgloss/v2"

// theme collects the lipgloss styles used across the TUI. Styles are plain
// lipgloss values so cells are rendered through uv.ScreenBuffer without any
// terminal detection at construction time. Hex colors automatically downsample
// cleanly on 256-color and 16-color terminals via lipgloss v2 / colorprofile.
type theme struct {
	brand       lipgloss.Style
	title       lipgloss.Style
	tabActive   lipgloss.Style
	tabInactive lipgloss.Style
	section     lipgloss.Style
	accent      lipgloss.Style
	colHeader   lipgloss.Style
	body        lipgloss.Style
	muted       lipgloss.Style
	header      lipgloss.Style
	selected    lipgloss.Style
	cursor      lipgloss.Style
	success     lipgloss.Style
	warning     lipgloss.Style
	danger      lipgloss.Style
	riskSafe    lipgloss.Style
	riskCaution lipgloss.Style
	riskDanger  lipgloss.Style
	border      lipgloss.Style
	modalBorder lipgloss.Style
	modalDanger lipgloss.Style
	log         lipgloss.Style
	keyHint     lipgloss.Style
}

func defaultTheme() theme {
	return theme{
		brand:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#5E5CE6")),
		title:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#BB9AF7")),
		tabActive:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#5E5CE6")),
		tabInactive: lipgloss.NewStyle().Foreground(lipgloss.Color("#8B949E")),
		section:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7DCFFF")),
		accent:      lipgloss.NewStyle().Foreground(lipgloss.Color("#BB9AF7")),
		colHeader:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#8B949E")),
		body:        lipgloss.NewStyle(),
		muted:       lipgloss.NewStyle().Foreground(lipgloss.Color("#7D8590")),
		header:      lipgloss.NewStyle().Bold(true),
		selected:    lipgloss.NewStyle().Foreground(lipgloss.Color("#73DACA")),
		cursor:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#334155")),
		success:     lipgloss.NewStyle().Foreground(lipgloss.Color("#73DACA")),
		warning:     lipgloss.NewStyle().Foreground(lipgloss.Color("#E0AF68")),
		danger:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F7768E")),
		riskSafe:    lipgloss.NewStyle().Foreground(lipgloss.Color("#73DACA")),
		riskCaution: lipgloss.NewStyle().Foreground(lipgloss.Color("#E0AF68")),
		riskDanger:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F7768E")),
		border:      lipgloss.NewStyle().Foreground(lipgloss.Color("#3B4261")),
		modalBorder: lipgloss.NewStyle().Foreground(lipgloss.Color("#7DCFFF")),
		modalDanger: lipgloss.NewStyle().Foreground(lipgloss.Color("#F7768E")),
		log:         lipgloss.NewStyle(),
		keyHint:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#BB9AF7")),
	}
}

var styles = defaultTheme()

func (t theme) riskStyle(risk string) lipgloss.Style {
	switch risk {
	case "destructive":
		return t.riskDanger
	case "caution":
		return t.riskCaution
	default:
		return t.riskSafe
	}
}

func (t theme) percentStyle(pct float64) lipgloss.Style {
	switch {
	case pct >= 85:
		return t.danger
	case pct >= 70:
		return t.warning
	default:
		return t.success
	}
}
