package mediarecord

import (
	"encoding/binary"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// virtualFrames is a frames file whose pictures use no memory and no disk space: each
// frame has the same size, and each byte of a picture is 0.
type virtualFrames struct{ frames, pictureBytes int64 }

func (v virtualFrames) size() int64 { return v.frames * (frameHeaderSize + v.pictureBytes) }

func (v virtualFrames) ReadAt(p []byte, off int64) (int, error) {
	clear(p)
	stride := frameHeaderSize + v.pictureBytes
	for frame := off / stride; frame < v.frames && frame*stride < off+int64(len(p)); frame++ {
		header := binary.BigEndian.AppendUint64(nil, uint64(1000+frame))
		header = binary.BigEndian.AppendUint32(header, uint32(v.pictureBytes))
		at := frame*stride - off
		if skip := max(0, -at); skip < frameHeaderSize {
			copy(p[at+skip:], header[skip:])
		}
	}
	return len(p), nil
}

// The Worker loads every recording at its start, up to the quota.
func TestScanOfFramesReadsTheHeadersAndNotThePictures(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]virtualFrames{
		"small pictures":     {frames: 20_000, pictureBytes: 5_000},
		"large pictures":     {frames: 1_000, pictureBytes: 500_000},
		"pictures of 50 GB":  {frames: 100, pictureBytes: 500_000_000},
		"one window exactly": {frames: 500, pictureBytes: scanFramesBufSize - frameHeaderSize},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := &countingReaderAt{ReaderAt: file}
			offsets, times, valid, last, err := scanMJPEGFrames(t.Context(), reader, file.size())
			require.NoError(t, err)
			require.Len(t, offsets, int(file.frames))
			require.Len(t, times, int(file.frames))
			assert.Equal(t, file.size(), valid)
			assert.Equal(t, 1000+file.frames-1, last)
			assert.Equal(t, file.size()-frameHeaderSize-file.pictureBytes, offsets[file.frames-1])
			assert.LessOrEqual(t, reader.bytes, file.frames*frameHeaderSize+scanFramesBufSize, "a scan reads the header of each frame")
		})
	}
	t.Run("tiny pictures share one read", func(t *testing.T) {
		t.Parallel()
		file := virtualFrames{frames: 4_000, pictureBytes: 20}
		reads := &readCounter{file: file}
		_, _, valid, _, err := scanMJPEGFrames(t.Context(), reads, file.size())
		require.NoError(t, err)
		assert.Equal(t, file.size(), valid)
		assert.LessOrEqual(t, reads.calls, int(math.Ceil(float64(file.size())/(scanFramesBufSize-frameHeaderSize)))+1)
	})
}

type readCounter struct {
	file  virtualFrames
	calls int
}

func (c *readCounter) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	return c.file.ReadAt(p, off)
}

// A write waits for the disk. At each start of the Worker, one write for every old
// recording would delay the start by seconds.
func TestALoadOfAFinishedRecordingWritesNoFile(t *testing.T) {
	t.Parallel()
	for _, format := range testFormats {
		t.Run(format.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			clock := testutil.NewQuartzMock(t)
			first := NewRecorder(Config{RootDir: root, Clock: clock})
			rec := format.record(t, first, "tab")
			first.Stop(rec, "")
			assert.ElementsMatch(t, []string{format.file, metaFileName, timelineFileName}, slices.DeleteFunc(slices.Collect(maps.Keys(writeTimes(t, rec.Dir()))), func(path string) bool {
				return filepath.Dir(path) == stillsDirName
			}), "a recording is its pictures, its timeline and its metadata")
			// A write during the load gives a file the present time.
			old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			for path := range writeTimes(t, rec.Dir()) {
				require.NoError(t, os.Chtimes(filepath.Join(rec.Dir(), path), old, old))
			}
			before := writeTimes(t, rec.Dir())

			store := NewRecorder(Config{RootDir: root, Clock: clock})
			store.Load(t.Context())
			require.Len(t, store.List(BrowserKind, "tab"), 1)
			assert.Equal(t, before, writeTimes(t, rec.Dir()))
		})
	}
}

// writeTimes gives the time of the last write of each file below dir.
func writeTimes(t *testing.T, dir string) map[string]time.Time {
	t.Helper()
	times := map[string]time.Time{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, path)
		times[name] = info.ModTime()
		return err
	}))
	return times
}
