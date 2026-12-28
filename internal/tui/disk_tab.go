package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/analyze"
)

type diskLoadedMsg struct {
	gen    int
	path   string
	report *analyze.Report
	err    error
}

// diskTab implements the interactive Disk Analyzer tab backed by internal/analyze.
// It lazy-scans on first visit so TUI startup stays instant.
type diskTab struct {
	opts Options
	ctx  context.Context
	th   theme

	loaded  bool
	loading bool
	scanGen int
	err     error

	stack  []string // navigation history ("" = overview)
	report *analyze.Report
	cursor int
	scroll int
	rows   int

	status string
}

var _ component = (*diskTab)(nil)

func newDiskTab(ctx context.Context, opts Options) *diskTab {
	return &diskTab{
		opts: opts,
		ctx:  ctx,
		th:   styles,
	}
}

func (t *diskTab) Init() tea.Cmd { return nil }

func (t *diskTab) onActivate() tea.Cmd {
	if t.loaded || t.loading {
		return nil
	}
	return t.scanPath("")
}

func (t *diskTab) KeyHints() string {
	return "↑↓ move · enter drill · backspace up · d info · r rescan"
}

func (t *diskTab) currentPath() string {
	if len(t.stack) == 0 {
		return ""
	}
	return t.stack[len(t.stack)-1]
}

func (t *diskTab) scanPath(path string) tea.Cmd {
	t.loading = true
	t.err = nil
	t.scanGen++
	gen := t.scanGen
	ctx := t.ctx
	opts := analyze.Options{
		HomeDir:         t.opts.HomeDir,
		TopN:            50,
		LargeFileLimit:  15,
		Timeout:         20 * time.Second,
		RegistryEntries: t.opts.Entries,
	}
	includeSys := runtime.GOOS == "darwin" && t.opts.HomeDir != "" && !strings.Contains(t.opts.HomeDir, "/T/")
	return func() tea.Msg {
		var rep *analyze.Report
		var err error
		if path == "" {
			rep, err = analyze.AnalyzeOverview(ctx, opts, includeSys)
		} else {
			rep, err = analyze.AnalyzePath(ctx, path, opts)
		}
		return diskLoadedMsg{gen: gen, path: path, report: rep, err: err}
	}
}

func (t *diskTab) items() []analyze.Entry {
	if t.report == nil {
		return nil
	}
	return t.report.Entries
}

func (t *diskTab) clamp() {
	n := len(t.items())
	if n == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= n {
		t.cursor = n - 1
	}
	rows := t.rows
	if rows < 1 {
		rows = 10
	}
	if t.cursor < t.scroll {
		t.scroll = t.cursor
	}
	if t.cursor >= t.scroll+rows {
		t.scroll = t.cursor - rows + 1
	}
	if maxScroll := n - rows; maxScroll < 0 {
		t.scroll = 0
	} else if t.scroll > maxScroll {
		t.scroll = maxScroll
	}
}

func (t *diskTab) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case diskLoadedMsg:
		if msg.gen != t.scanGen {
			return nil
		}
		t.loading = false
		t.loaded = true
		if msg.err != nil {
			t.err = msg.err
			t.status = "analyze failed: " + msg.err.Error()
			return nil
		}
		t.err = nil
		t.report = msg.report
		t.cursor = 0
		t.scroll = 0
		if msg.report != nil {
			t.status = fmt.Sprintf("Scanned %s in %dms", formatBytes(msg.report.TotalBytes), msg.report.DurationMS)
		}
		return nil

	case tea.KeyPressMsg:
		return t.handleKey(msg)
	}
	return nil
}

func (t *diskTab) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		t.cursor--
		t.clamp()
	case "down", "j":
		t.cursor++
		t.clamp()
	case "pgup", "ctrl+u":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.cursor -= step
		t.clamp()
	case "pgdown", "ctrl+d":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.cursor += step
		t.clamp()
	case "home":
		t.cursor = 0
		t.clamp()
	case "end":
		t.cursor = len(t.items()) - 1
		t.clamp()
	case "enter", "l", "right":
		items := t.items()
		if t.cursor >= 0 && t.cursor < len(items) && items[t.cursor].IsDir && items[t.cursor].Path != "" {
			next := items[t.cursor].Path
			t.stack = append(t.stack, next)
			return t.scanPath(next)
		}
	case "backspace", "h", "left", "esc":
		if len(t.stack) > 0 {
			t.stack = t.stack[:len(t.stack)-1]
			return t.scanPath(t.currentPath())
		}
	case "r":
		return t.scanPath(t.currentPath())
	case "d":
		return t.detailCmd()
	}
	return nil
}

func (t *diskTab) detailCmd() tea.Cmd {
	if t.report == nil {
		return nil
	}
	var lines []string
	items := t.items()
	title := "Disk Analysis Details"
	if t.cursor >= 0 && t.cursor < len(items) {
		e := items[t.cursor]
		title = e.Name
		lines = append(lines,
			"Path:   "+e.Path,
			fmt.Sprintf("Size:   %s (%d files)", formatBytes(e.Size), e.Files),
			"Status: "+e.Status,
		)
		if len(e.MatchedEntries) > 0 {
			lines = append(lines, "Clean:  ddup clean --id "+strings.Join(e.MatchedEntries, ","))
		} else if e.ArtifactKind != "" {
			lines = append(lines, "Hint:   cleanable "+e.ArtifactKind)
		}
		lines = append(lines, "")
	}
	if len(t.report.Insights) > 0 {
		lines = append(lines, "Developer / System Hotspots:")
		for _, ins := range t.report.Insights {
			hint := ""
			if len(ins.MatchedEntries) > 0 {
				hint = " [" + strings.Join(ins.MatchedEntries, ",") + "]"
			}
			lines = append(lines, fmt.Sprintf("  %10s  %-24s %s%s", formatBytes(ins.Size), ins.Name, ins.Path, hint))
		}
	}
	if len(t.report.LargeFiles) > 0 {
		lines = append(lines, "Largest Files:")
		for _, lf := range t.report.LargeFiles {
			lines = append(lines, fmt.Sprintf("  %10s  %s", formatBytes(lf.Size), lf.Path))
		}
	}
	if len(lines) == 0 {
		lines = []string{"No details available."}
	}
	return requestDetail(title, lines)
}

func (t *diskTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}
	x, y, w := area.Min.X, area.Min.Y, area.Dx()

	loc := "Overview"
	if cur := t.currentPath(); cur != "" {
		loc = cur
	}
	hdr := fmt.Sprintf("Disk — %s", loc)
	if t.loading {
		hdr += " (scanning…)"
	} else if t.report != nil {
		hdr += fmt.Sprintf(" · %s across %d files", formatBytes(t.report.TotalBytes), t.report.TotalFiles)
	}
	drawLine(scr, x, y, w, t.th.section.Render(truncate(hdr, w)))
	y++

	if y < area.Max.Y {
		sub := t.status
		if t.report != nil && t.report.Volume != nil && t.report.Volume.TotalBytes > 0 {
			v := t.report.Volume
			sub = fmt.Sprintf("Volume: %s / %s used (%.1f%%) · %s free",
				formatBytes(int64(v.UsedBytes)), formatBytes(int64(v.TotalBytes)), v.UsedPercent, formatBytes(int64(v.FreeBytes)))
		}
		if t.err != nil {
			drawLine(scr, x, y, w, t.th.danger.Render(truncate("error: "+t.err.Error(), w)))
		} else {
			drawLine(scr, x, y, w, t.th.muted.Render(truncate(sub, w)))
		}
		y++
	}

	if y < area.Max.Y {
		col := fmt.Sprintf("  %10s  %6s  %9s  %s", "SIZE", "SHARE", "FILES", "LOCATION")
		drawLine(scr, x, y, w, t.th.muted.Render(truncate(col, w)))
		y++
	}

	t.rows = area.Max.Y - y
	if t.rows < 1 {
		return
	}
	t.clamp()

	items := t.items()
	if len(items) == 0 {
		msg := "Press r to analyze disk usage."
		if t.loading {
			msg = "Scanning disk usage…"
		} else if t.loaded {
			msg = "(directory is empty)"
		}
		drawLine(scr, x, y, w, t.th.muted.Render(truncate("  "+msg, w)))
		return
	}

	total := int64(0)
	if t.report != nil {
		total = t.report.TotalBytes
	}
	end := t.scroll + t.rows
	if end > len(items) {
		end = len(items)
	}
	for i := t.scroll; i < end; i++ {
		e := items[i]
		pct := "  -  "
		if total > 0 && e.Size > 0 {
			pct = fmt.Sprintf("%5.1f%%", float64(e.Size)*100/float64(total))
		}
		label := e.Name
		if e.IsDir && !strings.HasSuffix(label, "/") {
			label += "/"
		}
		var tags []string
		if len(e.MatchedEntries) > 0 {
			tags = append(tags, "clean:"+strings.Join(e.MatchedEntries, ","))
		} else if e.ArtifactKind != "" {
			tags = append(tags, e.ArtifactKind)
		}
		if e.Status != analyze.StatusComplete {
			tags = append(tags, e.Status)
		}
		if len(tags) > 0 {
			label += "  [" + strings.Join(tags, " · ") + "]"
		}
		prefix := "  "
		if i == t.cursor {
			prefix = "▸ "
		}
		line := fmt.Sprintf("%s%10s  %6s  %9d  %s", prefix, formatBytes(e.Size), pct, e.Files, filepath.ToSlash(label))
		style := t.th.body
		if i == t.cursor {
			style = t.th.cursor
		}
		drawLine(scr, x, y+(i-t.scroll), w, style.Render(truncate(line, w)))
	}
}
