package tui

import "charm.land/lipgloss/v2"

// theme collects the lipgloss styles used across the TUI. Styles are plain
// lipgloss values so cells are rendered through uv.ScreenBuffer without any
// terminal detection at construction time.
type theme struct {
	title       lipgloss.Style
	tabActive   lipgloss.Style
	tabInactive lipgloss.Style
	section     lipgloss.Style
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
}

func defaultTheme() theme {
	return theme{
		title:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212")),
		tabActive:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")),
		tabInactive: lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		section:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
		body:        lipgloss.NewStyle(),
		muted:       lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		header:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("250")),
		selected:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("240")),
		cursor:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")),
		success:     lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		warning:     lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		danger:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")),
		riskSafe:    lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		riskCaution: lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		riskDanger:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")),
		border:      lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		modalBorder: lipgloss.NewStyle().Foreground(lipgloss.Color("81")),
		modalDanger: lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
		log:         lipgloss.NewStyle().Foreground(lipgloss.Color("252")),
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
