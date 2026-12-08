package verifieddownload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	stdlog "log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// requireNoFiles asserts that Fetch left nothing behind in dir.
func requireNoFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "a refused download must leave no file behind")
}

func requireKind(t *testing.T, err error, kind ErrorKind) {
	t.Helper()
	var dlErr *Error
	require.ErrorAs(t, err, &dlErr)
	assert.Equal(t, kind, dlErr.Kind, "message: %s", dlErr.Message)
}

// chunked writes body without a Content-Length by flushing between two
// writes, so the client reads resp.ContentLength as -1.
func chunked(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		half := len(body) / 2
		_, _ = w.Write(body[:half])
		w.(http.Flusher).Flush()
		_, _ = w.Write(body[half:])
	}
}

// dropAfter answers with the whole body's Content-Length, sends its first n
// bytes, and drops the connection, as a network that fails mid-download does.
func dropAfter(w http.ResponseWriter, body []byte, n int) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body[:n])
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

// requestLog records the Range and If-Range of each request that a server
// receives.
type requestLog struct {
	mu       sync.Mutex
	ranges   []string
	ifRanges []string
}

func (l *requestLog) record(r *http.Request) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ranges = append(l.ranges, r.Header.Get("Range"))
	l.ifRanges = append(l.ifRanges, r.Header.Get("If-Range"))
	return len(l.ranges)
}

func (l *requestLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.ranges)
}

// fetchWithWaits runs Fetch on a mock clock, lets waits waits between
// attempts pass, and returns Fetch's file, the length of each wait, and
// Fetch's error. A Fetch that does not end after them fails the test.
func fetchWithWaits(t *testing.T, client *http.Client, spec Spec, dir string, onProgress func(int32), waits int) (*os.File, []time.Duration, error) {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	trap := clock.Trap().NewTimer(RetryTimerTag)
	defer trap.Close()
	type result struct {
		file *os.File
		err  error
	}
	done := make(chan result, 1)
	go func() {
		file, err := fetch(t.Context(), client, spec, dir, onProgress, clock)
		done <- result{file, err}
	}()
	var delays []time.Duration
	for range waits {
		delay := testutil.WaitForTimer(t, ctx, trap)
		delays = append(delays, delay)
		clock.Advance(delay).MustWait(ctx)
	}
	select {
	case r := <-done:
		if r.file != nil {
			t.Cleanup(func() { _ = r.file.Close() })
		}
		return r.file, delays, r.err
	case <-ctx.Done():
		t.Fatalf("Fetch did not end after %d waits", waits)
		return nil, nil, nil
	}
}

// fetchOnce runs Fetch on a mock clock whose waits never pass: a Fetch that
// tried another attempt would wait until the test's deadline instead of
// returning.
func fetchOnce(t *testing.T, client *http.Client, spec Spec, dir string) (*os.File, error) {
	t.Helper()
	file, err := fetch(testutil.DeadlineContext(t), client, spec, dir, nil, testutil.NewQuartzMock(t))
	if file != nil {
		t.Cleanup(func() { _ = file.Close() })
	}
	return file, err
}

// requireContent asserts that file holds want from its start.
func requireContent(t *testing.T, file *os.File, want []byte) {
	t.Helper()
	got, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestFetchReturnsTheVerifiedFileAtOffsetZero(t *testing.T) {
	t.Parallel()
	body := payload(64 * 1024)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	file, err := Fetch(t.Context(), srv.Client(), Spec{URL: srv.URL + "/a.zip", Size: int64(len(body)), SHA256: digest(body)}, dir, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	pos, err := file.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	assert.Zero(t, pos)
	requireContent(t, file, body)
	assert.Equal(t, dir, filepath.Dir(file.Name()))
}

func TestFetchAcceptsAnUppercaseDigest(t *testing.T) {
	t.Parallel()
	body := payload(100)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	upper := strings.ToUpper(digest(body))
	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: upper}, t.TempDir())
	require.NoError(t, err)
}

func TestFetchRefusesAContentLengthAboveTheSizeBeforeReading(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(1000))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload(10))
		w.(http.Flusher).Flush()
		// A Fetch that read the body would block here until the test ends.
		<-release
	}))
	t.Cleanup(srv.Close)
	// Cleanups run last first: the handler is released before Close waits
	// for it.
	t.Cleanup(func() { close(release) })
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 999, SHA256: digest(nil)}, dir)
	requireKind(t, err, ErrorTooLarge)
	assert.Contains(t, err.Error(), "exceeds declared size (1000 > 999 bytes)")
	requireNoFiles(t, dir)
}

func TestFetchRefusesAContentLengthBelowTheSizeWithNoRetry(t *testing.T) {
	t.Parallel()
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		_, _ = w.Write(payload(99))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: digest(payload(100))}, dir)
	requireKind(t, err, ErrorTruncated)
	assert.Contains(t, err.Error(), "truncated: expected 100 bytes, got 99")
	assert.Equal(t, 1, log.count(), "a size that the server states is no failure that another attempt fixes")
	requireNoFiles(t, dir)
}

func TestFetchReadsOnlyOneBytePastTheDeclaredSizeWithoutAContentLength(t *testing.T) {
	t.Parallel()
	const size = 100
	data := payload(copyBufferBytes * 2)
	body := bytes.NewReader(data)
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(body), Request: req}, nil
	})}
	dir := t.TempDir()

	_, err := fetchOnce(t, client, Spec{URL: "https://example.invalid/archive", Size: size, SHA256: digest(data[:size])}, dir)
	requireKind(t, err, ErrorTooLarge)
	assert.Equal(t, size+1, len(data)-body.Len())
	requireNoFiles(t, dir)
}

func TestFetchLimitsReadsToTheRemainingSizeWhenResuming(t *testing.T) {
	t.Parallel()
	const size, firstAttemptSize = 100, 90
	data := payload(copyBufferBytes * 2)
	for _, tc := range []struct {
		name          string
		contentLength int64
		bytesRead     int
	}{
		{
			name:          "unknown length allows one byte past the remaining size",
			contentLength: -1,
			bytesRead:     size - firstAttemptSize + 1,
		},
		{
			name:          "declared length above the remaining size reads no bytes",
			contentLength: size - firstAttemptSize + 1,
			bytesRead:     0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			excess := bytes.NewReader(data[firstAttemptSize:])
			var ranges []string
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				ranges = append(ranges, req.Header.Get("Range"))
				if len(ranges) == 1 {
					body := io.MultiReader(bytes.NewReader(data[:firstAttemptSize]), iotest.ErrReader(io.ErrUnexpectedEOF))
					return &http.Response{StatusCode: http.StatusOK, ContentLength: size, Body: io.NopCloser(body)}, nil
				}
				return &http.Response{
					StatusCode: http.StatusPartialContent, ContentLength: tc.contentLength, Body: io.NopCloser(excess),
					Header: http.Header{"Content-Range": {"bytes 90-99/100"}},
				}, nil
			})}
			dir := t.TempDir()

			_, _, err := fetchWithWaits(t, client, Spec{URL: "https://example.invalid/archive", Size: size, SHA256: digest(data[:size])}, dir, nil, 1)
			requireKind(t, err, ErrorTooLarge)
			assert.Equal(t, tc.bytesRead, len(data)-firstAttemptSize-excess.Len())
			assert.Equal(t, []string{"", "bytes=90-"}, ranges)
			requireNoFiles(t, dir)
		})
	}
}

// A body that ends early with no Content-Length may be a dropped connection,
// so each attempt reads it again; the last attempt's error stands.
func TestFetchRefusesABodyOneByteShorterAfterEveryAttempt(t *testing.T) {
	t.Parallel()
	body := payload(99)
	srv := httptest.NewTLSServer(chunked(body))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: digest(payload(100))}, dir, nil, MaxAttempts-1)
	requireKind(t, err, ErrorTruncated)
	assert.Contains(t, err.Error(), "truncated: expected 100 bytes, got 99")
	assert.Contains(t, err.Error(), "(after 4 attempts)")
	assert.Equal(t, []time.Duration{FirstRetryDelay, 2 * FirstRetryDelay, 4 * FirstRetryDelay}, waits)
	requireNoFiles(t, dir)
}

func TestFetchRefusesAWrongDigestWithNoRetry(t *testing.T) {
	t.Parallel()
	body := payload(100)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: digest([]byte("other"))}, dir)
	requireKind(t, err, ErrorDigestMismatch)
	assert.Contains(t, err.Error(), "SHA-256 mismatch")
	assert.Equal(t, 1, log.count(), "a wrong digest is never fetched again")
	requireNoFiles(t, dir)
}

func TestFetchRefusesAClientErrorWithNoRetry(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests} {
		var log requestLog
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			w.WriteHeader(status)
		}))
		dir := t.TempDir()

		_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir)
		requireKind(t, err, ErrorHTTPStatus)
		assert.Equal(t, "HTTP "+strconv.Itoa(status), err.Error())
		assert.Equal(t, 1, log.count(), "HTTP %d is never fetched again", status)
		requireNoFiles(t, dir)
		srv.Close()
	}
}

func TestFetchRefusesASizeOfZeroOrBelow(t *testing.T) {
	t.Parallel()
	for _, size := range []int64{0, -1} {
		_, err := Fetch(t.Context(), nil, Spec{URL: "https://example.invalid/a", Size: size}, t.TempDir(), nil)
		requireKind(t, err, ErrorSizeOutOfRange)
	}
}

func TestFetchRefusesPlainHTTP(t *testing.T) {
	t.Parallel()
	var used atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { used.Store(true) }))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https://")
	assert.False(t, used.Load(), "an http:// URL must be refused before any request")
	requireNoFiles(t, dir)
}

func TestFetchRefusesARedirectToPlainHTTPWithNoRetry(t *testing.T) {
	t.Parallel()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte{0}) }))
	t.Cleanup(plain.Close)
	var log requestLog
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	t.Cleanup(tlsSrv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, tlsSrv.Client(), Spec{URL: tlsSrv.URL, Size: 1, SHA256: digest([]byte{0})}, dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect refused")
	assert.Equal(t, 1, log.count())
	requireNoFiles(t, dir)
}

func TestFetchKeepsTheClientsOwnRedirectPolicy(t *testing.T) {
	t.Parallel()
	body := payload(10)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(target.Close)
	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)
	client := redirector.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("caller refuses redirects") }

	_, err := fetchOnce(t, client, Spec{URL: redirector.URL, Size: 10, SHA256: digest(body)}, t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "caller refuses redirects")
}

func TestFetchReturnsTheContextErrorWhenCancelledDuringTheBody(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	started := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload(10))
		w.(http.Flusher).Flush()
		close(started)
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()

	_, err := fetch(ctx, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: digest(payload(100))}, dir, nil, testutil.NewQuartzMock(t))
	require.ErrorIs(t, err, context.Canceled)
	requireNoFiles(t, dir)
}

func TestFetchReturnsTheContextErrorWhenCancelledBetweenAttempts(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	deadline := testutil.DeadlineContext(t)
	trap := clock.Trap().NewTimer(RetryTimerTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := fetch(ctx, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir, nil, clock)
		done <- err
	}()
	assert.Equal(t, FirstRetryDelay, testutil.WaitForTimer(t, deadline, trap))
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-deadline.Done():
		t.Fatal("Fetch did not end when its context ended during a wait")
	}
	requireNoFiles(t, dir)
}

func TestFetchReportsProgressThatOnlyIncreasesToOneHundred(t *testing.T) {
	t.Parallel()
	body := payload(256 * 1024)
	srv := httptest.NewTLSServer(chunked(body))
	t.Cleanup(srv.Close)

	var seen []int32
	_, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), func(p int32) { seen = append(seen, p) }, 0)
	require.NoError(t, err)
	requireRisingTo100(t, seen)
}

func requireRisingTo100(t *testing.T, seen []int32) {
	t.Helper()
	require.NotEmpty(t, seen)
	for i := 1; i < len(seen); i++ {
		assert.Greater(t, seen[i], seen[i-1], "progress never goes back: %v", seen)
	}
	assert.Equal(t, int32(100), seen[len(seen)-1])
}

// A connection that drops halfway costs one wait, and the next attempt asks
// for the rest of the file only, with the validator of the first response.
func TestFetchResumesAfterADroppedConnection(t *testing.T) {
	t.Parallel()
	body := payload(64 * 1024)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if log.record(r) == 1 {
			dropAfter(w, body, len(body)/2)
		}
		http.ServeContent(w, r, "a.zip", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	var seen []int32
	file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, dir, func(p int32) { seen = append(seen, p) }, 1)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Equal(t, []time.Duration{FirstRetryDelay}, waits)
	assert.Equal(t, []string{"", "bytes=" + strconv.Itoa(len(body)/2) + "-"}, log.ranges, "the second attempt asks for the rest")
	assert.Equal(t, []string{"", `"v1"`}, log.ifRanges)
	requireRisingTo100(t, seen)
	assert.Contains(t, seen, int32(50), "the first attempt's half counts")
}

// A server that cannot resume sends the whole file again: the file starts
// again from its first byte, and the progress waits until it passes the
// first attempt's.
func TestFetchStartsAgainWhenTheServerCannotResume(t *testing.T) {
	t.Parallel()
	body := payload(64 * 1024)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if log.record(r) == 1 {
			dropAfter(w, body, len(body)/2)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	var seen []int32
	file, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), func(p int32) { seen = append(seen, p) }, 1)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Equal(t, 2, log.count())
	requireRisingTo100(t, seen)
}

// A 206 that starts at another byte than the one that the file lacks makes
// the next attempt ask for the whole file.
func TestFetchStartsAgainAfterARangeThatDoesNotContinue(t *testing.T) {
	t.Parallel()
	body := payload(1000)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch log.record(r) {
		case 1:
			dropAfter(w, body, 400)
		case 2:
			w.Header().Set("Content-Range", "bytes 100-999/1000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[100:])
		default:
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(srv.Close)

	file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 2)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Len(t, waits, 2)
	assert.Equal(t, []string{"", "bytes=400-", ""}, log.ranges, "the third attempt asks for the whole file")
}

// A 206 that states another size of the file is a size that does not match:
// no attempt fixes it.
func TestFetchRefusesARangeOfAnotherSizeWithNoRetry(t *testing.T) {
	t.Parallel()
	body := payload(1000)
	for _, tc := range []struct {
		total int
		kind  ErrorKind
	}{{2000, ErrorTooLarge}, {900, ErrorTruncated}} {
		var log requestLog
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if log.record(r) == 1 {
				dropAfter(w, body, 400)
			}
			w.Header().Set("Content-Range", "bytes 400-999/"+strconv.Itoa(tc.total))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[400:])
		}))
		dir := t.TempDir()

		_, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, dir, nil, 1)
		requireKind(t, err, tc.kind)
		assert.Equal(t, 2, log.count(), "the range of a file of %d bytes is never fetched again", tc.total)
		requireNoFiles(t, dir)
		srv.Close()
	}
}

func TestFetchRetriesAServerErrorWithABackoff(t *testing.T) {
	t.Parallel()
	body := payload(100)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if log.record(r) < MaxAttempts {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, MaxAttempts-1)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Equal(t, []time.Duration{FirstRetryDelay, 2 * FirstRetryDelay, 4 * FirstRetryDelay}, waits)
	assert.Equal(t, MaxAttempts, log.count())
}

func TestFetchGivesUpAfterTheLastAttempt(t *testing.T) {
	t.Parallel()
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir, nil, MaxAttempts-1)
	requireKind(t, err, ErrorHTTPStatus)
	assert.Equal(t, "HTTP 503 (after 4 attempts)", err.Error())
	assert.Equal(t, MaxAttempts, log.count())
	requireNoFiles(t, dir)
}

// A server that refuses the connection is a failure that another attempt may
// not meet.
func TestFetchRetriesARefusedConnection(t *testing.T) {
	t.Parallel()
	body := payload(100)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	var dials atomic.Int32
	client := srv.Client()
	transport := client.Transport.(*http.Transport).Clone()
	dial := transport.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return nil, errors.New("connect: connection refused")
		}
		return dial(ctx, network, address)
	}
	client.Transport = transport

	file, waits, err := fetchWithWaits(t, client, Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 1)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Equal(t, []time.Duration{FirstRetryDelay}, waits)
}

func TestRequireHTTPS(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"https://example.com/a.zip", "HTTPS://EXAMPLE.COM", "https://127.0.0.1:8443/x?y=1"} {
		assert.NoError(t, RequireHTTPS(raw), raw)
	}
	for raw, want := range map[string]string{
		"":                       "must use https://",
		"http://example.com/a":   "must use https://",
		"ftp://example.com/a":    "must use https://",
		"https://":               "must use https://",
		"https:///no-host":       "must use https://",
		"example.com/a.zip":      "must use https://",
		"https://example.com:x/": "invalid release URL",
		"://no-scheme":           "invalid release URL",
	} {
		err := RequireHTTPS(raw)
		require.Error(t, err, "%q", raw)
		assert.Contains(t, err.Error(), want, "%q", raw)
	}
}

// With a nil client, Fetch uses http.DefaultClient, which does not trust
// the test server's certificate. A certificate that does not verify is final:
// another attempt meets it again.
func TestFetchRefusesAnUntrustedCertificateWithNoRetry(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	// The refused handshakes are expected; the server's log of them is noise.
	srv.Config.ErrorLog = stdlog.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, nil, Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir)
	var certificate *tls.CertificateVerificationError
	require.ErrorAs(t, err, &certificate, "a retry would wait on the mock clock until the deadline instead")
	assert.Zero(t, requests.Load(), "no request passes a handshake that failed")
	requireNoFiles(t, dir)
}

// A client with no redirect policy of its own gets Go's: at most ten
// redirects. The refusal is final.
func TestFetchStopsAfterTenRedirectsWithNoRetry(t *testing.T) {
	t.Parallel()
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/hop"+strconv.Itoa(log.record(r)), http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stopped after 10 redirects")
	assert.Equal(t, 10, log.count(), "the first request and nine redirects, then the tenth redirect is refused")
	requireNoFiles(t, dir)
}

// A redirect to another HTTPS URL is followed, and Fetch leaves the caller's
// client as it found it.
func TestFetchFollowsAnHTTPSRedirectAndLeavesTheClientUnchanged(t *testing.T) {
	t.Parallel()
	body := payload(10)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(target.Close)
	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/a.zip", http.StatusFound)
	}))
	t.Cleanup(redirector.Close)
	client := redirector.Client()
	require.Nil(t, client.CheckRedirect)

	file, err := fetchOnce(t, client, Spec{URL: redirector.URL, Size: 10, SHA256: digest(body)}, t.TempDir())
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Nil(t, client.CheckRedirect, "Fetch must not change the caller's client")
}

// A resumed attempt sends back the validator of the first response: a strong
// ETag, else Last-Modified. A weak ETag is no validator for If-Range.
func TestFetchSendsTheValidatorOfTheFirstResponse(t *testing.T) {
	t.Parallel()
	const lastModified = "Wed, 21 Oct 2026 07:28:00 GMT"
	for name, tc := range map[string]struct {
		etag, lastModified string
		wantIfRange        string
	}{
		"a strong ETag":                 {etag: `"v1"`, lastModified: lastModified, wantIfRange: `"v1"`},
		"a weak ETag and Last-Modified": {etag: `W/"v1"`, lastModified: lastModified, wantIfRange: lastModified},
		"Last-Modified alone":           {lastModified: lastModified, wantIfRange: lastModified},
		"a weak ETag alone":             {etag: `W/"v1"`},
		"no validator":                  {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := payload(1000)
			var log requestLog
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if log.record(r) == 1 {
					if tc.etag != "" {
						w.Header().Set("ETag", tc.etag)
					}
					if tc.lastModified != "" {
						w.Header().Set("Last-Modified", tc.lastModified)
					}
					dropAfter(w, body, 400)
				}
				w.Header().Set("Content-Range", "bytes 400-999/1000")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(body[400:])
			}))
			t.Cleanup(srv.Close)

			file, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 1)
			require.NoError(t, err)
			requireContent(t, file, body)
			assert.Equal(t, []string{"", "bytes=400-"}, log.ranges)
			assert.Equal(t, []string{"", tc.wantIfRange}, log.ifRanges)
		})
	}
}

// A 206 whose Content-Range does not parse makes the next attempt ask for the
// whole file.
func TestFetchStartsAgainAfterARangeThatDoesNotParse(t *testing.T) {
	t.Parallel()
	body := payload(1000)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch log.record(r) {
		case 1:
			dropAfter(w, body, 400)
		case 2:
			w.Header().Set("Content-Range", "pages 400-999/1000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[400:])
		default:
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(srv.Close)

	file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 2)
	require.NoError(t, err)
	requireContent(t, file, body)
	assert.Equal(t, []time.Duration{FirstRetryDelay, 2 * FirstRetryDelay}, waits)
	assert.Equal(t, []string{"", "bytes=400-", ""}, log.ranges, "the third attempt asks for the whole file")
}

// A 416 Range Not Satisfiable on a resumed attempt restarts the download from
// byte 0 on the next attempt instead of failing permanently. On an initial
// (non-resumed) request, 416 remains a final refusal.
func TestFetchRestartsFromByteZeroOnHTTP416WhenResuming(t *testing.T) {
	t.Parallel()

	t.Run("resuming restarts from byte zero", func(t *testing.T) {
		t.Parallel()
		body := payload(1000)
		var log requestLog
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch log.record(r) {
			case 1:
				dropAfter(w, body, 400)
			case 2:
				w.Header().Set("Content-Range", "bytes */1000")
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			default:
				_, _ = w.Write(body)
			}
		}))
		t.Cleanup(srv.Close)

		file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 2)
		require.NoError(t, err)
		requireContent(t, file, body)
		assert.Equal(t, []time.Duration{FirstRetryDelay, 2 * FirstRetryDelay}, waits)
		assert.Equal(t, []string{"", "bytes=400-", ""}, log.ranges)
	})

	t.Run("initial request 416 fails without retry", func(t *testing.T) {
		t.Parallel()
		var log requestLog
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}))
		t.Cleanup(srv.Close)
		dir := t.TempDir()

		_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 10, SHA256: digest(payload(10))}, dir)
		requireKind(t, err, ErrorHTTPStatus)
		assert.Equal(t, "HTTP 416", err.Error())
		assert.Equal(t, 1, log.count())
		requireNoFiles(t, dir)
	})
}

// Strict Content-Range validation rejects inverted ranges, end >= total,
// sub-ranges that stop before total-1, and trailing garbage, restarting from
// byte 0 instead of reading a mismatched partial body.
func TestFetchRestartsOnMalformedOrIncompleteContentRange(t *testing.T) {
	t.Parallel()
	body := payload(1000)
	for name, header := range map[string]string{
		"trailing garbage": "bytes 400-999/1000 trailing",
		"end before start": "bytes 400-300/1000",
		"end equals total": "bytes 400-1000/1000",
		"sub-range":        "bytes 400-799/1000",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log requestLog
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch log.record(r) {
				case 1:
					dropAfter(w, body, 400)
				case 2:
					w.Header().Set("Content-Range", header)
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(body[400:800])
				default:
					_, _ = w.Write(body)
				}
			}))
			t.Cleanup(srv.Close)

			file, waits, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, t.TempDir(), nil, 2)
			require.NoError(t, err)
			requireContent(t, file, body)
			assert.Len(t, waits, 2)
			assert.Equal(t, []string{"", "bytes=400-", ""}, log.ranges, "bad Content-Range must restart from byte 0")
		})
	}
}

// When the caller's CheckRedirect returns http.ErrUseLastResponse, httpsOnly
// must return http.ErrUseLastResponse unwrapped so net/http returns the 3xx
// response instead of failing Do with a wrapped error.
func TestHTTPSOnlyPreservesErrUseLastResponseIdentity(t *testing.T) {
	t.Parallel()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("final"))
	}))
	t.Cleanup(target.Close)
	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	base := redirector.Client()
	base.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	wrapped := HTTPSOnlyClient(base)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, redirector.URL, nil)
	require.NoError(t, err)
	resp, err := wrapped.Do(req)
	require.NoError(t, err, "net/http must recognize http.ErrUseLastResponse and return the 3xx response")
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusFound, resp.StatusCode)
}

func TestPercentOfLargeSizesDoesNotOverflow(t *testing.T) {
	t.Parallel()
	const evenMax = math.MaxInt64 - 1
	assert.Equal(t, int32(0), percentOf(0, math.MaxInt64))
	assert.Equal(t, int32(49), percentOf(math.MaxInt64/2, math.MaxInt64))
	assert.Equal(t, int32(50), percentOf(evenMax/2, evenMax))
	assert.Equal(t, int32(99), percentOf(math.MaxInt64-1, math.MaxInt64))
	assert.Equal(t, int32(100), percentOf(math.MaxInt64, math.MaxInt64))
}

// A 206 is an answer only to a Range request. A server that sends one to the
// first request answers something that Fetch did not ask.
func TestFetchRefusesPartialContentForTheFirstRequestWithNoRetry(t *testing.T) {
	t.Parallel()
	body := payload(100)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		w.Header().Set("Content-Range", "bytes 0-99/100")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 100, SHA256: digest(body)}, dir)
	requireKind(t, err, ErrorHTTPStatus)
	assert.Equal(t, "HTTP 206", err.Error())
	assert.Equal(t, 1, log.count())
	requireNoFiles(t, dir)
}

// The size cap counts the bytes of every attempt: a resumed body that sends
// more than the file lacks fails the download, although its Content-Range
// states the right size.
func TestFetchRefusesAResumedBodyLongerThanTheRestWithNoRetry(t *testing.T) {
	t.Parallel()
	body := payload(1000)
	var log requestLog
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if log.record(r) == 1 {
			dropAfter(w, body, 400)
		}
		w.Header().Set("Content-Range", "bytes 400-999/1000")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body[400:])
		_, _ = w.Write([]byte{0})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	_, _, err := fetchWithWaits(t, srv.Client(), Spec{URL: srv.URL, Size: int64(len(body)), SHA256: digest(body)}, dir, nil, 1)
	requireKind(t, err, ErrorTooLarge)
	assert.Equal(t, 2, log.count(), "a body longer than the file is never fetched again")
	requireNoFiles(t, dir)
}

func TestFetchFailsBeforeAnyRequestWhenTheTemporaryDirectoryIsMissing(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	t.Cleanup(srv.Close)

	_, err := fetchOnce(t, srv.Client(), Spec{URL: srv.URL, Size: 1, SHA256: digest([]byte{0})}, filepath.Join(t.TempDir(), "absent"))
	require.ErrorIs(t, err, fs.ErrNotExist)
	assert.Contains(t, err.Error(), "create temporary file")
	assert.Zero(t, requests.Load())
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
