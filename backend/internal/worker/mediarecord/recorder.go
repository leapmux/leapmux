// Package mediarecord provides the unified Worker-wide recording store shared
// by Browser and Computer Use tabs. It supports explicit codec-aware formats:
//   - MEDIA_RECORDING_FORMAT_FMP4: crash-safe CMAF/fMP4 fragments + indexed stills
//   - MEDIA_RECORDING_FORMAT_MJPEG: full-cadence deduplicated JPEG frames (frames.bin)
//
// Both formats share one 500 MB Worker-wide quota, user-vs-agent eviction policy,
// active-reader pinning (`readers > 0`), and redacted JSONL action timelines.
package mediarecord

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	// DefaultQuotaBytes is the default 500 MB Worker-wide recording quota.
	DefaultQuotaBytes int64 = 500_000_000

	framesFileName = "frames.bin"
	videoFileName  = "video.mp4"
	stillsDirName  = "stills"
	metaFileName   = "meta.json"

	frameHeaderSize = 12

	DefaultChunkMaxBytes = 1 << 20
	MaxChunkMaxBytes     = 4 << 20
	DefaultStillLimit    = 30
	MaxStillLimit        = 120
	MaxStillReadBytes    = 8 << 20
	DefaultDecodeFPS     = 15
	MaxDecodeFPS         = 30
	scanFramesBufSize    = 4096

	starterUser  = "user"
	starterAgent = "agent"

	formatTokenFMP4  = "fmp4"
	formatTokenMJPEG = "mjpeg"
)

// Domain errors mapped by callers to Connect/gRPC status codes.
type ArgumentError struct{ Message string }

func (e *ArgumentError) Error() string { return e.Message }

type NotFoundError struct{ Message string }

func (e *NotFoundError) Error() string { return e.Message }

type UnavailableError struct{ Message string }

func (e *UnavailableError) Error() string { return e.Message }

type FailedPreconditionError struct{ Message string }

func (e *FailedPreconditionError) Error() string { return e.Message }

// DecodedFrame is a single JPEG/PNG frame decoded from an fMP4 recording by a companion.
type DecodedFrame struct {
	OffsetMs  int64
	MediaType string
	Image     []byte
}

// CompanionDecoder optionally decodes exact frames or paced fallback frames from
// an FMP4 recording via the leapmux-computer-use companion.
type CompanionDecoder interface {
	Available() bool
	// DecodeFrames decodes at most maxFrames pictures at or after startOffsetMs,
	// which are 1/targetFPS apart or more. A targetFPS of 0 decodes the one picture
	// that starts at startOffsetMs. For a paced decode, the recorder passes the start of
	// a picture, because a decoder finds none after the last one. The recorder reads
	// the end of the video and the next offset from the file.
	//
	// The recorder returns err unchanged, and its callers know only the error types of
	// this package and the errors of a context. So an implementation translates its own
	// errors: UnavailableError when no companion answers, NotFoundError for a missing
	// picture, and ArgumentError or FailedPreconditionError for a refused request. An
	// error of any other type counts as a defect of the Worker.
	DecodeFrames(ctx context.Context, videoPath string, startOffsetMs int64, maxFrames int32, targetFPS int32) ([]DecodedFrame, error)
}

// Meta is persisted as meta.json in each recording directory.
type Meta struct {
	Starter     string `json:"starter"`
	AgentTabID  string `json:"agent_tab_id,omitempty"`
	StartUnixMs int64  `json:"start_unix_ms"`
	EndUnixMs   int64  `json:"end_unix_ms,omitempty"`
	Format      string `json:"format,omitempty"`
}

func validateRead(read *leapmuxv1.MediaRecordingRead) error {
	message := ""
	switch {
	case !tabcreation.ValidTabID(read.GetRecordingId()):
		message = fmt.Sprintf("%q is not a recording id", read.GetRecordingId())
	case read.GetRange() == nil:
		message = "the range is missing: give video, stills, or decoded"
	case max(read.GetStills().GetLimit(), read.GetDecoded().GetLimit()) > MaxStillLimit:
		message = fmt.Sprintf("limit must be at most %d", MaxStillLimit)
	case read.GetDecoded().GetFromOffsetMs() < 0:
		message = "from_offset_ms must not be negative"
	default:
		return nil
	}
	return &ArgumentError{Message: message}
}

// Recording is a handle to a single active or finished recording.
type Recording struct {
	tab        recordingTab
	id, dir    string
	byUser     bool
	agentTabID string
	format     leapmuxv1.MediaRecordingFormat
	// start is the time at which the recording can get its first picture. Begin can move it
	// while another goroutine reads it.
	start atomic.Int64
	end   int64
	order uint64

	// MJPEG fields
	offsets         []int64
	frameTimesMs    []int64
	framesBytes     int64
	framesFileBytes int64

	// FMP4 fields
	muxer          *FMP4Muxer
	videoFile      *os.File
	videoBytes     int64
	videoFileBytes int64
	// storedSamples counts the samples in the video file.
	storedSamples int
	lastStored    storedSample
	lastSampleAt  time.Time
	idleFlush     *quartz.Timer
	stills        []storedStill
	stillsBytes   int64

	// Common fields
	durationMs    int64
	metaBytes     int64
	timelineBytes int64
	// timelineUnsynced means that a crash of the host can lose the newest entries.
	timelineUnsynced bool
	running          bool
	closedTab        bool
	deleting         bool
	readers          int

	timelineFile *os.File
	framesFile   *os.File
	lastHash     [sha256.Size]byte
	onStop       func(reason string)
}

// storedSample is the last sample in the video file. It lasts until endMs, and
// endLastStoredLocked corrects that when the next picture arrives. The zero value
// means that no sample is stored.
type storedSample struct {
	offsetMs, endMs int64
	// durationAt is the position of its duration in the file.
	durationAt int64
}

func (r *Recording) ID() string         { return r.id }
func (r *Recording) Dir() string        { return r.dir }
func (r *Recording) ByUser() bool       { return r.byUser }
func (r *Recording) StartUnixMs() int64 { return r.start.Load() }

func (r *Recording) sizeLocked() int64 {
	return r.metaBytes + r.timelineBytes + r.framesFileBytes + r.videoFileBytes + r.stillsBytes
}

// sampleCountLocked counts the video samples, also the ones that the muxer still
// holds.
func (r *Recording) sampleCountLocked() int {
	if r.muxer == nil {
		return r.storedSamples
	}
	return r.storedSamples + len(r.muxer.pending)
}

func (r *Recording) frameCountLocked() int {
	if samples := r.sampleCountLocked(); samples > 0 {
		return samples
	}
	return r.stillCountLocked()
}

func (r *Recording) stillCountLocked() int {
	if r.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return len(r.stills)
	}
	return len(r.offsets)
}

func (r *Recording) durationMsLocked(nowMs int64) int64 {
	if r.durationMs > 0 {
		return r.durationMs
	}
	end := r.end
	if end == 0 {
		end = nowMs
	}
	if end > r.StartUnixMs() {
		return end - r.StartUnixMs()
	}
	return 0
}

func (r *Recording) summaryLocked() *leapmuxv1.MediaRecordingSummary {
	return &leapmuxv1.MediaRecordingSummary{
		RecordingId: r.id,
		StartUnixMs: r.StartUnixMs(),
		EndUnixMs:   r.end,
		FrameCount:  int32(min(r.frameCountLocked(), math.MaxInt32)),
		StillCount:  int32(min(r.stillCountLocked(), math.MaxInt32)),
		Bytes:       r.sizeLocked(),
		Format:      r.format,
	}
}

func (r *Recording) metaLocked() Meta {
	m := Meta{
		Starter:     starterAgent,
		AgentTabID:  r.agentTabID,
		StartUnixMs: r.StartUnixMs(),
		EndUnixMs:   r.end,
		Format:      formatTokenMJPEG,
	}
	if r.byUser {
		m.Starter = starterUser
	}
	if r.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		m.Format = formatTokenFMP4
	}
	return m
}

// Kind identifies the tab type that owns a recording.
type Kind string

const (
	BrowserKind  Kind = "browser"
	ComputerKind Kind = "computer"
)

type recordingTab struct {
	kind Kind
	id   string
}

func (tab recordingTab) valid() bool {
	return (tab.kind == BrowserKind || tab.kind == ComputerKind) && tabcreation.ValidTabID(tab.id)
}

func (tab recordingTab) dir(root string) string {
	return filepath.Join(root, string(tab.kind), tab.id)
}

// Config configures a Recorder instance.
type Config struct {
	RootDir          string
	Quota            int64
	Clock            quartz.Clock
	CompanionDecoder CompanionDecoder
	// RemoveAll and Sync replace the operations of the disk in a test.
	RemoveAll func(string) error
	Sync      func(*os.File) error
}

// Recorder owns recordings and enforces the Worker-wide quota and eviction policy.
type Recorder struct {
	rootDir          string
	quota            int64
	clock            quartz.Clock
	companionDecoder CompanionDecoder
	removeAll        func(string) error
	syncFile         func(*os.File) error

	mu sync.Mutex
	// released reports the end of a read and the end of a deletion of files.
	released *sync.Cond
	total    int64
	// deletions counts the deletions of files that run without mu.
	deletions  int
	recordings map[recordingTab]map[string]*Recording
	nextOrder  uint64
}

// NewRecorder creates a Recorder rooted at cfg.RootDir. Without a RootDir, it stores
// nothing, and Start fails.
func NewRecorder(cfg Config) *Recorder {
	quota := cfg.Quota
	if quota <= 0 {
		quota = DefaultQuotaBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = quartz.NewReal()
	}
	rm := cfg.RemoveAll
	if rm == nil {
		rm = os.RemoveAll
	}
	syncFile := cfg.Sync
	if syncFile == nil {
		syncFile = (*os.File).Sync
	}
	r := &Recorder{
		rootDir:          cfg.RootDir,
		quota:            quota,
		clock:            clk,
		companionDecoder: cfg.CompanionDecoder,
		removeAll:        rm,
		syncFile:         syncFile,
		recordings:       make(map[recordingTab]map[string]*Recording),
	}
	r.released = sync.NewCond(&r.mu)
	return r
}

// SetCompanionDecoder installs or replaces the companion decoder at runtime.
func (r *Recorder) SetCompanionDecoder(d CompanionDecoder) {
	r.mu.Lock()
	r.companionDecoder = d
	r.mu.Unlock()
}

// RecordingByID returns the tracked recording for (tabID, id), or nil.
func (r *Recorder) RecordingByID(kind Kind, tabID, id string) *Recording {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recordings[recordingTab{kind: kind, id: tabID}][id]
}

// IsRunning reports whether rec is currently recording.
func (r *Recorder) IsRunning(rec *Recording) bool {
	if rec == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.running
}

// StartOptions describes how to start a new recording.
type StartOptions struct {
	Kind       Kind
	TabID      string
	ByUser     bool
	AgentTabID string
	Format     leapmuxv1.MediaRecordingFormat
	OnStop     func(reason string)
}

// Start creates and registers a new recording in either FMP4 or MJPEG format.
func (r *Recorder) Start(opts StartOptions) (*Recording, error) {
	if r.rootDir == "" {
		return nil, &UnavailableError{Message: "this Worker has no data directory to keep recordings in"}
	}
	tab := recordingTab{kind: opts.Kind, id: opts.TabID}
	if !tab.valid() {
		return nil, &ArgumentError{Message: fmt.Sprintf("invalid recording tab %q of kind %q", tab.id, tab.kind)}
	}
	format := opts.Format
	if format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_UNSPECIFIED {
		format = leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG
	}
	id, dir, err := newRecordingDir(tab.dir(r.rootDir))
	if err != nil {
		return nil, err
	}

	rec := &Recording{
		tab:     tab,
		id:      id,
		dir:     dir,
		byUser:  opts.ByUser,
		format:  format,
		running: true,
		onStop:  opts.OnStop,
	}
	r.Begin(rec)
	if !opts.ByUser {
		rec.agentTabID = opts.AgentTabID
	}

	metaBytes, err := writeMeta(dir, rec.metaLocked())
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	rec.metaBytes = metaBytes

	if err := rec.createFiles(); err != nil {
		rec.closeFiles()
		_ = os.RemoveAll(dir)
		return nil, err
	}

	r.mu.Lock()
	r.addLocked(rec)
	r.mu.Unlock()
	return rec, nil
}

// Begin sets the start of a recording to the present time. Start creates files, and its
// caller can then wait for a lock, so a recording that counts from Start can begin with a
// time without a picture. The caller uses Begin directly before the recording can get its
// first picture or action, because each offset counts from the start. It waits for nothing.
// meta.json gets the new time at the end of the recording.
func (r *Recorder) Begin(rec *Recording) { rec.start.Store(r.clock.Now().UnixMilli()) }

// createFiles creates the files that a running recording keeps open.
func (r *Recording) createFiles() error {
	create := func(name string) (*os.File, error) {
		f, err := os.OpenFile(filepath.Join(r.dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- validated dir
		if err != nil {
			return nil, fmt.Errorf("create a file of the recording: %w", err)
		}
		return f, nil
	}
	var err error
	if r.timelineFile, err = create(timelineFileName); err != nil {
		return err
	}
	if r.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		r.framesFile, err = create(framesFileName)
		return err
	}
	if err := os.MkdirAll(filepath.Join(r.dir, stillsDirName), 0o700); err != nil {
		return fmt.Errorf("create recording stills dir: %w", err)
	}
	r.videoFile, err = create(videoFileName)
	return err
}

func (r *Recording) closeFiles() {
	for _, file := range []**os.File{&r.timelineFile, &r.framesFile, &r.videoFile} {
		if *file == nil {
			continue
		}
		if err := (*file).Close(); err != nil {
			slog.Warn("mediarecord: close a file of a recording", "path", (*file).Name(), "error", err)
		}
		*file = nil
	}
}

// AppendMJPEGFrame writes one deduplicated JPEG frame to an MJPEG recording.
func (r *Recorder) AppendMJPEGFrame(rec *Recording, jpeg []byte, capturedUnixMs int64) {
	if rec == nil || len(jpeg) == 0 {
		return
	}
	hash := sha256.Sum256(jpeg)
	r.mu.Lock()
	stopped := r.appendMJPEGFrameLocked(rec, jpeg, hash, capturedUnixMs)
	r.mu.Unlock()
	stopped.notify()
}

func (r *Recorder) appendMJPEGFrameLocked(rec *Recording, jpeg []byte, hash [sha256.Size]byte, at int64) stopNotice {
	if !rec.running || rec.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG {
		return nil
	}
	if !readableStill(len(rec.offsets), at, int64(len(jpeg))) {
		return r.stopLocked(rec, "The recording stopped because a frame was too large to read.")
	}
	if len(rec.offsets) > 0 && hash == rec.lastHash {
		return nil
	}
	if !r.makeRoomLocked(rec, int64(frameHeaderSize+len(jpeg))) {
		return r.stopForQuotaLocked(rec)
	}
	buf := make([]byte, 0, frameHeaderSize+len(jpeg))
	buf = binary.BigEndian.AppendUint64(buf, uint64(at))
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(jpeg)))
	buf = append(buf, jpeg...)
	if err := r.writeAtEndLocked(rec, rec.framesFile, rec.framesBytes, buf); err != nil {
		return r.stopForWriteErrorLocked(rec, err)
	}
	rec.offsets = append(rec.offsets, rec.framesBytes)
	rec.frameTimesMs = append(rec.frameTimesMs, at)
	rec.framesBytes += int64(len(buf))
	rec.framesFileBytes = rec.framesBytes
	if at > rec.StartUnixMs() {
		rec.durationMs = at - rec.StartUnixMs()
	}
	rec.lastHash = hash
	return nil
}

// AppendFMP4Sample feeds one encoded frame into an active recording. The
// first configured keyframe supplies the initialization segment and dimensions.
// One goroutine at a time appends samples to a recording.
func (r *Recorder) AppendFMP4Sample(rec *Recording, sample FMP4Sample) bool {
	if rec == nil || len(sample.Data) == 0 {
		return false
	}
	r.mu.Lock()
	accepted, stopped := r.appendFMP4SampleLocked(rec, sample)
	r.mu.Unlock()
	stopped.notify()
	return accepted
}

func (r *Recorder) appendFMP4SampleLocked(rec *Recording, sample FMP4Sample) (accepted bool, stopped stopNotice) {
	if !rec.running || rec.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return false, nil
	}
	if rec.muxer == nil {
		if stopped := r.startVideoLocked(rec, sample); rec.muxer == nil {
			return false, stopped
		}
	} else if codecFourCC(sample.Codec) != codecFourCC(rec.muxer.codec) {
		return false, r.stopLocked(rec, "The recording stopped because the video encoder changed its codec, and one video file holds one codec.")
	} else if rec.muxer.changesSize(sample) {
		return false, r.stopLocked(rec, "The recording stopped because the size of the picture changed, and one video file holds one size.")
	}
	if rec.muxer.annexB {
		sample.Data = lengthPrefixedSample(sample.Data)
	}
	sample.CodecConfig = nil
	sample.OffsetMs = rec.muxer.sampleTime(sample.OffsetMs)
	if rec.muxer.fragmentDue(sample) {
		if stopped := r.flushVideoLocked(rec, sample.OffsetMs); !rec.running {
			return false, stopped
		}
	}
	r.endLastStoredLocked(rec, sample.OffsetMs)
	rec.muxer.AddSample(sample)
	rec.durationMs = max(rec.durationMs, sample.OffsetMs+max(sample.DurationMs, defaultSampleDurationMs))
	rec.lastSampleAt = r.clock.Now()
	r.scheduleIdleFlushLocked(rec)
	return true, nil
}

// startVideoLocked writes the init segment for the first keyframe. It leaves
// rec.muxer nil for a predicted picture, which cannot start a video. It stops the
// recording when the write fails, and when the file cannot hold the video, because
// the later pictures of the encoder are no better.
func (r *Recorder) startVideoLocked(rec *Recording, sample FMP4Sample) stopNotice {
	if !sample.Keyframe {
		return nil
	}
	config, annexB := recordingCodecConfig(sample)
	muxer, err := NewFMP4Muxer(sample.Codec, sample.EncodedWidth, sample.EncodedHeight, config)
	if err != nil {
		slog.Warn("mediarecord: start a recorded video", "dir", rec.dir, "codec", sample.Codec, "error", err)
		return r.stopLocked(rec, "The recording stopped because the Worker cannot store the video format of this encoder.")
	}
	muxer.annexB = annexB
	init := muxer.InitSegment()
	if !r.makeRoomLocked(rec, int64(len(init))) {
		return r.stopForQuotaLocked(rec)
	}
	if err := r.writeVideoLocked(rec, init); err != nil {
		return r.stopForWriteErrorLocked(rec, err)
	}
	rec.muxer = muxer
	return nil
}

// scheduleIdleFlushLocked writes the pending samples when no sample follows for
// DefaultFragmentDurationMs. A static screen gives no further picture, so
// nothing else limits the time that the newest ones stay in memory. While
// pictures arrive, only a sample ends a fragment (fragmentDue), so that the
// fragments start with keyframes.
func (r *Recorder) scheduleIdleFlushLocked(rec *Recording) {
	const idle = DefaultFragmentDurationMs * time.Millisecond
	if rec.idleFlush != nil {
		rec.idleFlush.Reset(idle, "mediarecord", "idle-flush")
		return
	}
	rec.idleFlush = r.clock.AfterFunc(idle, func() {
		r.mu.Lock()
		var stopped stopNotice
		// A sample can arrive while the expired timer waits for mu.
		if rec.running && r.clock.Since(rec.lastSampleAt) >= idle {
			stopped = r.flushVideoLocked(rec, r.clock.Now().UnixMilli()-rec.StartUnixMs())
		}
		r.mu.Unlock()
		stopped.notify()
	}, "mediarecord", "idle-flush")
}

// flushVideoLocked writes the pending samples as one fragment whose last sample
// lasts until endMs. It can release r.mu (makeRoomLocked). When the write fails
// or finds no room, it stops the recording, and the file ends at the fragment
// before this one.
func (r *Recorder) flushVideoLocked(rec *Recording, endMs int64) stopNotice {
	rec.muxer.endPending(endMs)
	// Another goroutine can append a sample while makeRoomLocked deletes files.
	for r.total+rec.muxer.pendingBytes() > r.quota {
		if !r.makeRoomLocked(rec, rec.muxer.pendingBytes()) {
			return r.stopForQuotaLocked(rec)
		}
	}
	if err := r.writePendingLocked(rec); err != nil {
		return r.stopForWriteErrorLocked(rec, err)
	}
	return nil
}

// writePendingLocked writes the pending samples as one fragment. The caller made
// room for it. The samples are gone from the muxer also after a failure.
func (r *Recorder) writePendingLocked(rec *Recording) error {
	samples := rec.muxer.pending
	if len(samples) == 0 {
		return nil
	}
	start := rec.videoBytes
	if err := r.writeVideoLocked(rec, rec.muxer.FlushFragment()); err != nil {
		return err
	}
	last := samples[len(samples)-1]
	rec.storedSamples += len(samples)
	rec.lastStored = storedSample{
		offsetMs:   last.OffsetMs,
		endMs:      last.OffsetMs + last.DurationMs,
		durationAt: start + lastDurationOffset(len(samples)),
	}
	rec.durationMs = max(rec.durationMs, rec.lastStored.endMs)
	return nil
}

func (r *Recorder) writeVideoLocked(rec *Recording, data []byte) error {
	if err := r.writeAtEndLocked(rec, rec.videoFile, rec.videoBytes, data); err != nil {
		return err
	}
	rec.videoBytes += int64(len(data))
	rec.videoFileBytes = rec.videoBytes
	return nil
}

// endLastStoredLocked makes the last picture in the file last until endMs, when no
// picture is pending. A fragment that the idle flush wrote ends before the next
// picture arrives, and its last picture stays on screen until then. The write
// needs no sync: a crash that loses it costs only this correction.
func (r *Recorder) endLastStoredLocked(rec *Recording, endMs int64) {
	last := &rec.lastStored
	if last.durationAt == 0 || len(rec.muxer.pending) > 0 {
		return
	}
	endMs = max(endMs, last.offsetMs+1)
	if endMs == last.endMs {
		return
	}
	ticks := binary.BigEndian.AppendUint32(nil, durationTicks(endMs-last.offsetMs))
	if _, err := rec.videoFile.WriteAt(ticks, last.durationAt); err != nil {
		slog.Warn("mediarecord: correct the end of the last picture", "dir", rec.dir, "error", err)
		return
	}
	last.endMs = endMs
	rec.durationMs = max(rec.durationMs, endMs)
}

// discardPendingLocked drops the samples that did not reach the file. The video
// then ends where its last fragment ends.
func (r *Recorder) discardPendingLocked(rec *Recording) {
	if rec.muxer == nil {
		return
	}
	rec.muxer.pending = nil
	rec.durationMs = rec.lastStored.endMs
	if n := len(rec.stills); n > 0 {
		rec.durationMs = max(rec.durationMs, rec.stills[n-1].offsetMs)
	}
	rec.lastStored = storedSample{}
}

// writeAtEndLocked writes data after the first validBytes bytes of f, syncs it,
// and charges it to the quota. After a failure it cuts f back to validBytes.
//
// The sync also makes the size in the directory entry correct on Windows, which
// updates that size only when the handle flushes. refreshDiskUsageLocked reads it.
func (r *Recorder) writeAtEndLocked(rec *Recording, f *os.File, validBytes int64, data []byte) error {
	_, err := f.WriteAt(data, validBytes)
	if err == nil {
		err = r.syncFile(f)
	}
	if err != nil {
		r.cutLocked(rec, f, validBytes)
		return err
	}
	r.total += int64(len(data))
	rec.syncTimelineLocked()
	return nil
}

// cutLocked cuts f back to validBytes after a failed write, so that no later write
// can follow a hole or a partial one.
func (r *Recorder) cutLocked(rec *Recording, f *os.File, validBytes int64) {
	if err := f.Truncate(validBytes); err != nil {
		slog.Warn("mediarecord: cut a partial write", "path", f.Name(), "error", err)
		r.refreshDiskUsageLocked(rec)
	}
}

// syncTimelineLocked makes the newest timeline entries survive a crash of the host.
// It runs with the next write of a picture and not with each entry, because a sync holds
// the lock of every recording.
func (r *Recording) syncTimelineLocked() {
	if !r.timelineUnsynced {
		return
	}
	r.timelineUnsynced = false
	if err := r.timelineFile.Sync(); err != nil {
		slog.Warn("mediarecord: sync the timeline", "dir", r.dir, "error", err)
	}
}

// AppendStill writes one indexed keyframe/action-boundary still to an active FMP4 recording.
// Returns the assigned still index, or -1 if ignored.
func (r *Recorder) AppendStill(rec *Recording, offsetMs int64, mediaType string, imageBytes []byte) int32 {
	if rec == nil || len(imageBytes) == 0 {
		return -1
	}
	r.mu.Lock()
	index, stopped := r.appendStillLocked(rec, max(offsetMs, 0), mediaType, imageBytes)
	r.mu.Unlock()
	stopped.notify()
	return index
}

func (r *Recorder) appendStillLocked(rec *Recording, offsetMs int64, mediaType string, imageBytes []byte) (int32, stopNotice) {
	if !rec.running || rec.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return -1, nil
	}
	need := int64(len(imageBytes))
	if !readableStill(len(rec.stills), rec.StartUnixMs()+offsetMs, need) {
		slog.Warn("mediarecord: skip a still that is too large to read", "dir", rec.dir, "bytes", need)
		return -1, nil
	}
	if !r.makeRoomLocked(rec, need) {
		return -1, r.stopForQuotaLocked(rec)
	}
	still := newStoredStill(len(rec.stills), offsetMs, mediaType)
	path := filepath.Join(rec.dir, stillsDirName, still.name)
	if err := atomicfile.WriteFile(path, imageBytes, 0o600); err != nil {
		slog.Warn("mediarecord: write indexed still", "path", path, "error", err)
		return -1, nil
	}
	rec.stills = append(rec.stills, still)
	rec.stillsBytes += need
	rec.durationMs = max(rec.durationMs, offsetMs)
	r.total += need
	return int32(len(rec.stills) - 1), nil
}

// AppendTimeline appends one redacted action timeline entry to an active recording.
func (r *Recorder) AppendTimeline(rec *Recording, ev *leapmuxv1.MediaTimelineEvent) {
	if rec == nil || ev == nil {
		return
	}
	line, err := encodeTimelineEvent(ev)
	if err != nil {
		slog.Warn("mediarecord: encode a timeline entry", "dir", rec.dir, "error", err)
		return
	}
	r.mu.Lock()
	stopped := r.appendTimelineLocked(rec, line)
	r.mu.Unlock()
	stopped.notify()
}

func (r *Recorder) appendTimelineLocked(rec *Recording, line []byte) stopNotice {
	if !rec.running {
		return nil
	}
	need := int64(len(line))
	if !r.makeRoomLocked(rec, need) {
		return r.stopForQuotaLocked(rec)
	}
	if _, err := rec.timelineFile.WriteAt(line, rec.timelineBytes); err != nil {
		slog.Warn("mediarecord: write a timeline entry", "dir", rec.dir, "error", err)
		r.cutLocked(rec, rec.timelineFile, rec.timelineBytes)
		return nil
	}
	rec.timelineBytes += need
	rec.timelineUnsynced = true
	r.total += need
	return nil
}

// Stop finishes rec cleanly, flushing any remaining fMP4 fragment.
func (r *Recorder) Stop(rec *Recording, reason string) {
	if rec == nil {
		return
	}
	r.mu.Lock()
	if rec.muxer != nil {
		// stopLocked cannot evict, so make the room for its last fragment here.
		r.makeRoomLocked(rec, rec.muxer.pendingBytes())
	}
	stopped := r.stopLocked(rec, reason)
	r.mu.Unlock()
	stopped.notify()
}

// Discard ends a recording that never began, and deletes it. It waits for the disk.
func (r *Recorder) Discard(rec *Recording) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// The close of the tab deletes it too, and it is not in the map after that.
	for r.recordings[rec.tab][rec.id] == rec {
		if rec.readers == 0 && !rec.deleting {
			r.evictLocked(rec, "")
			return
		}
		r.released.Wait()
	}
}

// StopAll finishes running recordings of kind during Worker shutdown.
func (r *Recorder) StopAll(kind Kind) {
	r.mu.Lock()
	var running []*Recording
	for tab, byID := range r.recordings {
		if tab.kind != kind {
			continue
		}
		for _, rec := range byID {
			if rec.running {
				running = append(running, rec)
			}
		}
	}
	r.mu.Unlock()
	for _, rec := range running {
		r.Stop(rec, "")
	}
}

// stopNotice reports the end of a recording to the code that started it. Call
// notify without r.mu, because that code takes its own locks. Nil reports nothing.
type stopNotice func()

func (n stopNotice) notify() {
	if n != nil {
		n()
	}
}

// stopForQuotaLocked stops rec at its last complete fragment, because the
// recordings take all of their space.
func (r *Recorder) stopForQuotaLocked(rec *Recording) stopNotice {
	r.discardPendingLocked(rec)
	return r.stopLocked(rec, fmt.Sprintf("The recording stopped: the recordings on this Worker take all of their %d MB. Close a tab that holds recordings to free room.", r.quota/1_000_000))
}

// stopForWriteErrorLocked stops rec at its last complete fragment, because err
// ended a write of it.
func (r *Recorder) stopForWriteErrorLocked(rec *Recording, err error) stopNotice {
	r.discardPendingLocked(rec)
	return r.stopLocked(rec, fmt.Sprintf("The recording stopped: the Worker could not write it (%v).", err))
}

func (r *Recorder) stopLocked(rec *Recording, reason string) stopNotice {
	if !rec.running {
		return nil
	}
	rec.end = r.clock.Now().UnixMilli()
	if rec.muxer != nil {
		r.finishVideoLocked(rec)
	}
	before := rec.sizeLocked()
	rec.running = false
	if rec.durationMs == 0 && rec.end > rec.StartUnixMs() {
		rec.durationMs = rec.end - rec.StartUnixMs()
	}

	rec.syncTimelineLocked()
	// On Windows, the close publishes the final size of a file to its directory
	// entry. So read the sizes from the disk after it.
	rec.closeFiles()
	rec.timelineBytes = fileSizeOr(filepath.Join(rec.dir, timelineFileName), rec.timelineBytes)
	if rec.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		rec.videoFileBytes = fileSizeOr(filepath.Join(rec.dir, videoFileName), rec.videoFileBytes)
	} else {
		rec.framesFileBytes = fileSizeOr(filepath.Join(rec.dir, framesFileName), rec.framesFileBytes)
	}

	if n, err := writeMeta(rec.dir, rec.metaLocked()); err != nil {
		slog.Warn("mediarecord: write final meta", "dir", rec.dir, "error", err)
	} else {
		rec.metaBytes = n
	}
	r.total += rec.sizeLocked() - before

	onStop := rec.onStop
	rec.onStop = nil
	if onStop == nil {
		return nil
	}
	return func() { onStop(reason) }
}

// finishVideoLocked writes the last fragment. Its last picture lasts until the
// stop, because it stayed on screen until then. A failure costs that fragment
// only, so the recording keeps the reason of its stop.
func (r *Recorder) finishVideoLocked(rec *Recording) {
	if rec.idleFlush != nil {
		rec.idleFlush.Stop("mediarecord", "idle-flush")
		rec.idleFlush = nil
	}
	endMs := rec.end - rec.StartUnixMs()
	r.endLastStoredLocked(rec, endMs)
	rec.muxer.endPending(endMs)
	if r.total+rec.muxer.pendingBytes() > r.quota {
		slog.Warn("mediarecord: drop the last fragment; the recordings take all of their space", "dir", rec.dir)
		r.discardPendingLocked(rec)
	} else if err := r.writePendingLocked(rec); err != nil {
		slog.Warn("mediarecord: write the last fragment", "dir", rec.dir, "error", err)
	}
	rec.muxer = nil
}

// ForgetTab stops all recordings of tabID, waits for active readers to drain,
// and deletes the tab's recording directory from disk.
func (r *Recorder) ForgetTab(kind Kind, tabID string) {
	tab := recordingTab{kind: kind, id: tabID}
	if r.rootDir == "" || !tab.valid() {
		return
	}
	r.mu.Lock()
	var stops []stopNotice
	for _, rec := range r.recordings[tab] {
		rec.closedTab = true
		r.discardPendingLocked(rec)
		stops = append(stops, r.stopLocked(rec, ""))
	}
	r.mu.Unlock()
	// Do this before the deletion starts. The observers take locks whose holders
	// can wait for the end of a deletion.
	for _, stopped := range stops {
		stopped.notify()
	}

	r.mu.Lock()
	for r.tabInUseLocked(tab) {
		r.released.Wait()
	}
	dir := tab.dir(r.rootDir)
	for _, rec := range r.recordings[tab] {
		rec.deleting = true
	}
	r.deletions++
	removeAll := r.removeAll
	r.mu.Unlock()

	removeErr := removeAll(dir)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.deletions--
	defer r.released.Broadcast()
	if removeErr != nil {
		slog.Warn("mediarecord: delete closed tab recordings", "dir", dir, "error", removeErr)
		for _, rec := range r.recordings[tab] {
			rec.deleting = false
			if _, err := os.Lstat(rec.dir); errors.Is(err, os.ErrNotExist) {
				r.removeLocked(rec)
			} else {
				r.refreshDiskUsageLocked(rec)
			}
		}
		return
	}
	for _, rec := range r.recordings[tab] {
		r.removeLocked(rec)
	}
}

// List returns summaries of all non-closed recordings of tabID, oldest first.
func (r *Recorder) List(kind Kind, tabID string) []*leapmuxv1.MediaRecordingSummary {
	tab := recordingTab{kind: kind, id: tabID}
	r.mu.Lock()
	defer r.mu.Unlock()
	recs := make([]*Recording, 0, len(r.recordings[tab]))
	for _, rec := range r.recordings[tab] {
		if !rec.closedTab && !rec.deleting {
			recs = append(recs, rec)
		}
	}
	sortOldestFirst(recs)
	out := make([]*leapmuxv1.MediaRecordingSummary, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.summaryLocked())
	}
	return out
}

// ReadRecording reads one page of a recording: bytes of its video, its stills, or
// pictures that the companion decodes from its video.
func (r *Recorder) ReadRecording(ctx context.Context, kind Kind, tabID string, read *leapmuxv1.MediaRecordingRead) (*leapmuxv1.MediaRecordingPage, error) {
	if err := validateRead(read); err != nil {
		return nil, err
	}
	rec, release, snap, err := r.pinForRead(kind, tabID, read.GetRecordingId())
	if err != nil {
		return nil, err
	}
	defer release()

	page := &leapmuxv1.MediaRecordingPage{
		Format:                   snap.format,
		DurationMs:               snap.durationMs,
		VideoBytes:               snap.videoBytes,
		CompanionDecodeAvailable: snap.companionAvailable,
	}
	if read.GetIncludeTimeline() {
		page.Timeline, err = readTimeline(filepath.Join(rec.dir, timelineFileName), snap.timelineBytes)
		if err != nil {
			return nil, fmt.Errorf("read recording timeline: %w", err)
		}
		page.StillOffsetsMs = snap.stillOffsetsMs()
	}
	switch selected := read.GetRange().(type) {
	case *leapmuxv1.MediaRecordingRead_Video:
		err = readVideoRange(page, rec.dir, snap, selected.Video)
	case *leapmuxv1.MediaRecordingRead_Stills:
		err = readStillRange(page, rec.dir, snap, selected.Stills)
	case *leapmuxv1.MediaRecordingRead_Decoded:
		err = readDecodedRange(ctx, page, rec.dir, snap, selected.Decoded)
	}
	if err != nil {
		return nil, err
	}
	return page, nil
}

// readVideoRange reads bytes of the video. An MJPEG recording has none.
func readVideoRange(page *leapmuxv1.MediaRecordingPage, dir string, snap readSnapshot, selected *leapmuxv1.MediaRecordingVideoRange) error {
	page.StillsEnd = true
	offset := selected.GetByteOffset()
	if offset >= uint64(snap.videoBytes) {
		return nil
	}
	maxBytes := int64(min(selected.GetMaxBytes(), MaxChunkMaxBytes))
	if maxBytes == 0 {
		maxBytes = DefaultChunkMaxBytes
	}
	f, err := os.Open(filepath.Join(dir, videoFileName)) // #nosec G304 -- validated dir
	if err != nil {
		return fmt.Errorf("open recording video: %w", err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, min(maxBytes, snap.videoBytes-int64(offset)))
	n, err := f.ReadAt(buf, int64(offset))
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read recording video chunk: %w", err)
	}
	page.Mp4Bytes = buf[:n]
	return nil
}

func readStillRange(page *leapmuxv1.MediaRecordingPage, dir string, snap readSnapshot, selected *leapmuxv1.MediaRecordingStillRange) error {
	// An index after the last still reads nothing.
	from := int(min(int64(selected.GetFromIndex()), int64(snap.stillCount())))
	if err := newStillPage(page).read(dir, snap, from, stillLimit(selected.GetLimit())); err != nil {
		return err
	}
	page.StillsEnd = from+len(page.GetStills()) >= snap.stillCount()
	return nil
}

func readDecodedRange(ctx context.Context, page *leapmuxv1.MediaRecordingPage, dir string, snap readSnapshot, selected *leapmuxv1.MediaRecordingDecodedRange) error {
	if snap.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return &FailedPreconditionError{Message: "only an fMP4 recording can be decoded"}
	}
	if !snap.companionAvailable || snap.decoder == nil {
		return &FailedPreconditionError{Message: "no companion can decode this recording now"}
	}
	fps := int32(min(selected.GetTargetFps(), MaxDecodeFPS))
	if fps == 0 {
		fps = DefaultDecodeFPS
	}
	videoPath := filepath.Join(dir, videoFileName)
	samples, err := readSampleOffsets(videoPath, snap.videoBytes)
	if err != nil {
		return fmt.Errorf("read the pictures of the recording: %w", err)
	}
	// The decoder starts at the first picture at or after the start that it
	// gets. The one before it is on screen until then, so start there.
	start := samples[sampleAt(samples, selected.GetFromOffsetMs())]
	decoded, err := snap.decoder.DecodeFrames(ctx, videoPath, start, int32(stillLimit(selected.GetLimit())), fps)
	if err != nil {
		return err
	}
	stills := newStillPage(page)
	for i, frame := range decoded {
		still := decodedStill(frame, i, snap.start)
		if !stills.takes(i, still.GetTimeUnixMs(), int64(len(still.GetImage()))) {
			break
		}
		page.Stills = append(page.Stills, still)
	}
	page.StillsEnd = true
	// The page can end before the last picture: at the limit above, at the
	// one of the companion's reply, or because the frame rate skips a picture.
	if n := len(page.GetStills()); n > 0 {
		if next := firstSampleAfter(samples, page.GetStills()[n-1].GetOffsetMs()); next < len(samples) {
			page.StillsEnd = false
			page.NextOffsetMs = samples[next]
		}
	}
	return nil
}

// stillLimit is the number of pictures that a page can hold.
func stillLimit(requested uint32) int {
	if requested == 0 {
		return DefaultStillLimit
	}
	return int(requested)
}

// ReadRecordingFrame resolves one exact frame without ever calling EnsureOpen
// and without silently substituting an unrelated still. An index selects an indexed
// still, or a frame of an MJPEG recording. A time selects the still at exactly that
// time, or else the picture that the companion decodes there.
func (r *Recorder) ReadRecordingFrame(ctx context.Context, kind Kind, tabID string, query *leapmuxv1.MediaRecordingFrameQuery) (*leapmuxv1.MediaRecordedStill, error) {
	recordingID := query.GetRecordingId()
	if !tabcreation.ValidTabID(recordingID) {
		return nil, &ArgumentError{Message: fmt.Sprintf("%q is not a recording id", recordingID)}
	}
	if query.GetFrame() == nil {
		return nil, &ArgumentError{Message: "the frame is missing: give still_index or offset_ms"}
	}
	if query.GetOffsetMs() < 0 {
		return nil, &ArgumentError{Message: "offset_ms must not be negative"}
	}
	rec, release, snap, err := r.pinForRead(kind, tabID, recordingID)
	if err != nil {
		return nil, err
	}
	defer release()

	if index, ok := query.GetFrame().(*leapmuxv1.MediaRecordingFrameQuery_StillIndex); ok {
		if uint64(index.StillIndex) >= uint64(snap.stillCount()) {
			return nil, &NotFoundError{Message: fmt.Sprintf("recording %s has no frame %d", recordingID, index.StillIndex)}
		}
		return readStill(rec.dir, snap, int(index.StillIndex))
	}
	target := query.GetOffsetMs()
	if i := snap.stillAt(target); i >= 0 {
		return readStill(rec.dir, snap, i)
	}
	notFound := &NotFoundError{Message: fmt.Sprintf("recording %s has no frame at offset %d ms", recordingID, target)}
	if snap.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG {
		return nil, notFound
	}
	if !snap.companionAvailable || snap.decoder == nil {
		return nil, &FailedPreconditionError{Message: fmt.Sprintf("recording %s has no indexed still at %d ms and companion decode is unavailable", recordingID, target)}
	}
	decoded, err := snap.decoder.DecodeFrames(ctx, filepath.Join(rec.dir, videoFileName), target, 1, 0)
	if err != nil {
		return nil, err
	}
	if len(decoded) == 0 || decoded[0].OffsetMs != target || len(decoded[0].Image) == 0 {
		return nil, notFound
	}
	return decodedStill(decoded[0], 0, snap.start), nil
}

// ExtractClip extracts a playable <=10 MiB fMP4 clip from an FMP4 recording.
// On MJPEG recordings, explicitly returns FailedPrecondition.
func (r *Recorder) ExtractClip(kind Kind, tabID, recordingID string, startOffsetMs, endOffsetMs int64, maxBytes int) ([]byte, error) {
	if !tabcreation.ValidTabID(recordingID) {
		return nil, &ArgumentError{Message: fmt.Sprintf("%q is not a recording id", recordingID)}
	}
	rec, release, snap, err := r.pinForRead(kind, tabID, recordingID)
	if err != nil {
		return nil, err
	}
	defer release()

	if snap.format != leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return nil, &FailedPreconditionError{Message: "recording has no fMP4 video track"}
	}
	return ExtractClipFromFile(filepath.Join(rec.dir, videoFileName), startOffsetMs, endOffsetMs, maxBytes)
}

// ReapOrphans removes recording directories for tabs absent from live.
// Call it before Load so the recorder indexes only live tabs.
func (r *Recorder) ReapOrphans(kind Kind, live map[string]struct{}) {
	if r.rootDir == "" || (kind != BrowserKind && kind != ComputerKind) {
		return
	}
	root := filepath.Join(r.rootDir, string(kind))
	tabs, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("mediarecord: list recording tabs for cleanup", "dir", root, "error", err)
		}
		return
	}
	for _, entry := range tabs {
		tab := recordingTab{kind: kind, id: entry.Name()}
		if !entry.IsDir() || !tab.valid() {
			continue
		}
		if _, ok := live[tab.id]; ok {
			continue
		}
		if err := os.RemoveAll(tab.dir(r.rootDir)); err != nil {
			slog.Warn("mediarecord: remove orphaned recording directory", "kind", kind, "tab_id", tab.id, "error", err)
		}
	}
}

// Load recovers torn frames and fragments and indexes recordings under the
// shared quota.
func (r *Recorder) Load(ctx context.Context) {
	if r.rootDir == "" {
		return
	}
	var loaded []*Recording
	for _, kind := range []Kind{BrowserKind, ComputerKind} {
		root := filepath.Join(r.rootDir, string(kind))
		tabs, err := os.ReadDir(root)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("mediarecord: list recordings root", "dir", root, "error", err)
			}
			continue
		}
		for _, entry := range tabs {
			if ctx.Err() != nil {
				return
			}
			tab := recordingTab{kind: kind, id: entry.Name()}
			if !entry.IsDir() || !tab.valid() {
				continue
			}
			tabDir := tab.dir(r.rootDir)
			ids, err := os.ReadDir(tabDir)
			if err != nil {
				slog.Warn("mediarecord: list tab recordings", "dir", tabDir, "error", err)
				continue
			}
			for _, id := range ids {
				if ctx.Err() != nil {
					return
				}
				if !id.IsDir() || !tabcreation.ValidTabID(id.Name()) {
					continue
				}
				dir := filepath.Join(tabDir, id.Name())
				rec, err := loadRecordingDir(ctx, dir, tab, id.Name())
				if err != nil {
					if errors.Is(err, context.Canceled) {
						return
					}
					slog.Warn("mediarecord: load recording", "dir", dir, "error", err)
					continue
				}
				loaded = append(loaded, rec)
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	sort.Slice(loaded, func(i, j int) bool {
		if loaded[i].StartUnixMs() != loaded[j].StartUnixMs() {
			return loaded[i].StartUnixMs() < loaded[j].StartUnixMs()
		}
		return loaded[i].dir < loaded[j].dir
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range loaded {
		if existing := r.recordings[rec.tab]; existing != nil && existing[rec.id] != nil {
			continue
		}
		r.addLocked(rec)
	}
}

// ---- Internal helpers -------------------------------------------------------

type readSnapshot struct {
	format             leapmuxv1.MediaRecordingFormat
	start              int64
	durationMs         int64
	timelineBytes      int64
	offsets            []int64
	frameTimesMs       []int64
	framesBytes        int64
	videoBytes         int64
	stills             []storedStill
	companionAvailable bool
	decoder            CompanionDecoder
}

func (s readSnapshot) stillCount() int {
	if s.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return len(s.stills)
	}
	return len(s.offsets)
}

// stillOffsetMs is the offset of the still with the index i.
func (s readSnapshot) stillOffsetMs(i int) int64 {
	if s.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return s.stills[i].offsetMs
	}
	return max(s.frameTimesMs[i]-s.start, 0)
}

func (s readSnapshot) stillOffsetsMs() []int64 {
	offsets := make([]int64, s.stillCount())
	for i := range offsets {
		offsets[i] = s.stillOffsetMs(i)
	}
	return offsets
}

// stillAt is the index of the first still at offsetMs, or -1.
func (s readSnapshot) stillAt(offsetMs int64) int {
	for i := range s.stillCount() {
		if s.stillOffsetMs(i) == offsetMs {
			return i
		}
	}
	return -1
}

func (r *Recorder) pinForRead(kind Kind, tabID, recordingID string) (*Recording, func(), readSnapshot, error) {
	r.mu.Lock()
	rec := r.recordings[recordingTab{kind: kind, id: tabID}][recordingID]
	if rec == nil || rec.closedTab || rec.deleting {
		r.mu.Unlock()
		message := fmt.Sprintf("this tab has no recording %s", recordingID)
		if kind == BrowserKind {
			message += "; list them with `leapmux browser record list`"
		}
		return nil, nil, readSnapshot{}, &NotFoundError{Message: message}
	}
	rec.readers++
	snap := readSnapshot{
		format:        rec.format,
		start:         rec.StartUnixMs(),
		durationMs:    rec.durationMsLocked(r.clock.Now().UnixMilli()),
		timelineBytes: rec.timelineBytes,
		decoder:       r.companionDecoder,
	}
	// The recording only appends to these slices, so the snapshot shares them.
	if rec.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		snap.videoBytes = rec.videoBytes
		if rec.storedSamples == 0 {
			// The companion decodes the file, and no picture is in it.
			snap.decoder = nil
		}
		snap.stills = rec.stills
	} else {
		snap.framesBytes = rec.framesBytes
		snap.offsets = rec.offsets
		snap.frameTimesMs = rec.frameTimesMs
	}
	r.mu.Unlock()
	if snap.decoder != nil {
		snap.companionAvailable = snap.decoder.Available()
	}
	release := func() {
		r.mu.Lock()
		rec.readers--
		if rec.readers == 0 {
			r.released.Broadcast()
		}
		r.mu.Unlock()
	}
	return rec, release, snap, nil
}

func (r *Recorder) addLocked(rec *Recording) {
	r.nextOrder++
	rec.order = r.nextOrder
	byID := r.recordings[rec.tab]
	if byID == nil {
		byID = make(map[string]*Recording)
		r.recordings[rec.tab] = byID
	}
	byID[rec.id] = rec
	r.total += rec.sizeLocked()
}

func (r *Recorder) removeLocked(rec *Recording) {
	byID := r.recordings[rec.tab]
	if byID[rec.id] != rec {
		return
	}
	delete(byID, rec.id)
	if len(byID) == 0 {
		delete(r.recordings, rec.tab)
	}
	r.total -= rec.sizeLocked()
}

// tabInUseLocked reports whether a read or a deletion of the tab's files runs.
func (r *Recorder) tabInUseLocked(tab recordingTab) bool {
	for _, rec := range r.recordings[tab] {
		if rec.readers > 0 || rec.deleting {
			return true
		}
	}
	return false
}

// makeRoomLocked evicts recordings until need more bytes of rec fit the quota.
// True means that rec still runs and that the bytes fit.
//
// It releases r.mu while it deletes files, because the deletion of a large
// recording takes long, and only this caller must wait for it. So the caller must
// read its state again after the call.
func (r *Recorder) makeRoomLocked(rec *Recording, need int64) bool {
	var failed []*Recording
	for rec.running && r.total+need > r.quota {
		if r.deletions > 0 {
			// The room that another caller frees can be enough.
			r.released.Wait()
			continue
		}
		candidates := slices.DeleteFunc(r.evictionOrderLocked(rec), func(c *Recording) bool {
			return slices.Contains(failed, c)
		})
		var freeable int64
		for _, c := range candidates {
			freeable += c.sizeLocked()
		}
		if r.total-freeable+need > r.quota {
			return false
		}
		if !r.evictLocked(candidates[0], "The recording stopped, and the Worker deleted it to make room for a recording that the user started.") {
			failed = append(failed, candidates[0])
		}
	}
	return rec.running
}

// evictLocked stops and deletes rec, and releases r.mu while it deletes the
// files. The bytes of rec count until the files are gone.
func (r *Recorder) evictLocked(rec *Recording, reason string) bool {
	r.discardPendingLocked(rec)
	stopped := r.stopLocked(rec, reason)
	rec.deleting = true
	r.deletions++
	removeAll := r.removeAll
	r.mu.Unlock()
	// The observer of the stop can wait for a companion, so the writer that
	// needs the room does not wait for the observer.
	go stopped.notify()
	err := removeAll(rec.dir)
	r.mu.Lock()
	r.deletions--
	rec.deleting = false
	defer r.released.Broadcast()
	if err != nil {
		slog.Warn("mediarecord: evict recording", "dir", rec.dir, "error", err)
		r.refreshDiskUsageLocked(rec)
		return false
	}
	r.removeLocked(rec)
	return true
}

func sortOldestFirst(list []*Recording) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].StartUnixMs() != list[j].StartUnixMs() {
			return list[i].StartUnixMs() < list[j].StartUnixMs()
		}
		return list[i].order < list[j].order
	})
}

// evictionOrderLocked lists the recordings that a write of rec may evict, in the
// order of eviction. An agent's recording may evict only the finished recordings of
// agents, so it never costs a user's. A user's recording evicts these:
//
//  1. the finished recordings of agents, oldest first
//  2. the recordings of agents in progress, largest first
//  3. the finished recordings of users, oldest first
//
// No list holds rec itself, a recording that a read holds, or a user's recording in
// progress.
func (r *Recorder) evictionOrderLocked(rec *Recording) []*Recording {
	var agentsFinished, agentsRunning, usersFinished []*Recording
	for _, byID := range r.recordings {
		for _, c := range byID {
			if c == rec || c.readers > 0 || c.deleting {
				continue
			}
			switch {
			case !c.byUser && !c.running:
				agentsFinished = append(agentsFinished, c)
			case !c.byUser:
				agentsRunning = append(agentsRunning, c)
			case !c.running:
				usersFinished = append(usersFinished, c)
			}
		}
	}
	sortOldestFirst(agentsFinished)
	sortOldestFirst(usersFinished)
	sort.Slice(agentsRunning, func(i, j int) bool {
		if a, b := agentsRunning[i].sizeLocked(), agentsRunning[j].sizeLocked(); a != b {
			return a > b
		}
		return agentsRunning[i].order < agentsRunning[j].order
	})
	if !rec.byUser {
		return agentsFinished
	}
	out := make([]*Recording, 0, len(agentsFinished)+len(agentsRunning)+len(usersFinished))
	out = append(out, agentsFinished...)
	out = append(out, agentsRunning...)
	return append(out, usersFinished...)
}

// refreshDiskUsageLocked accounts for the files that a failed operation wrote or
// removed only in part.
func (r *Recorder) refreshDiskUsageLocked(rec *Recording) {
	before := rec.sizeLocked()
	rec.metaBytes = fileSizeOr(filepath.Join(rec.dir, metaFileName), rec.metaBytes)
	rec.timelineBytes = fileSizeOr(filepath.Join(rec.dir, timelineFileName), rec.timelineBytes)
	rec.framesFileBytes = fileSizeOr(filepath.Join(rec.dir, framesFileName), rec.framesFileBytes)
	rec.videoFileBytes = fileSizeOr(filepath.Join(rec.dir, videoFileName), rec.videoFileBytes)
	if _, size, err := readStillsDir(rec.dir); err == nil {
		rec.stillsBytes = size
	}
	r.total += rec.sizeLocked() - before
}

// fileSizeOr is the size of the file at path. It is previous when the Worker cannot
// read the size, so a permission error cannot release the quota of the file.
func fileSizeOr(path string, previous int64) int64 {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return 0
	case err != nil:
		return previous
	case !info.Mode().IsRegular():
		return 0
	default:
		return info.Size()
	}
}

func newRecordingDir(tabDir string) (string, string, error) {
	if err := os.MkdirAll(tabDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create tab recordings dir: %w", err)
	}
	for {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", "", err
		}
		id := hex.EncodeToString(raw[:])
		dir := filepath.Join(tabDir, id)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return id, dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", fmt.Errorf("create recording dir: %w", err)
		}
	}
}

func writeMeta(dir string, meta Meta) (int64, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return 0, err
	}
	if err := atomicfile.WriteFile(filepath.Join(dir, metaFileName), raw, 0o600); err != nil {
		return 0, fmt.Errorf("write recording meta.json: %w", err)
	}
	return int64(len(raw)), nil
}

func readMeta(dir string) (Meta, int64, error) {
	raw, err := os.ReadFile(filepath.Join(dir, metaFileName)) // #nosec G304 -- validated dir
	if err != nil {
		return Meta{}, 0, err
	}
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return Meta{}, int64(len(raw)), err
	}
	switch m.Starter {
	case starterUser, starterAgent:
	default:
		return Meta{}, int64(len(raw)), fmt.Errorf("unknown starter %q", m.Starter)
	}
	return m, int64(len(raw)), nil
}

func readFrameHeader(r io.ReaderAt, offset int64) (at, length int64, err error) {
	var hdr [frameHeaderSize]byte
	if _, err := r.ReadAt(hdr[:], offset); err != nil {
		return 0, 0, err
	}
	return int64(binary.BigEndian.Uint64(hdr[0:8])), int64(binary.BigEndian.Uint32(hdr[8:12])), nil
}

// decodedStill is a picture that the companion decoded from the video.
func decodedStill(frame DecodedFrame, index int, startUnixMs int64) *leapmuxv1.MediaRecordedStill {
	mediaType := frame.MediaType
	if mediaType == "" {
		mediaType = "image/jpeg"
	}
	return &leapmuxv1.MediaRecordedStill{
		Index:      int32(index),
		OffsetMs:   frame.OffsetMs,
		TimeUnixMs: startUnixMs + frame.OffsetMs,
		MediaType:  mediaType,
		Image:      frame.Image,
	}
}

// readSampleOffsets lists the start of each picture in the first size bytes of the
// video at path.
func readSampleOffsets(path string, size int64) ([]int64, error) {
	f, err := os.Open(path) // #nosec G304 -- validated dir
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	layout, err := scanFMP4(f, size)
	if err != nil {
		return nil, err
	}
	return layout.sampleOffsetsMs(), nil
}

func loadRecordingDir(ctx context.Context, dir string, tab recordingTab, id string) (*Recording, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rec := &Recording{
		tab:    tab,
		id:     id,
		dir:    dir,
		byUser: true,
		format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	}
	meta, metaBytes, err := readMeta(dir)
	rec.metaBytes = metaBytes
	if err == nil {
		rec.byUser = meta.Starter != starterAgent
		if !rec.byUser {
			rec.agentTabID = meta.AgentTabID
		}
		rec.start.Store(meta.StartUnixMs)
		rec.end = meta.EndUnixMs
		if meta.Format == formatTokenFMP4 {
			rec.format = leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4
		}
	} else {
		// A lost starter must never expose a user's recording to the eviction for
		// an agent.
		slog.Warn("mediarecord: read who started a recording; it counts as a recording of the user", "dir", dir, "error", err)
		rec.metaBytes = fileSizeOr(filepath.Join(dir, metaFileName), metaBytes)
		if info, statErr := os.Stat(dir); statErr == nil {
			rec.start.Store(info.ModTime().UnixMilli())
		}
	}
	rec.timelineBytes = fileSizeOr(filepath.Join(dir, timelineFileName), 0)

	// Detect FMP4 if video.mp4 exists even when meta.json was damaged.
	videoPath := filepath.Join(dir, videoFileName)
	if _, statErr := os.Stat(videoPath); statErr == nil {
		rec.format = leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4
	}

	if rec.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		loadVideo(rec, videoPath)
		if rec.end == 0 {
			rec.end = rec.StartUnixMs() + rec.durationMs
		}
		return rec, nil
	}

	lastTime, err := loadFrames(ctx, rec)
	if err != nil {
		return nil, err
	}
	if rec.end == 0 {
		rec.end = max(lastTime, rec.StartUnixMs())
	}
	if lastTime > rec.StartUnixMs() {
		rec.durationMs = lastTime - rec.StartUnixMs()
	}
	return rec, nil
}

// loadFrames reads the frames of a finished MJPEG recording, and gives the time of
// the last one. The bytes of a file that it cannot read still count against the
// quota. It fails only when ctx ends.
func loadFrames(ctx context.Context, rec *Recording) (lastTime int64, err error) {
	path := filepath.Join(rec.dir, framesFileName)
	rec.framesFileBytes = fileSizeOr(path, 0)
	if rec.framesFileBytes > 0 {
		lastTime, err = loadFramesFile(ctx, rec, path)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		if err != nil {
			slog.Warn("mediarecord: read the frames of a recording", "path", path, "error", err)
		}
	}
	return lastTime, nil
}

// loadFramesFile finds the frames in the file at path, and cuts off a frame that a
// crash left incomplete.
func loadFramesFile(ctx context.Context, rec *Recording, path string) (lastTime int64, err error) {
	f, err := os.Open(path) // #nosec G304 -- validated dir
	if err != nil {
		return 0, err
	}
	offsets, times, valid, lastTime, err := scanMJPEGFrames(ctx, f, rec.framesFileBytes)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	rec.offsets, rec.frameTimesMs, rec.framesBytes = offsets, times, valid
	if valid == rec.framesFileBytes {
		return lastTime, nil
	}
	if err := os.Truncate(path, valid); err != nil {
		return lastTime, fmt.Errorf("cut off an incomplete frame: %w", err)
	}
	rec.framesFileBytes = valid
	return lastTime, nil
}

// loadVideo reads the video and the stills of a finished recording, and cuts off a
// fragment that a crash left incomplete. The bytes of a file that it cannot read
// still count against the quota.
func loadVideo(rec *Recording, videoPath string) {
	rec.videoFileBytes = fileSizeOr(videoPath, 0)
	// A recording that got no keyframe has an empty file.
	if rec.videoFileBytes > 0 {
		if err := loadVideoFile(rec, videoPath); err != nil {
			slog.Warn("mediarecord: read a recorded video", "path", videoPath, "error", err)
		}
	}
	stills, size, err := readStillsDir(rec.dir)
	if err != nil {
		slog.Warn("mediarecord: read the stills of a recording", "dir", rec.dir, "error", err)
	}
	rec.stills, rec.stillsBytes = stills, size
	if n := len(stills); n > 0 {
		rec.durationMs = max(rec.durationMs, stills[n-1].offsetMs)
	}
}

func loadVideoFile(rec *Recording, path string) error {
	f, err := os.Open(path) // #nosec G304 -- validated dir
	if err != nil {
		return err
	}
	layout, err := scanFMP4(f, rec.videoFileBytes)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	rec.videoBytes = layout.validBytes
	for _, fragment := range layout.fragments {
		rec.storedSamples += len(fragment.sampleOffsetsMs)
		rec.durationMs = fragment.endMs
	}
	if layout.validBytes == rec.videoFileBytes {
		return nil
	}
	if err := os.Truncate(path, layout.validBytes); err != nil {
		return fmt.Errorf("cut off an incomplete fragment: %w", err)
	}
	rec.videoFileBytes = layout.validBytes
	return nil
}

func scanMJPEGFrames(ctx context.Context, frames io.ReaderAt, size int64) (offsets []int64, times []int64, valid, lastTime int64, err error) {
	var (
		buf      [scanFramesBufSize]byte
		bufStart int64
		bufEnd   int64
		// window is the size of the next read. One read can cover the headers of several
		// tiny frames. After a frame that fills the buffer, only a header is worth a read.
		window = int64(len(buf))
	)
	for valid+frameHeaderSize <= size {
		if err := ctx.Err(); err != nil {
			return nil, nil, 0, 0, err
		}
		if valid < bufStart || valid+frameHeaderSize > bufEnd {
			want := min(window, size-valid)
			n, readErr := frames.ReadAt(buf[:want], valid)
			if int64(n) < frameHeaderSize {
				if readErr != nil {
					return nil, nil, 0, 0, readErr
				}
				return nil, nil, 0, 0, io.ErrUnexpectedEOF
			}
			bufStart = valid
			bufEnd = valid + int64(n)
		}
		rel := valid - bufStart
		at := int64(binary.BigEndian.Uint64(buf[rel : rel+8]))
		length := int64(binary.BigEndian.Uint32(buf[rel+8 : rel+12]))
		if valid+frameHeaderSize+length > size {
			break
		}
		offsets = append(offsets, valid)
		times = append(times, at)
		valid += frameHeaderSize + length
		lastTime = at
		window = int64(len(buf))
		if frameHeaderSize+length >= window {
			window = frameHeaderSize
		}
	}
	return offsets, times, valid, lastTime, nil
}
