package cli

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/leapmux/leapmux/util/termsanitize"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Spinner renders a single-line animated wait indicator on stderr when stderr is
// an interactive TTY, output is in non-quiet text mode, and the environment is
// not marked non-interactive (CI, LEAPMUX_CONTROL_NO_PROMPT, or a coding agent).
// Otherwise it is a no-op so stdout/stderr stay clean.
type Spinner struct {
	w       io.Writer
	active  bool
	started time.Time

	mu      sync.Mutex
	label   string
	stopped bool
	done    chan struct{}
	closed  chan struct{}
}

// StartSpinner begins a live progress spinner on p.Err when appropriate.
// Always call Stop before printing the final stdout result.
func StartSpinner(p *Printer, label string) *Spinner {
	s := &Spinner{}
	if p == nil || p.Err == nil || p.Format != FormatText || NonInteractiveReason() != "" || !isTerminalWriter(p.Err) || !ColorEnabled(p.Err, p.Color) {
		return s
	}
	s.w = p.Err
	s.active = true
	s.label = termsanitize.SingleLine(label)
	s.started = time.Now()
	s.done = make(chan struct{})
	s.closed = make(chan struct{})
	go s.run()
	return s
}

// Update changes the status label shown beside the spinner.
func (s *Spinner) Update(label string) {
	if s == nil || !s.active {
		return
	}
	clean := termsanitize.SingleLine(label)
	s.mu.Lock()
	s.label = clean
	s.mu.Unlock()
}

// Stop stops the spinner and erases its line from stderr before returning.
func (s *Spinner) Stop() {
	if s == nil || !s.active {
		return
	}
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.done)
	}
	s.mu.Unlock()
	<-s.closed
}

func (s *Spinner) run() {
	defer close(s.closed)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	frame := 0
	render := func() {
		s.mu.Lock()
		label := s.label
		s.mu.Unlock()
		elapsed := time.Since(s.started).Truncate(time.Second)
		line := fmt.Sprintf("%s %s (%s)", spinnerFrames[frame%len(spinnerFrames)], label, elapsed)
		if width := TerminalWidth(s.w); width > 4 {
			line = truncateTo(line, width-1)
		}
		_, _ = fmt.Fprintf(s.w, "\r\x1b[2K%s", line)
		frame++
	}
	render()
	for {
		select {
		case <-s.done:
			_, _ = fmt.Fprint(s.w, "\r\x1b[2K")
			return
		case <-ticker.C:
			render()
		}
	}
}
