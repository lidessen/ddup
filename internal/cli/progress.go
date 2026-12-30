package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/engine"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// cliProgress renders a single-line live progress indicator on stderr for
// interactive terminal sessions while long-running Scan or Execute operations
// are in flight. It is a complete no-op when disabled (non-TTY, --json, dumb
// terminal) so scripts and tests never see transient control sequences.
type cliProgress struct {
	w       io.Writer
	enabled bool
	color   bool
	label   string
	started time.Time

	mu      sync.Mutex
	total   int
	done    int
	current string
	frame   int
	drawn   bool

	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
}

func startCLIProgress(w io.Writer, enabled, color bool, label string) *cliProgress {
	p := &cliProgress{
		w:       w,
		enabled: enabled && w != nil,
		color:   color,
		label:   label,
		started: time.Now(),
	}
	if !p.enabled {
		return p
	}
	p.stopCh = make(chan struct{})
	p.doneCh = make(chan struct{})
	go p.loop()
	return p
}

// OnProgress updates the live spinner state from an engine ProgressEvent.
func (p *cliProgress) OnProgress(ev engine.ProgressEvent) {
	if p == nil || !p.enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ev.Total > 0 {
		p.total = ev.Total
	}
	if ev.Completed > p.done {
		p.done = ev.Completed
	}
	switch ev.Kind {
	case engine.ProgressEntryStarted:
		if ev.EntryName != "" {
			p.current = ev.EntryName
		} else if ev.EntryID != "" {
			p.current = ev.EntryID
		}
	case engine.ProgressEntryCompleted, engine.ProgressEntrySkipped, engine.ProgressEntryFailed:
		if ev.EntryName != "" && p.current == ev.EntryName {
			p.current = ""
		} else if ev.EntryID != "" && p.current == ev.EntryID {
			p.current = ""
		}
	}
}

// Stop halts the spinner goroutine and clears the transient progress line.
func (p *cliProgress) Stop() {
	if p == nil || !p.enabled {
		return
	}
	p.stopOnce.Do(func() {
		close(p.stopCh)
		<-p.doneCh
	})
}

func (p *cliProgress) loop() {
	defer close(p.doneCh)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	p.draw()
	for {
		select {
		case <-p.stopCh:
			p.clear()
			return
		case <-ticker.C:
			p.draw()
		}
	}
}

func (p *cliProgress) draw() {
	p.mu.Lock()
	frame := spinnerFrames[p.frame%len(spinnerFrames)]
	p.frame++
	total := p.total
	done := p.done
	cur := p.current
	elapsed := time.Since(p.started)
	p.drawn = true
	p.mu.Unlock()

	line := p.formatLine(frame, done, total, cur, elapsed)
	_, _ = fmt.Fprintf(p.w, "\r\x1b[2K%s", line)
}

func (p *cliProgress) clear() {
	p.mu.Lock()
	wasDrawn := p.drawn
	p.drawn = false
	p.mu.Unlock()
	if wasDrawn {
		_, _ = io.WriteString(p.w, "\r\x1b[2K")
	}
}

func (p *cliProgress) formatLine(frame string, done, total int, cur string, elapsed time.Duration) string {
	var b strings.Builder
	if p.color {
		b.WriteString("\x1b[38;5;81m")
		b.WriteString(frame)
		b.WriteString("\x1b[0m ")
	} else {
		b.WriteString(frame)
		b.WriteByte(' ')
	}
	b.WriteString(p.label)
	if total > 0 {
		shown := done
		if shown < total && cur != "" {
			shown++
		}
		fmt.Fprintf(&b, " [%d/%d]", shown, total)
	}
	if cur != "" {
		cur = truncateRunes(cur, 36)
		b.WriteString(" · ")
		b.WriteString(cur)
	}
	if elapsed >= 500*time.Millisecond {
		if d := formatShortDuration(elapsed); d != "" {
			if p.color {
				fmt.Fprintf(&b, " \x1b[38;5;244m%s\x1b[0m", d)
			} else {
				fmt.Fprintf(&b, " %s", d)
			}
		}
	}
	return b.String()
}
