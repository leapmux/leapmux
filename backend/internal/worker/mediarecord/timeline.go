package mediarecord

import (
	"bytes"
	"io"
	"os"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	timelineFileName = "timeline.jsonl"
	redactedToken    = "[redacted]"
	// maxTimelineTextBytes caps each text field of an entry.
	maxTimelineTextBytes = 1 << 10
)

func isSensitiveActionKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "type", "fill", "insert_text", "clipboard_write", "clipboard", "password", "private_entry", "secret":
		return true
	default:
		return false
	}
}

func capTimelineText(text string) string {
	return validate.TruncateToBytes(validate.WireString(text), maxTimelineTextBytes)
}

// RedactTimelineEvent returns the copy of ev that a recording stores. An action
// that enters text keeps its kind and its numbers only, because every other field can
// hold that text. For any other event with redacted set, the label stays, so the
// caller must put no secret in it.
func RedactTimelineEvent(ev *leapmuxv1.MediaTimelineEvent) *leapmuxv1.MediaTimelineEvent {
	kind := capTimelineText(ev.GetKind())
	label, detail := capTimelineText(ev.GetLabel()), capTimelineText(ev.GetDetail())
	entersText := isSensitiveActionKind(ev.GetKind())
	redacted := ev.GetRedacted() || entersText
	if entersText || (redacted && label == "") {
		label = kind
	}
	if redacted && detail != "" {
		detail = redactedToken
	}
	return &leapmuxv1.MediaTimelineEvent{
		OffsetMs:       max(int64(0), ev.GetOffsetMs()),
		Kind:           kind,
		Label:          label,
		Detail:         detail,
		X:              ev.X,
		Y:              ev.Y,
		Redacted:       redacted,
		ChangedPercent: ev.GetChangedPercent(),
		ChangedArea:    ev.GetChangedArea(),
	}
}

// encodeTimelineEvent gives the line of the timeline file for ev, without its
// secrets.
func encodeTimelineEvent(ev *leapmuxv1.MediaTimelineEvent) ([]byte, error) {
	line, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(RedactTimelineEvent(ev))
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

// readTimeline reads the events in the first size bytes of the timeline file at
// path. It skips a line that a crash left incomplete.
func readTimeline(path string, size int64) ([]*leapmuxv1.MediaTimelineEvent, error) {
	if size == 0 {
		return nil, nil
	}
	f, err := os.Open(path) // #nosec G304 -- validated recording directory
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, size))
	if err != nil {
		return nil, err
	}
	var events []*leapmuxv1.MediaTimelineEvent
	for line := range bytes.Lines(raw) {
		ev := &leapmuxv1.MediaTimelineEvent{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(line, ev); err != nil {
			continue
		}
		events = append(events, ev)
	}
	return events, nil
}
