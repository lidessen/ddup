package tui

import (
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// component is the imperative sub-component contract used by every tab. The
// root Model owns a single uv.ScreenBuffer; components draw into the content
// rectangle they are handed and never touch the terminal directly.
type component interface {
	Init() tea.Cmd
	Update(tea.Msg) tea.Cmd
	Draw(scr uv.ScreenBuffer, area uv.Rectangle)
	// KeyHints returns a one-line summary of the component's key bindings.
	KeyHints() string
}

// detailRequestMsg asks the root model to open a modal detail dialog.
type detailRequestMsg struct {
	title string
	lines []string
}

// confirmRequestMsg asks the root model to open a modal confirmation dialog.
// summary and warning are pinned above the scrollable detail lines. The action
// command runs only after the user confirms.
type confirmRequestMsg struct {
	title        string
	summary      []string
	warning      []string
	lines        []string
	confirmLabel string
	danger       bool
	action       tea.Cmd
}

// requestDetail builds a command that opens a detail dialog.
func requestDetail(title string, lines []string) tea.Cmd {
	cp := append([]string(nil), lines...)
	return func() tea.Msg {
		return detailRequestMsg{title: title, lines: cp}
	}
}

// requestConfirm builds a command that opens a confirm dialog.
func requestConfirm(req confirmRequestMsg) tea.Cmd {
	return func() tea.Msg { return req }
}

// waitMsg returns a command that reads one message from a streaming channel.
// It returns nil when the channel is nil or closed.
func waitMsg(ch <-chan tea.Msg) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}
