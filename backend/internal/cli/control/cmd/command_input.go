package cmd

import (
	"context"
	"io"
	"time"
)

// commandInput interrupts a pending pipe read without closing the caller's file.
func commandInput(ctx context.Context, input io.Reader) (io.Reader, func()) {
	if d, ok := input.(readDeadliner); ok && d.SetReadDeadline(time.Time{}) == nil {
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(done); _ = d.SetReadDeadline(time.Now()) })
		return input, func() {
			if !stop() {
				<-done
			}
			_ = d.SetReadDeadline(time.Time{})
		}
	}
	// A generic Reader has no cancellation API. Isolate its blocking read
	// from the command, so no RPC or staging file survives a cancelled read.
	r, w := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()) })
	go func() {
		_, err := io.Copy(w, input)
		_ = w.CloseWithError(err)
	}()
	return r, func() { stop(); _ = r.Close() }
}
