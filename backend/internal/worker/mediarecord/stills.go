package mediarecord

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// storedStill is one picture in the stills directory of a recording. The name of its
// file holds its index, its offset, and its type, so the directory is the only
// index, and a crash cannot separate the two.
type storedStill struct {
	name      string
	index     int
	offsetMs  int64
	mediaType string
}

var stillNamePattern = regexp.MustCompile(`^(\d{6,9})-(\d{1,18})\.(jpg|png)$`)

func newStoredStill(index int, offsetMs int64, mediaType string) storedStill {
	ext := "jpg"
	if mediaType == "image/png" {
		ext = "png"
	} else {
		mediaType = "image/jpeg"
	}
	return storedStill{
		name:      fmt.Sprintf("%06d-%d.%s", index, offsetMs, ext),
		index:     index,
		offsetMs:  offsetMs,
		mediaType: mediaType,
	}
}

func parseStillName(name string) (storedStill, bool) {
	match := stillNamePattern.FindStringSubmatch(name)
	if match == nil {
		return storedStill{}, false
	}
	index, indexErr := strconv.Atoi(match[1])
	offsetMs, offsetErr := strconv.ParseInt(match[2], 10, 64)
	mediaType := "image/jpeg"
	if match[3] == "png" {
		mediaType = "image/png"
	}
	return storedStill{name: name, index: index, offsetMs: offsetMs, mediaType: mediaType}, indexErr == nil && offsetErr == nil
}

// readStillsDir lists the stills of the recording in dir by their index. size
// counts each file of the directory, also one that a crash left incomplete.
func readStillsDir(dir string) (stills []storedStill, size int64, err error) {
	entries, err := os.ReadDir(filepath.Join(dir, stillsDirName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		size += info.Size()
		if still, ok := parseStillName(entry.Name()); ok {
			stills = append(stills, still)
		}
	}
	slices.SortFunc(stills, func(a, b storedStill) int { return a.index - b.index })
	return stills, size, nil
}

// stillPage adds stills to a page within MaxStillReadBytes.
type stillPage struct {
	*leapmuxv1.MediaRecordingPage
	size int
}

// stillPageEnd is the size of the fields that follow the stills.
var stillPageEnd = proto.Size(&leapmuxv1.MediaRecordingPage{StillsEnd: true, NextOffsetMs: math.MaxInt64})

// newStillPage takes the page with each field that comes before its stills.
func newStillPage(page *leapmuxv1.MediaRecordingPage) *stillPage {
	return &stillPage{MediaRecordingPage: page, size: stillPageEnd + proto.Size(page)}
}

// takes reports whether the page has room for one more still, and reserves the
// room. A page always takes its first still, so that a reader makes progress behind
// a long timeline.
func (p *stillPage) takes(index int, timeUnixMs, imageBytes int64) bool {
	size := p.size + recordedStillWireSize(index, timeUnixMs, imageBytes)
	if size > MaxStillReadBytes && len(p.Stills) > 0 {
		return false
	}
	p.size = size
	return true
}

// read adds at most limit stills of the recording in dir, from the index from on.
func (p *stillPage) read(dir string, snap readSnapshot, from, limit int) error {
	end := min(snap.stillCount(), from+limit)
	if from >= end {
		return nil
	}
	if snap.format == leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4 {
		return p.readStillFiles(dir, snap, from, end)
	}
	return p.readFrames(filepath.Join(dir, framesFileName), snap, from, end)
}

func (p *stillPage) readFrames(path string, snap readSnapshot, from, end int) error {
	f, err := os.Open(path) // #nosec G304 -- validated dir
	if err != nil {
		return fmt.Errorf("open recording frames: %w", err)
	}
	defer func() { _ = f.Close() }()
	for i := from; i < end; i++ {
		offset := snap.offsets[i]
		at, length, err := readFrameHeader(f, offset)
		if err != nil {
			return fmt.Errorf("read frame %d: %w", i, err)
		}
		if offset+frameHeaderSize+length > snap.framesBytes {
			return fmt.Errorf("frame %d of recording is damaged", i)
		}
		if !p.takes(i, at, length) {
			return nil
		}
		if !readableStill(i, at, length) {
			return fmt.Errorf("frame %d of recording is too large to read", i)
		}
		jpeg := make([]byte, length)
		if _, err := f.ReadAt(jpeg, offset+frameHeaderSize); err != nil {
			return fmt.Errorf("read frame %d data: %w", i, err)
		}
		p.Stills = append(p.Stills, &leapmuxv1.MediaRecordedStill{
			Index:      int32(i),
			OffsetMs:   max(at-snap.start, 0),
			TimeUnixMs: at,
			MediaType:  "image/jpeg",
			Image:      jpeg,
		})
	}
	return nil
}

func (p *stillPage) readStillFiles(dir string, snap readSnapshot, from, end int) error {
	for i := from; i < end; i++ {
		still := snap.stills[i]
		image, err := os.ReadFile(filepath.Join(dir, stillsDirName, still.name)) // #nosec G304 -- validated dir
		if err != nil {
			return fmt.Errorf("read still %d: %w", i, err)
		}
		at := snap.start + still.offsetMs
		if !p.takes(i, at, int64(len(image))) {
			return nil
		}
		p.Stills = append(p.Stills, &leapmuxv1.MediaRecordedStill{
			Index:      int32(i),
			OffsetMs:   still.offsetMs,
			TimeUnixMs: at,
			MediaType:  still.mediaType,
			Image:      image,
		})
	}
	return nil
}

// readStill reads the still with the index i, which the caller checked.
func readStill(dir string, snap readSnapshot, i int) (*leapmuxv1.MediaRecordedStill, error) {
	page := &leapmuxv1.MediaRecordingPage{}
	if err := newStillPage(page).read(dir, snap, i, 1); err != nil {
		return nil, err
	}
	return page.GetStills()[0], nil
}

// readableStill reports whether a response can hold the still alone.
func readableStill(index int, timeUnixMs, imageBytes int64) bool {
	return stillPageEnd+recordedStillWireSize(index, timeUnixMs, imageBytes) <= MaxStillReadBytes
}

func recordedStillWireSize(index int, timeUnixMs, imageBytes int64) int {
	if imageBytes > MaxStillReadBytes {
		return MaxStillReadBytes + 1
	}
	size := proto.Size(&leapmuxv1.MediaRecordedStill{Index: int32(index), OffsetMs: timeUnixMs, TimeUnixMs: timeUnixMs, MediaType: "image/jpeg"})
	if imageBytes > 0 {
		size += protowire.SizeTag(5) + protowire.SizeBytes(int(imageBytes))
	}
	return protowire.SizeTag(8) + protowire.SizeBytes(size)
}
