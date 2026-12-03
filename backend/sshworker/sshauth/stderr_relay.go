package sshauth

import (
	"bytes"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/leapmux/leapmux/util/termsanitize"
)

const maxRemoteNoticeBytes = 4096

// PreAuthStderrRelay inspects pre-auth stderr bytes from ssh, strips ECMA-48
// escape sequences, control characters, and Unicode BiDi overrides, caps
// retained remote notice text at 4 KiB, detects `Permission denied` lines for
// PendingSaveTracker, and never writes any content to slog.
type PreAuthStderrRelay struct {
	mu                 sync.Mutex
	stopped            bool
	truncated          bool
	partial            bytes.Buffer
	notice             bytes.Buffer
	onPermissionDenied func()
}

// NewPreAuthStderrRelay creates a pre-auth stderr relay invoking
// onPermissionDenied whenever ssh emits a `Permission denied` line before
// authentication completes.
func NewPreAuthStderrRelay(onPermissionDenied func()) *PreAuthStderrRelay {
	return &PreAuthStderrRelay{
		onPermissionDenied: onPermissionDenied,
	}
}

// Write implements io.Writer so the relay can be attached directly to ssh's
// pre-auth stderr stream.
func (r *PreAuthStderrRelay) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var permDeniedCount int

	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return len(p), nil
	}
	for _, b := range p {
		if b == '\n' {
			if r.processLineLocked(r.partial.String()) {
				permDeniedCount++
			}
			r.partial.Reset()
			continue
		}
		// Prevent unlimited partial-line growth from hostile servers sending
		// megabytes without a newline.
		if r.partial.Len() < maxRemoteNoticeBytes*2 {
			r.partial.WriteByte(b)
		}
	}
	cb := r.onPermissionDenied
	r.mu.Unlock()

	if cb != nil {
		for range permDeniedCount {
			cb()
		}
	}
	return len(p), nil
}

// Stop stops relaying stderr once SSH authentication has succeeded and releases
// retained pre-auth notice buffers and callbacks.
func (r *PreAuthStderrRelay) Stop() {
	r.mu.Lock()
	r.stopped = true
	r.partial.Reset()
	r.notice.Reset()
	r.onPermissionDenied = nil
	r.mu.Unlock()
}

// Notice returns the sanitized accumulated pre-auth server notice (capped at
// 4 KiB). Any trailing incomplete line is sanitized without consuming it.
func (r *PreAuthStderrRelay) Notice() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := r.notice.String()
	if !r.truncated && r.partial.Len() > 0 && len(out) < maxRemoteNoticeBytes {
		tail := sanitizeNoticeLine(r.partial.String())
		if tail != "" && !isNoiseStderrLine(tail) {
			if out != "" {
				remaining := maxRemoteNoticeBytes - len(out) - 1
				if truncated := truncateUTF8(tail, remaining); truncated != "" {
					out += "\n" + truncated
				}
			} else {
				out = truncateUTF8(tail, maxRemoteNoticeBytes)
			}
		}
	}
	return strings.TrimSpace(out)
}

func (r *PreAuthStderrRelay) processLineLocked(rawLine string) bool {
	cleaned := sanitizeNoticeLine(rawLine)
	if cleaned == "" {
		return false
	}
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "permission denied") {
		return true
	}
	if isNoiseStderrLine(cleaned) {
		return false
	}
	if r.truncated || r.notice.Len() >= maxRemoteNoticeBytes {
		return false
	}
	if r.notice.Len() > 0 {
		remaining := maxRemoteNoticeBytes - r.notice.Len() - 1
		truncated := truncateUTF8(cleaned, remaining)
		if len(truncated) < len(cleaned) {
			r.truncated = true
		}
		if truncated == "" {
			return false
		}
		r.notice.WriteByte('\n')
		r.notice.WriteString(truncated)
		return false
	}
	truncated := truncateUTF8(cleaned, maxRemoteNoticeBytes)
	if len(truncated) < len(cleaned) {
		r.truncated = true
	}
	if truncated != "" {
		r.notice.WriteString(truncated)
	}
	return false
}

// truncateUTF8 trims s to at most maxBytes without splitting a multi-byte UTF-8
// rune so proto3 string fields remain valid UTF-8.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	i := 0
	for i < len(s) {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			return s[:i]
		}
		i += size
	}
	return s
}

func isNoiseStderrLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.HasPrefix(lower, "debug1:") ||
		strings.HasPrefix(lower, "debug2:") ||
		strings.HasPrefix(lower, "debug3:") ||
		strings.HasPrefix(lower, "authenticated to ") ||
		strings.HasPrefix(lower, "warning: permanently added ")
}

func sanitizeNoticeLine(raw string) string {
	return strings.TrimSpace(termsanitize.SingleLine(raw))
}
