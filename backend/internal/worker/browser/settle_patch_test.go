package browser

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// stillFixture is a liveFixture with a viewer that wants still patches and takes each
// frame at once. captures counts the captures for a still.
func stillFixture(t *testing.T, tabID string) (l *liveFixture, clock *quartz.Mock, captures func() int) {
	t.Helper()
	clock = testutil.NewQuartzMock(t)
	l = newLiveFixture(t, clock, tabID)
	still := patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	v := l.watch(true, jpegCodec)
	go func() {
		for frame := range v.Frames() {
			v.Ack(FrameSeq(frame))
		}
	}()
	return l, clock, func() int { return l.server.called("Page.captureScreenshot") }
}

func TestAPageThatRepaintsAtIntervalsSoonGetsNoStills(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-caret")
	for blink := range 20 {
		l.push("caret " + strconv.Itoa(blink))
		runClock(t, clock, 500*time.Millisecond)
	}
	assert.Equal(t, 2, captures(), "a still for each blink costs more than the pictures, and delays each click")
	runClock(t, clock, time.Second)
	assert.Equal(t, 3, captures(), "the page that stays gets its still")

	runClock(t, clock, 5*time.Second)
	l.push("a later change")
	runClock(t, clock, settlePatchDelay)
	assert.Equal(t, 4, captures(), "a quiet page gets the next still after the short delay again")
}

func TestThePausesBetweenStillsHaveALimit(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-slow-clock")
	// Each change comes less than maxSettlePatchDelay after a still.
	for change := range 10 {
		l.push("time " + strconv.Itoa(change))
		runClock(t, clock, maxSettlePatchDelay)
		require.Equal(t, change+1, captures())
	}
}

// The capture is the cost of a still, also when the page changes during it.
func TestAPageThatChangesDuringEachCaptureGetsThemLessOften(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-busy")
	still := patchPNG(t)
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		l.emitSizedFrame(defaultViewportWidth, defaultViewportHeight, []byte("change "+strconv.Itoa(l.sentFrames())))
		l.waitHandled()
		return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
	})
	l.push("the first picture")
	runClock(t, clock, 10*time.Second)
	// The delays are 0.15 s, 0.3 s, 0.6 s, 1.2 s, and then 2 s each.
	assert.Equal(t, 7, captures())
}

func TestAStillWaitsForTheEndOfThePointerInput(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-hover")
	l.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	move := func(x float64) {
		require.NoError(t, l.s.dispatchInput(t.Context(), "viewer", []*leapmuxv1.BrowserInputEvent{{Event: &leapmuxv1.BrowserInputEvent_Mouse{
			Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE, X: x, Y: 10},
		}}}))
	}
	move(10)
	l.push("the hover style")
	runClock(t, clock, 400*time.Millisecond)
	assert.Zero(t, captures(), "a click that follows the move must not wait for a capture")
	move(11)
	runClock(t, clock, pointerRestDelay-time.Millisecond)
	assert.Zero(t, captures())
	runClock(t, clock, time.Millisecond)
	assert.Equal(t, 1, captures())
}

// An action of an agent can hold the layout longer than pointerRestDelay, such as a drag.
func TestAStillWaitsAfterALongPointerActionToo(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-drag")
	unlock, err := l.p.lockLayout(t.Context())
	require.NoError(t, err)
	runClock(t, clock, time.Second)
	l.push("the drag")
	unlock()
	runClock(t, clock, pointerRestDelay-time.Millisecond)
	assert.Zero(t, captures(), "the next action follows the release")
	runClock(t, clock, time.Millisecond)
	assert.Equal(t, 1, captures())
}

// A static page sends no picture that would schedule another still, so a failed capture
// must not leave it blurred.
func TestAStillWhoseCaptureFailedGetsOneMoreTry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		title    string
		failures int
		stills   int
	}{
		{"the second capture succeeds", 1, 1},
		{"each capture fails", 10, 0},
	} {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			l := newLiveFixture(t, clock, "tab-failed-still")
			still := patchPNG(t)
			captures := 0
			l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
				captures++
				if captures <= tc.failures {
					return nil, errors.New("the capture failed")
				}
				return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
			})
			v := l.watch(true, jpegCodec)
			stills := 0
			receive := func() {
				for {
					select {
					case frame := <-v.Frames():
						if frame.GetPacket().GetStillPatch() != nil {
							stills++
						}
						v.Ack(FrameSeq(frame))
					default:
						return
					}
				}
			}
			l.push("a static page")
			receive()
			runClock(t, clock, settlePatchDelay)
			require.Equal(t, 1, captures)
			runClock(t, clock, maxSettlePatchDelay-time.Millisecond)
			assert.Equal(t, 1, captures, "the second try waits, because a busy browser needs the time")
			runClock(t, clock, time.Millisecond)
			assert.Equal(t, 2, captures)
			runClock(t, clock, time.Minute)
			receive()
			assert.Equal(t, 2, captures, "no third try")
			assert.Equal(t, tc.stills, stills)
		})
	}
}

// The Hub sizes its memory for the video after the limit of a still.
func TestAStillWhosePNGIsTooLargeIsAJPEG(t *testing.T) {
	t.Parallel()
	const (
		limit = channelwire.MaxStillPictureBytes
		png   = leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_PNG
		jpeg  = leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG
	)
	for _, tc := range []struct {
		title     string
		png, jpeg int
		sent      leapmuxv1.StillImageFormat
		sentBytes int
		asked     []string
	}{
		{"a PNG below the limit", limit - 1, 1000, png, limit - 1, []string{"png"}},
		{"a PNG of the limit", limit, limit - 1, jpeg, limit - 1, []string{"png", "jpeg"}},
		{"both of the limit", limit, limit, 0, 0, []string{"png", "jpeg"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			l := newLiveFixture(t, clock, "tab-large-still")
			header := patchPNG(t)
			var asked []string
			l.server.hook("Page.captureScreenshot", func(raw json.RawMessage) (any, error) {
				var params cdppage.CaptureScreenshotParams
				if err := json.Unmarshal(raw, &params); err != nil {
					return nil, err
				}
				asked = append(asked, params.Format.String())
				still := make([]byte, tc.png)
				if params.Format == cdppage.CaptureScreenshotFormatJpeg {
					still = make([]byte, tc.jpeg)
					assert.Equal(t, stillJPEGQuality, *params.Quality)
				}
				copy(still, header)
				return map[string]any{"data": base64.StdEncoding.EncodeToString(still)}, nil
			})
			v := l.watch(true, jpegCodec)
			l.push("a page with photos")
			v.Ack(FrameSeq(nextFrame(t, v)))
			runClock(t, clock, time.Minute)
			if tc.sentBytes > 0 {
				still := nextFrame(t, v).GetPacket().GetStillPatch()
				assert.Equal(t, tc.sent, still.GetFormat())
				assert.Len(t, still.GetImage(), tc.sentBytes)
			} else {
				requireNoFrame(t, v)
			}
			assert.Equal(t, tc.asked, asked, "a further capture would have the same size")
		})
	}
}

func TestAPictureAfterAFailedStillCancelsTheSecondTry(t *testing.T) {
	t.Parallel()
	l, clock, captures := stillFixture(t, "tab-failed-then-changed")
	good := patchPNG(t)
	failed := false
	l.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		if !failed {
			failed = true
			return nil, errors.New("the capture failed")
		}
		return map[string]any{"data": base64.StdEncoding.EncodeToString(good)}, nil
	})
	l.push("the first picture")
	runClock(t, clock, settlePatchDelay)
	require.Equal(t, 1, captures())
	l.push("a change")
	runClock(t, clock, time.Minute)
	assert.Equal(t, 2, captures(), "only the still of the new picture")
}
