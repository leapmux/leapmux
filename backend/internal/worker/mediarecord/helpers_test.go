package mediarecord

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// These methods give a test what no caller of a Recorder needs.

func (r *Recorder) totalBytes() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

func (r *Recorder) setQuota(bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.quota = bytes
}

func (r *Recorder) setRemoveAll(fn func(string) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeAll = fn
}

func (r *Recorder) sizeOf(rec *Recording) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.sizeLocked()
}

func (r *Recorder) frameCount(rec *Recording) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.frameCountLocked()
}

func (r *Recorder) readersOf(rec *Recording) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return rec.readers
}

// assertQuotaMatchesTheDisk asserts that the quota counts the bytes of each file.
func assertQuotaMatchesTheDisk(t *testing.T, store *Recorder) {
	t.Helper()
	assert.Equal(t, bytesOnDisk(t, store.rootDir), store.totalBytes(), "the quota matches the disk")
}

// frameOf is a JPEG stand-in of size bytes whose content seed sets.
func frameOf(size int, seed byte) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return b
}

// decodeFunc is a companion that decodes one picture of the video at videoPath.
type decodeFunc func(videoPath string, offsetMs int64) ([]DecodedFrame, error)

func (decodeFunc) Available() bool { return true }

func (f decodeFunc) DecodeFrames(_ context.Context, videoPath string, offsetMs int64, _, _ int32) ([]DecodedFrame, error) {
	return f(videoPath, offsetMs)
}

// Each of these reads selects one range of a recording.

func videoBytes(recordingID string, offset uint64) *leapmuxv1.MediaRecordingRead {
	return &leapmuxv1.MediaRecordingRead{RecordingId: recordingID, Range: &leapmuxv1.MediaRecordingRead_Video{Video: &leapmuxv1.MediaRecordingVideoRange{ByteOffset: offset}}}
}

func stillsFrom(recordingID string, index, limit uint32) *leapmuxv1.MediaRecordingRead {
	return &leapmuxv1.MediaRecordingRead{RecordingId: recordingID, Range: &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{FromIndex: index, Limit: limit}}}
}

func decodedFrom(recordingID string, offsetMs int64, limit, fps uint32) *leapmuxv1.MediaRecordingRead {
	return &leapmuxv1.MediaRecordingRead{RecordingId: recordingID, Range: &leapmuxv1.MediaRecordingRead_Decoded{Decoded: &leapmuxv1.MediaRecordingDecodedRange{FromOffsetMs: offsetMs, Limit: limit, TargetFps: fps}}}
}

func withTimeline(read *leapmuxv1.MediaRecordingRead) *leapmuxv1.MediaRecordingRead {
	read.IncludeTimeline = true
	return read
}

func frameByIndex(recordingID string, index uint32) *leapmuxv1.MediaRecordingFrameQuery {
	return &leapmuxv1.MediaRecordingFrameQuery{RecordingId: recordingID, Frame: &leapmuxv1.MediaRecordingFrameQuery_StillIndex{StillIndex: index}}
}

func frameByTime(recordingID string, offsetMs int64) *leapmuxv1.MediaRecordingFrameQuery {
	return &leapmuxv1.MediaRecordingFrameQuery{RecordingId: recordingID, Frame: &leapmuxv1.MediaRecordingFrameQuery_OffsetMs{OffsetMs: offsetMs}}
}
