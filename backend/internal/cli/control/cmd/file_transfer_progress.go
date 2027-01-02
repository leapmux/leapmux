package cmd

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	progressInitialDelay     = 3 * time.Second
	progressTTYInterval      = 200 * time.Millisecond
	progressNonTTYInterval   = 10 * time.Second
	transferProgressTimerTag = "file-transfer-progress"
)

// Tests override these hooks to drive transfer progress deterministically.
var (
	fileTransferClock       quartz.Clock
	fileTransferIsTTYWriter = func(w io.Writer) bool {
		f, ok := w.(*os.File)
		return ok && cli.IsTerminalFile(f) && cli.NonInteractiveReason() == ""
	}
)

func transferClock() quartz.Clock {
	if fileTransferClock != nil {
		return fileTransferClock
	}
	return quartz.NewReal()
}

type transferProgress struct {
	w       io.Writer
	verb    string
	total   int64
	tty     bool
	clock   quartz.Clock
	started time.Time
	active  bool

	bytes   atomic.Int64
	mu      sync.Mutex
	stopped bool
	done    chan struct{}
	closed  chan struct{}
}

func startTransferProgress(inv *cli.Invocation, verb string, total int64, clock quartz.Clock) *transferProgress {
	p := &transferProgress{}
	if inv == nil || inv.Printer == nil || inv.Printer.Err == nil || inv.Printer.Format == cli.FormatQuiet {
		return p
	}
	if clock == nil {
		clock = quartz.NewReal()
	}
	p.w = inv.Printer.Err
	p.verb = verb
	p.total = total
	p.tty = fileTransferIsTTYWriter(p.w)
	p.clock = clock
	p.started = clock.Now()
	p.active = true
	p.done = make(chan struct{})
	p.closed = make(chan struct{})
	initial := p.clock.NewTimer(progressInitialDelay, transferProgressTimerTag)
	go p.run(initial)
	return p
}

func (p *transferProgress) Add(n int64) {
	if p == nil || !p.active || n <= 0 {
		return
	}
	p.bytes.Add(n)
}

func (p *transferProgress) Stop() {
	if p == nil || !p.active {
		return
	}
	p.mu.Lock()
	if !p.stopped {
		p.stopped = true
		close(p.done)
	}
	p.mu.Unlock()
	<-p.closed
}

func (p *transferProgress) run(initial *quartz.Timer) {
	defer close(p.closed)
	defer initial.Stop()
	select {
	case <-p.done:
		return
	case <-initial.C:
	}

	printed := false
	render := func() {
		line := formatTransferProgress(p.verb, p.bytes.Load(), p.total, p.clock.Since(p.started))
		if p.tty {
			_, _ = fmt.Fprintf(p.w, "\r\x1b[2K%s", line)
		} else {
			_, _ = fmt.Fprintf(p.w, "%s\n", line)
		}
		printed = true
	}
	render()

	interval := progressNonTTYInterval
	if p.tty {
		interval = progressTTYInterval
	}
	for {
		timer := p.clock.NewTimer(interval, transferProgressTimerTag)
		select {
		case <-p.done:
			timer.Stop()
			if p.tty && printed {
				_, _ = fmt.Fprint(p.w, "\r\x1b[2K")
			}
			return
		case <-timer.C:
			render()
		}
	}
}

func formatTransferProgress(verb string, done, total int64, elapsed time.Duration) string {
	var rate float64
	if elapsed > 0 && done > 0 {
		rate = float64(done) / elapsed.Seconds()
	}
	if total > 0 {
		pct := min(int64(100), done*100/total)
		return fmt.Sprintf("%s %s / %s (%d%%, %s/s)", verb, formatByteCount(done), formatByteCount(total), pct, formatByteRate(rate))
	}
	return fmt.Sprintf("%s %s (%s/s)", verb, formatByteCount(done), formatByteRate(rate))
}

func formatByteCount(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatByteRate(bps float64) string {
	switch {
	case bps >= 1<<30:
		return fmt.Sprintf("%.1f GiB", bps/(1<<30))
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MiB", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.1f KiB", bps/(1<<10))
	default:
		return fmt.Sprintf("%.0f B", bps)
	}
}
