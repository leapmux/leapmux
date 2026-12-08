package browser

import (
	"context"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// effectsQuiet ends the wait for an action's effects once this long
	// passes with no new request.
	effectsQuiet = 300 * time.Millisecond
	// effectsLimit ends the wait for an action's effects in any case.
	effectsLimit = 2 * time.Second
)

// effectsMark is what a page looked like before an action, to tell what the
// action caused.
type effectsMark struct {
	console     uint64
	network     uint64
	navigations uint64
	url         string
	pages       map[string]bool
	dialog      *leapmuxv1.BrowserDialog
}

func (p *Page) markEffects() effectsMark {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	mark := effectsMark{
		console:     p.console.lastSeq(),
		network:     p.network.lastSeq(),
		navigations: p.navigations,
		url:         p.url,
		pages:       make(map[string]bool, len(p.s.pages)),
		dialog:      p.dialog,
	}
	for id, page := range p.s.pages {
		if !page.preparing {
			mark.pages[id] = true
		}
	}
	return mark
}

// settleEffects waits until 300 ms pass with no new request, 2 s pass in
// total, or a navigation that the action started reaches DOMContentLoaded,
// and then reports what the action caused.
func (s *Session) settleEffects(ctx context.Context, p *Page, mark effectsMark) *leapmuxv1.BrowserEffects {
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	limit := s.m.clock.NewTimer(effectsLimit, "browser", "effects")
	defer limit.Stop()
	quiet := s.m.clock.NewTimer(effectsQuiet, "browser", "effects-quiet")
	defer quiet.Stop()
	lastRequest := mark.network
wait:
	for {
		s.mu.Lock()
		done := p.stopped || (p.navigations > mark.navigations && p.lifecycle["DOMContentLoaded"])
		s.mu.Unlock()
		if done {
			break
		}
		select {
		case <-changes:
		case <-p.ctx.Done():
			break wait
		case <-quiet.C:
			s.mu.Lock()
			now := p.network.lastSeq()
			s.mu.Unlock()
			if now == lastRequest {
				break wait
			}
			lastRequest = now
			quiet.Reset(effectsQuiet, "browser", "effects-quiet")
		case <-limit.C:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	return s.collectEffects(p, mark)
}

// collectEffects reports what changed since mark.
func (s *Session) collectEffects(p *Page, mark effectsMark) *leapmuxv1.BrowserEffects {
	s.mu.Lock()
	defer s.mu.Unlock()
	effects := &leapmuxv1.BrowserEffects{Navigated: p.navigations > mark.navigations || p.url != mark.url}
	for _, page := range s.readyPagesLocked() {
		if !mark.pages[page.id] {
			effects.OpenedPageIds = append(effects.OpenedPageIds, page.id)
		}
	}
	if p.dialog != nil && p.dialog != mark.dialog {
		effects.Dialog = proto.CloneOf(p.dialog)
	}
	for _, entry := range p.console.since(mark.console) {
		if entry.GetLevel() == leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR {
			effects.Errors = append(effects.Errors, proto.CloneOf(entry))
		}
	}
	for _, entry := range p.network.since(mark.network) {
		if entry.failed() {
			effects.FailedRequests = append(effects.FailedRequests, proto.CloneOf(entry.entry))
		}
	}
	return effects
}

// sleep waits for d on the clock, or until ctx ends.
func sleep(ctx context.Context, clock quartz.Clock, d time.Duration, tags ...string) error {
	timer := clock.NewTimer(d, tags...)
	defer timer.Stop(tags...)
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
