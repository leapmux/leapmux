package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
)

// mirror receives a copy of each record that the process logger writes to
// standard error. It is nil when there is no copy.
var mirror atomic.Pointer[slog.Handler]

// SetMirror makes Setup copy each record of the process logger to w, one JSON
// object per line, beside standard error. The next Setup applies the change,
// and each later Setup keeps it. A nil w ends the copy.
//
// The copy is a file that a user can send to somebody else. It therefore holds
// no ConsoleOnly text, and no record below INFO at any log level: a debug record
// can contain a whole request, with the text of a message. The copy states each
// time in UTC.
func SetMirror(w io.Writer) {
	if w == nil {
		mirror.Store(nil)
		return
	}
	var handler slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{ReplaceAttr: mirrorAttr})
	mirror.Store(&handler)
}

// ConsoleOnly is text that another program wrote and that can quote a
// conversation, such as the standard error of an agent. Standard error shows
// it. The mirror holds only its length.
type ConsoleOnly string

func mirrorAttr(groups []string, attr slog.Attr) slog.Attr {
	if text, ok := attr.Value.Any().(ConsoleOnly); ok {
		attr.Value = slog.StringValue(fmt.Sprintf("omitted (%d bytes)", len(text)))
	}
	if len(groups) == 0 && attr.Key == slog.TimeKey && attr.Value.Kind() == slog.KindTime {
		attr.Value = slog.TimeValue(attr.Value.Time().UTC())
	}
	return attr
}

// mirroredHandler sends each record to standard error and to the mirror. The
// log level of standard error applies to both.
//
// slog.NewMultiHandler does not fit. It asks each handler again whether the
// level is enabled, so it drops the records that InfoAlways must write.
type mirroredHandler struct {
	console slog.Handler
	mirror  slog.Handler
}

func (h mirroredHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.console.Enabled(ctx, level)
}

// Handle writes to both handlers, also when one of them fails: a launcher that
// ended closes standard error, and a full disk stops the mirror.
func (h mirroredHandler) Handle(ctx context.Context, record slog.Record) error {
	err := h.console.Handle(ctx, record.Clone())
	if record.Level < slog.LevelInfo {
		return err
	}
	return errors.Join(err, h.mirror.Handle(ctx, record.Clone()))
}

func (h mirroredHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return mirroredHandler{console: h.console.WithAttrs(attrs), mirror: h.mirror.WithAttrs(attrs)}
}

func (h mirroredHandler) WithGroup(name string) slog.Handler {
	return mirroredHandler{console: h.console.WithGroup(name), mirror: h.mirror.WithGroup(name)}
}
