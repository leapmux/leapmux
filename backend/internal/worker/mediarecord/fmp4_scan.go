package mediarecord

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
)

// errDamagedBox reports a box whose content does not fit its size.
var errDamagedBox = errors.New("damaged fMP4 box")

// nonSyncSampleFlag is sample_is_non_sync_sample in the flags of a sample. A
// decoder cannot start at such a sample.
const nonSyncSampleFlag = 0x00010000

// fmp4Fragment describes one complete `moof` + `mdat` pair of an fMP4 file.
type fmp4Fragment struct {
	// offset and size locate the pair in the file.
	offset, size   int64
	baseDecodeTime uint64
	startMs, endMs int64
	// startsWithSync reports whether a decoder can start at the first sample.
	startsWithSync bool
	// sampleOffsetsMs holds the start of each sample.
	sampleOffsetsMs []int64
}

// fmp4Layout is the structure of an fMP4 file, without its media data.
type fmp4Layout struct {
	// initBytes is the length of `ftyp` + `moov` at the start of the file.
	initBytes int64
	// validBytes is the end of the last complete fragment. A crash can leave an
	// incomplete one after it.
	validBytes int64
	fragments  []fmp4Fragment
}

// sampleOffsetsMs lists the start of each sample of the file, in order.
func (l fmp4Layout) sampleOffsetsMs() []int64 {
	var offsets []int64
	for _, fragment := range l.fragments {
		offsets = append(offsets, fragment.sampleOffsetsMs...)
	}
	return offsets
}

// scanFMP4 reads the structure of an fMP4 file of size bytes. It reads the box
// headers and each `moof`, and skips the media data, so its cost follows the
// number of fragments and not the size of the file.
func scanFMP4(r io.ReaderAt, size int64) (fmp4Layout, error) {
	var layout fmp4Layout
	hasFtyp, hasMoov := false, false
	for pos := int64(0); ; {
		box, ok, err := readBoxHeaderAt(r, pos, size)
		if err != nil {
			return fmp4Layout{}, err
		}
		if !ok {
			break
		}
		end := pos + box.size
		switch box.typ {
		case "ftyp":
			if pos == 0 {
				hasFtyp = true
				layout.initBytes = end
			}
		case "moov":
			if hasFtyp && !hasMoov && pos == layout.initBytes {
				hasMoov = true
				layout.initBytes, layout.validBytes = end, end
			}
		case "moof":
			if !hasMoov {
				return fmp4Layout{}, errors.New("fmp4 fragment appeared before moov")
			}
			media, ok, err := readBoxHeaderAt(r, end, size)
			if err != nil {
				return fmp4Layout{}, err
			}
			if !ok || media.typ != "mdat" {
				return layout, nil
			}
			moof := make([]byte, box.size-box.headerBytes)
			if _, err := r.ReadAt(moof, pos+box.headerBytes); err != nil {
				return fmp4Layout{}, err
			}
			fragment, err := parseMoof(moof)
			if err != nil {
				return fmp4Layout{}, err
			}
			fragment.offset, fragment.size = pos, end+media.size-pos
			layout.fragments = append(layout.fragments, fragment)
			end += media.size
			layout.validBytes = end
		}
		pos = end
	}
	if !hasMoov {
		return fmp4Layout{}, errors.New("fmp4 stream missing ftyp/moov init segment")
	}
	return layout, nil
}

type boxHeader struct {
	typ string
	// size counts the header and the content.
	size, headerBytes int64
}

// readBoxHeaderAt reads the header of the box at pos. ok is false when no
// complete box starts there and ends within limit.
func readBoxHeaderAt(r io.ReaderAt, pos, limit int64) (header boxHeader, ok bool, err error) {
	var raw [16]byte
	n := min(int64(len(raw)), limit-pos)
	if n < 8 {
		return boxHeader{}, false, nil
	}
	if _, err := r.ReadAt(raw[:n], pos); err != nil {
		return boxHeader{}, false, err
	}
	header, ok = parseBoxHeader(raw[:n])
	return header, ok && header.size <= limit-pos, nil
}

// parseBoxHeader reads the header at the start of data, which can end before
// the content of the box.
func parseBoxHeader(data []byte) (boxHeader, bool) {
	if len(data) < 8 {
		return boxHeader{}, false
	}
	header := boxHeader{typ: string(data[4:8]), size: int64(binary.BigEndian.Uint32(data)), headerBytes: 8}
	if header.size == 1 {
		// The size of a large box follows its type.
		if len(data) < 16 {
			return boxHeader{}, false
		}
		large := binary.BigEndian.Uint64(data[8:])
		if large > math.MaxInt64 {
			return boxHeader{}, false
		}
		header.size, header.headerBytes = int64(large), 16
	}
	return header, header.size >= header.headerBytes
}

// eachBox calls fn with the type and the content of each box in data. The
// content shares the memory of data.
func eachBox(data []byte, fn func(typ string, body []byte) error) error {
	for len(data) > 0 {
		header, ok := parseBoxHeader(data)
		if !ok || header.size > int64(len(data)) {
			return errDamagedBox
		}
		if err := fn(header.typ, data[header.headerBytes:header.size]); err != nil {
			return err
		}
		data = data[header.size:]
	}
	return nil
}

func parseMoof(moof []byte) (fmp4Fragment, error) {
	var fragment fmp4Fragment
	var ticks uint64
	err := eachBox(moof, func(typ string, traf []byte) error {
		if typ != "traf" {
			return nil
		}
		return eachBox(traf, func(typ string, body []byte) error {
			switch typ {
			case "tfdt":
				base, err := tfdtTime(body)
				if err != nil {
					return err
				}
				ticks = binary.BigEndian.Uint64(base)
				fragment.baseDecodeTime = ticks
			case "trun":
				samples, err := parseTrun(body)
				if err != nil {
					return err
				}
				if len(fragment.sampleOffsetsMs) == 0 && len(samples) > 0 {
					fragment.startsWithSync = samples[0].flags&nonSyncSampleFlag == 0
				}
				for _, sample := range samples {
					fragment.sampleOffsetsMs = append(fragment.sampleOffsetsMs, int64(ticks/ticksPerMs))
					ticks += uint64(sample.durationTicks)
				}
			}
			return nil
		})
	})
	fragment.startMs = int64(fragment.baseDecodeTime / ticksPerMs)
	fragment.endMs = int64(ticks / ticksPerMs)
	return fragment, err
}

// tfdtTime is the part of a `tfdt` box that holds the time of the first sample.
func tfdtTime(body []byte) ([]byte, error) {
	if len(body) != 12 || body[0] != 1 {
		return nil, errDamagedBox
	}
	return body[4:], nil
}

type trunSample struct {
	durationTicks, flags uint32
}

// parseTrun reads the samples of a `trun` box. It accepts only the fields that
// buildFragment writes, because every file of the recorder comes from there.
func parseTrun(body []byte) ([]trunSample, error) {
	if len(body) < 8 {
		return nil, errDamagedBox
	}
	if flags := binary.BigEndian.Uint32(body) & 0x00ffffff; flags != trunFlags {
		return nil, fmt.Errorf("%w: unexpected trun flags %#x", errDamagedBox, flags)
	}
	count := int64(binary.BigEndian.Uint32(body[4:]))
	const entries = 12 // the flags, the count, and data_offset
	if int64(len(body)) != entries+count*trunEntryBytes {
		return nil, errDamagedBox
	}
	samples := make([]trunSample, count)
	for i := range samples {
		entry := body[entries+i*trunEntryBytes:]
		samples[i] = trunSample{durationTicks: binary.BigEndian.Uint32(entry), flags: binary.BigEndian.Uint32(entry[8:])}
	}
	return samples, nil
}

// sampleAt is the index of the sample that is on screen at offsetMs: the last
// one at or before it, or the first one when none is. offsets is not empty.
func sampleAt(offsets []int64, offsetMs int64) int {
	return max(firstSampleAfter(offsets, offsetMs)-1, 0)
}

// firstSampleAfter is the index of the first sample after offsetMs, or
// len(offsets) when none is.
func firstSampleAfter(offsets []int64, offsetMs int64) int {
	return sort.Search(len(offsets), func(i int) bool { return offsets[i] > offsetMs })
}
