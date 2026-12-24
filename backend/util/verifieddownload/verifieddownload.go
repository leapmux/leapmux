// Package verifieddownload fetches a file over HTTPS whose size and SHA-256
// the caller knows in advance, and hands it over only when both match.
//
// The SSH Worker's release download and the Worker's browser install share
// it, so the checks that make a download safe to execute live in one place:
// HTTPS only (redirects included), a size cap enforced before and while the
// body is read, and a digest computed over the stream. It also retries a
// failure that another attempt may not meet, such as a dropped connection,
// so that one such failure does not fail a download of hundreds of MB.
package verifieddownload

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/bits"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/quartz"
)

// Spec states what a download must be: its HTTPS URL, its exact size in
// bytes, and the lowercase hex SHA-256 of its bytes.
type Spec struct {
	URL    string
	Size   int64
	SHA256 string
}

const (
	// MaxAttempts caps the attempts of one Fetch.
	MaxAttempts = 4
	// FirstRetryDelay is the wait before the second attempt; each later
	// wait is twice the one before.
	FirstRetryDelay = time.Second
	// RetryTimerTag tags the timer of a wait between attempts, for a test's
	// trap.
	RetryTimerTag = "verifieddownload-retry"
	// copyBufferBytes is the size of the buffer that a body is read through.
	copyBufferBytes = 32 << 10
)

// ErrorKind classifies a download that Fetch refused.
type ErrorKind int

const (
	// ErrorSizeOutOfRange is a Spec whose size is zero or negative.
	ErrorSizeOutOfRange ErrorKind = iota + 1
	// ErrorHTTPStatus is a response whose status is neither 200 nor, for a
	// resumed attempt, 206.
	ErrorHTTPStatus
	// ErrorTooLarge is a response that is longer than Spec.Size, by its
	// Content-Length, its Content-Range, or its body.
	ErrorTooLarge
	// ErrorTruncated is a body that ended before Spec.Size bytes, or a server
	// that states a smaller file.
	ErrorTruncated
	// ErrorDigestMismatch is a body whose SHA-256 is not Spec.SHA256.
	ErrorDigestMismatch
)

// Error is a download that Fetch refused. Message is a phrase that states
// what failed and identifies no subject, such as "truncated: expected 10
// bytes, got 9", so that each caller can describe the download in its own
// words.
type Error struct {
	Kind    ErrorKind
	Message string
}

func (e *Error) Error() string { return e.Message }

func refusef(kind ErrorKind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// transientError marks a failure that another attempt may not meet: a
// connection that failed or dropped, a server error (5xx), or a body that
// ended early. Every other failure is final: a size or a digest that does not
// match, another status, a refused redirect, a certificate that does not
// verify, or a file that cannot be written.
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// redirectError is a redirect that the client refused.
type redirectError struct{ err error }

func (e *redirectError) Error() string { return e.err.Error() }
func (e *redirectError) Unwrap() error { return e.err }

// RequireHTTPS refuses a URL that does not parse, or whose scheme is not
// https, or that has no host.
func RequireHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid release URL %q: %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return fmt.Errorf("release URL %q must use https://", raw)
	}
	return nil
}

// Fetch downloads spec.URL into a new temporary file inside tempDir. It
// returns that file, open and positioned at offset 0, only when it holds
// exactly spec.Size bytes whose SHA-256 is spec.SHA256. On any failure it
// closes and removes the file. The caller closes and removes the file it
// returns.
//
// A nil client selects http.DefaultClient. Fetch copies the client and
// refuses every redirect to a URL that RequireHTTPS refuses.
//
// When onProgress is not nil, it receives the percentage of Spec.Size that
// the file holds, each time it increases. A retry that starts from the first
// byte reports again only when it passes the last reported percentage.
//
// A transient failure (transientError) starts another attempt, up to
// MaxAttempts, after a wait of FirstRetryDelay that doubles each time. An
// attempt after the first asks for the bytes that the file lacks, with a
// Range request, and starts again from the first byte when the server sends
// the whole file instead. The digest covers the whole file either way. When
// every attempt failed, the error is the last attempt's.
func Fetch(ctx context.Context, client *http.Client, spec Spec, tempDir string, onProgress func(percent int32)) (*os.File, error) {
	return fetch(ctx, client, spec, tempDir, onProgress, quartz.NewReal())
}

func fetch(ctx context.Context, client *http.Client, spec Spec, tempDir string, onProgress func(int32), clock quartz.Clock) (*os.File, error) {
	if spec.Size <= 0 {
		return nil, refusef(ErrorSizeOutOfRange, "size %d is outside the allowed range (at least 1 byte)", spec.Size)
	}
	if err := RequireHTTPS(spec.URL); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(tempDir, ".download-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary file: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	d := &download{spec: spec, client: HTTPSOnlyClient(client), file: file, hasher: sha256.New(), onProgress: onProgress}
	delay := FirstRetryDelay
	for attempt := 1; ; attempt++ {
		err := d.attempt(ctx)
		if err == nil {
			break
		}
		var transient *transientError
		if !errors.As(err, &transient) {
			return nil, err
		}
		if attempt == MaxAttempts {
			return nil, fmt.Errorf("%w (after %d attempts)", transient.err, attempt)
		}
		if err := wait(ctx, clock, delay); err != nil {
			return nil, err
		}
		delay *= 2
	}
	want := strings.ToLower(spec.SHA256)
	if got := hex.EncodeToString(d.hasher.Sum(nil)); got != want {
		return nil, refusef(ErrorDigestMismatch, "SHA-256 mismatch: expected %s, got %s", want, got)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind the download: %w", err)
	}
	keep = true
	return file, nil
}

// wait waits for delay on clock, or until ctx ends.
func wait(ctx context.Context, clock quartz.Clock, delay time.Duration) error {
	timer := clock.NewTimer(delay, RetryTimerTag)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// download is the state of one Fetch across its attempts: the file and the
// digest of the bytes that it holds, and the validator that a resumed
// attempt sends, so that a server whose file changed sends the whole new
// file instead of the rest of it.
type download struct {
	spec       Spec
	client     *http.Client
	file       *os.File
	hasher     hash.Hash
	written    int64
	validator  string
	onProgress func(percent int32)
	reported   int32
}

// attempt runs one request and appends its body to the file. It returns nil
// once the file holds spec.Size bytes.
func (d *download) attempt(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.spec.URL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resuming := d.written > 0
	if resuming {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(d.written, 10)+"-")
		if d.validator != "" {
			req.Header.Set("If-Range", d.validator)
		}
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return requestFailure(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusPartialContent && resuming:
		if err := d.checkRange(resp); err != nil {
			return err
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && resuming:
		return d.restartLater(refusef(ErrorHTTPStatus, "HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusOK:
		// A server that cannot resume, or whose file changed, sends the whole
		// file again.
		if err := d.restart(); err != nil {
			return err
		}
		if resp.ContentLength > d.spec.Size {
			return refusef(ErrorTooLarge, "exceeds declared size (%d > %d bytes)", resp.ContentLength, d.spec.Size)
		}
		if resp.ContentLength >= 0 && resp.ContentLength < d.spec.Size {
			return refusef(ErrorTruncated, "truncated: expected %d bytes, got %d", d.spec.Size, resp.ContentLength)
		}
		d.validator = validatorOf(resp)
	case resp.StatusCode >= http.StatusInternalServerError:
		return &transientError{refusef(ErrorHTTPStatus, "HTTP %d", resp.StatusCode)}
	default:
		return refusef(ErrorHTTPStatus, "HTTP %d", resp.StatusCode)
	}
	return d.copyBody(ctx, resp.Body)
}

// requestFailure classifies a request that got no response.
func requestFailure(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var redirect *redirectError
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &redirect) || errors.As(err, &certificate) {
		return err
	}
	return &transientError{err}
}

// checkRange accepts a 206 that sends the rest of the file, from the first
// byte that the file lacks through the last byte. A range that does not parse,
// starts elsewhere, or stops short makes the next attempt start again from the
// first byte; a server that states another size of the file fails the download.
func (d *download) checkRange(resp *http.Response) error {
	header := resp.Header.Get("Content-Range")
	start, end, total, ok := parseContentRange(header)
	if !ok {
		return d.restartLater(fmt.Errorf("HTTP 206 with the range %q, which does not parse", header))
	}
	switch {
	case total > d.spec.Size:
		return refusef(ErrorTooLarge, "exceeds declared size (%d > %d bytes)", total, d.spec.Size)
	case total < d.spec.Size:
		return refusef(ErrorTruncated, "truncated: expected %d bytes, got %d", d.spec.Size, total)
	case end < start || end >= total || start != d.written || end != total-1:
		return d.restartLater(fmt.Errorf("HTTP 206 with the range %q, not bytes %d-%d", header, d.written, total-1))
	}
	remaining := d.spec.Size - d.written
	if resp.ContentLength > remaining {
		return refusef(ErrorTooLarge, "exceeds remaining size (%d > %d bytes)", resp.ContentLength, remaining)
	}
	if resp.ContentLength >= 0 && resp.ContentLength < remaining {
		return d.restartLater(fmt.Errorf("HTTP 206 with Content-Length %d, expected %d remaining bytes", resp.ContentLength, remaining))
	}
	return nil
}

// parseContentRange parses a strict RFC 9110 byte Content-Range header of the
// form "bytes <start>-<end>/<total>" with non-negative decimal integers and no
// trailing text.
func parseContentRange(header string) (start, end, total int64, ok bool) {
	rest, hasPrefix := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !hasPrefix {
		return 0, 0, 0, false
	}
	rangePart, totalPart, hasSlash := strings.Cut(rest, "/")
	if !hasSlash {
		return 0, 0, 0, false
	}
	startPart, endPart, hasDash := strings.Cut(rangePart, "-")
	if !hasDash {
		return 0, 0, 0, false
	}
	start, err1 := parseStrictNonNegInt64(startPart)
	end, err2 := parseStrictNonNegInt64(endPart)
	total, err3 := parseStrictNonNegInt64(totalPart)
	if err1 != nil || err2 != nil || err3 != nil || total <= 0 {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

func parseStrictNonNegInt64(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit")
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

// restartLater empties the file, so the next attempt asks for the whole
// file, and makes err a transient failure.
func (d *download) restartLater(err error) error {
	if restartErr := d.restart(); restartErr != nil {
		return restartErr
	}
	return &transientError{err}
}

// restart empties the file and its digest.
func (d *download) restart() error {
	if d.written == 0 {
		return nil
	}
	if err := d.file.Truncate(0); err != nil {
		return fmt.Errorf("empty the download for a new attempt: %w", err)
	}
	if _, err := d.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("empty the download for a new attempt: %w", err)
	}
	d.hasher.Reset()
	d.written = 0
	d.validator = ""
	return nil
}

// copyBody appends a body to the file, up to spec.Size bytes, and reports
// the progress. A body that ends early, or whose read fails, is transient;
// a body longer than spec.Size and a failed write are final.
func (d *download) copyBody(ctx context.Context, body io.Reader) error {
	buf := make([]byte, copyBufferBytes)
	for {
		remaining := d.spec.Size - d.written
		readBuffer := buf
		if remaining < int64(len(buf)) {
			readBuffer = buf[:remaining+1]
		}
		n, readErr := body.Read(readBuffer)
		if n > 0 {
			if int64(n) > remaining {
				return refusef(ErrorTooLarge, "exceeds declared size (%d bytes)", d.spec.Size)
			}
			if _, err := d.file.Write(buf[:n]); err != nil {
				return fmt.Errorf("write the download: %w", err)
			}
			d.hasher.Write(buf[:n])
			d.written += int64(n)
			d.report()
		}
		switch {
		case errors.Is(readErr, io.EOF):
			if d.written < d.spec.Size {
				return &transientError{refusef(ErrorTruncated, "truncated: expected %d bytes, got %d", d.spec.Size, d.written)}
			}
			return nil
		case readErr != nil:
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			return &transientError{fmt.Errorf("read body: %w", readErr)}
		}
	}
}

// report sends the percentage of spec.Size that the file holds, when it
// passed the last one that it sent.
func (d *download) report() {
	if d.onProgress == nil {
		return
	}
	percent := percentOf(d.written, d.spec.Size)
	if percent > d.reported {
		d.reported = percent
		d.onProgress(percent)
	}
}

// percentOf computes floor(done*100/total) in [0, 100] without int64 overflow.
func percentOf(done, total int64) int32 {
	if done <= 0 || total <= 0 {
		return 0
	}
	if done >= total {
		return 100
	}
	hi, lo := bits.Mul64(uint64(done), 100)
	pct, _ := bits.Div64(hi, lo, uint64(total))
	return int32(min(100, pct))
}

// validatorOf is the validator of a response that an If-Range sends back: a
// strong ETag, else Last-Modified; empty when the response has neither, and
// a resumed attempt then trusts the server's file to be the same one.
func validatorOf(resp *http.Response) string {
	if etag := resp.Header.Get("ETag"); etag != "" && !strings.HasPrefix(etag, "W/") {
		return etag
	}
	return resp.Header.Get("Last-Modified")
}

// HTTPSOnlyClient returns a copy of client that refuses a redirect to a URL
// that RequireHTTPS refuses, and keeps the client's own redirect policy after
// that check. A nil client starts from http.DefaultClient.
//
// When the underlying CheckRedirect returns http.ErrUseLastResponse, it is
// returned unwrapped so net/http's identity check continues to return the 3xx
// response. Every other refusal of a redirect is wrapped as final so Fetch
// does not retry it.
func HTTPSOnlyClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient //nolint:forbidigo // The context of Fetch sets the limit, and the clone below protects the shared client.
	}
	clone := *client
	previous := client.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := RequireHTTPS(req.URL.String()); err != nil {
			return &redirectError{fmt.Errorf("redirect refused: %w", err)}
		}
		if previous != nil {
			if err := previous(req, via); err != nil {
				if errors.Is(err, http.ErrUseLastResponse) {
					return http.ErrUseLastResponse
				}
				return &redirectError{err}
			}
			return nil
		}
		if len(via) >= 10 {
			return &redirectError{errors.New("stopped after 10 redirects")}
		}
		return nil
	}
	return &clone
}
