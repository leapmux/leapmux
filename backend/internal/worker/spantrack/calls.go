package spantrack

import "sync/atomic"

// Call is one run of a tool call. A model can give a later call the ID of an earlier one, so the ID alone does not
// identify a run.
type Call struct {
	row     atomic.Int64
	unclear atomic.Bool
}

// MarkUnclear records that the program announced the call again with other arguments. Nobody can tell another form of
// the call from a second call with the same ID, so the row says nothing certain any more.
func (c *Call) MarkUnclear() {
	if c != nil {
		c.unclear.Store(true)
	}
}

// IsUnclear reports whether the call can be one of several calls (MarkUnclear).
func (c *Call) IsUnclear() bool { return c != nil && c.unclear.Load() }

// SetRow records the sequence of the stored row that opened the call.
func (c *Call) SetRow(seq int64) {
	if c != nil {
		c.row.Store(seq)
	}
}

// Row returns the sequence of the row that opened the call, or 0 while that row is not stored.
func (c *Call) Row() int64 {
	if c == nil {
		return 0
	}
	return c.row.Load()
}

// BeginCall records that a call with this ID starts. It takes the place of an earlier call with the ID. The row of the
// call can still wait in an output queue, so the caller records it later with SetRow.
//
// A call is not a span. A spawn is a call without a span, and a row that waits changes no span yet.
func (t *SpanTracker) BeginCall(id string) *Call {
	if t == nil || id == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.calls == nil {
		t.calls = make(map[string]*Call)
	}
	call := &Call{}
	t.calls[id] = call
	return call
}

// EndCall records that the call with this ID ended.
func (t *SpanTracker) EndCall(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.calls, id)
}

// RunningCall returns the call that runs with this ID, or nil when no such call runs, also when an earlier call had the
// ID.
func (t *SpanTracker) RunningCall(id string) *Call {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls[id]
}
