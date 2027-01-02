package testutil

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// RunTogether runs count calls of run in goroutines that start at the same moment, and
// returns their joined errors. The test fails when a call does not return within a minute.
func RunTogether(t *testing.T, count int, run func(i int) error) error {
	t.Helper()
	errs := make([]error, count)
	start := make(chan struct{})
	var calls sync.WaitGroup
	for i := range count {
		calls.Go(func() {
			<-start
			errs[i] = run(i)
		})
	}
	close(start)
	ended := make(chan struct{})
	go func() {
		calls.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(time.Minute):
		t.Fatal("a concurrent call did not return within a minute")
	}
	return errors.Join(errs...)
}

// TrackPeak records one entry into a concurrent section and returns the exit.
//
// It answers the one question a concurrency-limit test asks: how many callers
// were inside the section at the same time. inFlight is the live count and peak
// is the high-water mark, both owned by the caller so a test can read either.
//
// Use it as the first line of the section:
//
//	defer TrackPeak(&f.inFlight, &f.peak)()
//
// The peak update is a compare-and-swap loop rather than a plain store, because
// two callers that enter together otherwise race and the LATER one can store the
// lower count -- which reports a peak below the overlap that actually happened,
// and that is the direction a limit test must never be wrong in.
func TrackPeak(inFlight, peak *atomic.Int32) func() {
	now := inFlight.Add(1)
	for {
		seen := peak.Load()
		if now <= seen || peak.CompareAndSwap(seen, now) {
			break
		}
	}
	return func() { inFlight.Add(-1) }
}

// AllGoroutineStacks returns the formatted stack traces of all live goroutines,
// growing the capture buffer until the full dump fits.
func AllGoroutineStacks() string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}
		buf = make([]byte, 2*len(buf))
	}
}
