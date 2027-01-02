package mediarecord

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func timelineOf(t *testing.T, store *Recorder, rec *Recording) []*leapmuxv1.MediaTimelineEvent {
	t.Helper()
	res, err := store.ReadRecording(t.Context(), BrowserKind, rec.tab.id, withTimeline(videoBytes(rec.ID(), 0)))
	require.NoError(t, err)
	return res.GetTimeline()
}

func TestATimelineEntryKeepsEachField(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	assert.Empty(t, timelineOf(t, store, rec))
	entry := &leapmuxv1.MediaTimelineEvent{
		OffsetMs: 1_200, Kind: "agent_action", Label: "click", Detail: "button \"Save\"\n", X: new(0.0), Y: new(0.25),
		ChangedPercent: 0.25, ChangedArea: &leapmuxv1.MediaPictureArea{X: 0.1, Y: 0.2, Width: 0.3, Height: 0.4},
	}
	store.AppendTimeline(rec, entry)
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "error", Detail: "second"})
	check := func(store *Recorder, when string) {
		events := timelineOf(t, store, rec)
		require.Len(t, events, 2, when)
		assert.True(t, proto.Equal(entry, events[0]), "%s: %v", when, events[0])
		assert.Equal(t, "second", events[1].GetDetail(), when)
	}
	check(store, "while the recording runs")
	// The Worker ends without a stop.
	crashed := NewRecorder(Config{RootDir: root, Clock: clock})
	crashed.Load(t.Context())
	check(crashed, "after a crash")
	store.Stop(rec, "")
	check(store, "after the stop")
}

func TestTheTimelineStoresNoTextThatAnActionEntered(t *testing.T) {
	t.Parallel()
	const secret = "hunter2"
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: " Fill", Label: "Fill " + secret, Detail: secret})
	raw, err := os.ReadFile(filepath.Join(rec.Dir(), timelineFileName))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), secret)
	events := timelineOf(t, store, rec)
	require.Len(t, events, 1)
	assert.True(t, events[0].GetRedacted())
	assert.Equal(t, " Fill", events[0].GetLabel())
}

func TestARedactedTimelineEntryKeepsTheLabelOfItsCaller(t *testing.T) {
	t.Parallel()
	ev := RedactTimelineEvent(&leapmuxv1.MediaTimelineEvent{Kind: "private_entry_start", Label: "Private Entry", Detail: "anything", Redacted: true})
	assert.Equal(t, "Private Entry", ev.GetLabel())
	assert.Equal(t, redactedToken, ev.GetDetail())
	assert.Equal(t, "press", RedactTimelineEvent(&leapmuxv1.MediaTimelineEvent{Kind: "press", Redacted: true}).GetLabel())
}

func TestALongTimelineEntryStaysReadable(t *testing.T) {
	t.Parallel()
	store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
	rec := startVideo(t, store, "tab")
	long := strings.Repeat("é", 1<<20)
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: long, Label: "bad \xff byte", Detail: "x" + long})
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "next"})

	events := timelineOf(t, store, rec)
	require.Len(t, events, 2)
	for _, text := range []string{events[0].GetKind(), events[0].GetDetail()} {
		assert.LessOrEqual(t, len(text), maxTimelineTextBytes)
		assert.Greater(t, len(text), maxTimelineTextBytes-utf8.UTFMax)
		assert.True(t, utf8.ValidString(text), "the cut splits no character")
	}
	assert.Equal(t, "bad  byte", events[0].GetLabel())
	assert.Equal(t, "next", events[1].GetLabel())
}

func TestATornTimelineLineHidesNoOtherEntry(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	store := NewRecorder(Config{RootDir: root, Clock: clock})
	rec := startVideo(t, store, "tab")
	store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "complete"})
	store.Stop(rec, "")
	path := filepath.Join(rec.Dir(), timelineFileName)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	raw = append(raw, `{"kind":"agent_action","detail":"`+strings.Repeat("x", 2<<20)...)
	require.NoError(t, os.WriteFile(path, raw, 0o600))

	reopened := NewRecorder(Config{RootDir: root, Clock: clock})
	reopened.Load(t.Context())
	events := timelineOf(t, reopened, rec)
	require.Len(t, events, 1)
	assert.Equal(t, "complete", events[0].GetLabel())
}

func TestATimelineStaysWithinTheQuota(t *testing.T) {
	t.Parallel()
	const quota = 2_000
	store := NewRecorder(Config{RootDir: t.TempDir(), Quota: quota, Clock: testutil.NewQuartzMock(t)})
	old, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "old"})
	require.NoError(t, err)
	store.AppendMJPEGFrame(old, make([]byte, 1_000), 0)
	store.Stop(old, "")
	var reasons []string
	rec, err := store.Start(StartOptions{Kind: BrowserKind, TabID: "tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4, OnStop: func(reason string) {
		reasons = append(reasons, reason)
	}})
	require.NoError(t, err)
	for range 200 {
		store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "click"})
	}
	assert.Empty(t, store.List(BrowserKind, "old"), "an entry evicts like every other write")
	assert.False(t, store.IsRunning(rec))
	require.Len(t, reasons, 1)
	assert.Contains(t, reasons[0], "take all of their")
	// The stop adds the end time to meta.json, without a check of the quota.
	const endTime = int64(len(`,"end_unix_ms":1700000000000`))
	assert.LessOrEqual(t, store.totalBytes(), quota+endTime)
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes())
	assert.NotEmpty(t, timelineOf(t, store, rec))
}

func TestAnEntryForARecordingThatGoesAwayChargesNothing(t *testing.T) {
	t.Parallel()
	for range 20 {
		store := NewRecorder(Config{RootDir: t.TempDir(), Clock: testutil.NewQuartzMock(t)})
		rec := startVideo(t, store, "tab")
		appending := finished(func() {
			for range 20 {
				store.AppendTimeline(rec, &leapmuxv1.MediaTimelineEvent{Kind: "agent_action", Label: "click"})
			}
		})
		store.ForgetTab(BrowserKind, "tab")
		testutil.Receive(t, appending, "the entries")
		assert.Zero(t, store.totalBytes())
		assert.NoDirExists(t, rec.Dir())
	}
}
