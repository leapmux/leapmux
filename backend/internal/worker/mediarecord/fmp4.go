package mediarecord

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// fmp4Timescale is 90 kHz (standard MPEG/ISO BMFF video timescale):
	// 1 millisecond = exactly 90 ticks, avoiding rounding drift.
	fmp4Timescale = 90_000
	ticksPerMs    = 90
	// MaxClipBytes caps an extracted fMP4 clip artifact at 10 MiB.
	MaxClipBytes = 10 << 20
	// DefaultFragmentDurationMs is the length of a fragment, and with it the time
	// that a crash can cost. A keyframe after this time ends a fragment, so a
	// source must supply one at least this often. The recorder also writes a
	// fragment when no picture arrives for this time.
	DefaultFragmentDurationMs = 2_000
	// maxFragmentDurationMs ends a fragment without a keyframe. The next fragment
	// then starts with a predicted picture.
	maxFragmentDurationMs = 2 * DefaultFragmentDurationMs
	// defaultSampleDurationMs is the duration of a sample whose end is unknown.
	defaultSampleDurationMs = 33
)

// FMP4Sample is one encoded video access unit written into a CMAF/fMP4 fragment.
type FMP4Sample struct {
	Codec         leapmuxv1.MediaCodec
	CodecConfig   []byte
	EncodedWidth  int
	EncodedHeight int
	OffsetMs      int64
	DurationMs    int64
	Keyframe      bool
	Data          []byte
}

// FMP4Muxer writes a crash-safe CMAF/fMP4 stream: an init segment (`ftyp`+`moov`)
// followed by fragments (`moof`+`mdat`). A decoder can start only at a fragment
// whose first sample is a keyframe.
type FMP4Muxer struct {
	codec       leapmuxv1.MediaCodec
	width       uint16
	height      uint16
	codecConfig []byte
	// annexB means that the encoder gives Annex B pictures (recordingCodecConfig).
	annexB bool
	seqNum uint32

	pending []FMP4Sample
	// nextOffsetMs is the earliest time of the next sample.
	nextOffsetMs int64
}

// NewFMP4Muxer initializes a pure-Go CMAF/fMP4 muxer for H.264, HEVC, or AV1.
func NewFMP4Muxer(codec leapmuxv1.MediaCodec, width, height int, codecConfig []byte) (*FMP4Muxer, error) {
	if codecFourCC(codec) == "" {
		return nil, &ArgumentError{Message: fmt.Sprintf("unsupported fMP4 video codec %v", codec)}
	}
	if len(codecConfig) == 0 {
		return nil, &ArgumentError{Message: "fMP4 video codec configuration is required"}
	}
	if width <= 0 || height <= 0 {
		width, height = 1280, 720
	}
	cfg := append([]byte(nil), codecConfig...)
	return &FMP4Muxer{
		codec:       codec,
		width:       trackSize(width),
		height:      trackSize(height),
		codecConfig: cfg,
	}, nil
}

// trackSize is the largest size that the header of a video track can state for pixels.
func trackSize(pixels int) uint16 { return uint16(min(pixels, math.MaxUint16)) }

// changesSize reports whether a keyframe has another size than the header of the file states.
// Players on a Mac stop at such a picture, and they decode nothing after it. Only a keyframe
// can change the size, and one without a size states no change.
func (m *FMP4Muxer) changesSize(s FMP4Sample) bool {
	return s.Keyframe && s.EncodedWidth > 0 && s.EncodedHeight > 0 &&
		(trackSize(s.EncodedWidth) != m.width || trackSize(s.EncodedHeight) != m.height)
}

// InitSegment returns the serialized `ftyp` + `moov` initialization segment.
func (m *FMP4Muxer) InitSegment() []byte {
	var buf bytes.Buffer
	writeBox(&buf, "ftyp", buildFtypPayload())
	writeBox(&buf, "moov", m.buildMoovPayload())
	return buf.Bytes()
}

// sampleTime is the time of the next sample, for a picture at offsetMs. A
// decode time never goes back, so it is later than the time of the last sample.
func (m *FMP4Muxer) sampleTime(offsetMs int64) int64 {
	return max(offsetMs, m.nextOffsetMs)
}

// fragmentDue reports whether the pending samples form a complete fragment
// before the sample s.
func (m *FMP4Muxer) fragmentDue(s FMP4Sample) bool {
	if len(m.pending) == 0 {
		return false
	}
	span := s.OffsetMs - m.pending[0].OffsetMs
	return span >= maxFragmentDurationMs || (s.Keyframe && span >= DefaultFragmentDurationMs)
}

// AddSample adds one sample to the pending fragment. s.OffsetMs comes from
// sampleTime. The sample before it lasts until that time.
func (m *FMP4Muxer) AddSample(s FMP4Sample) {
	if s.DurationMs <= 0 {
		s.DurationMs = defaultSampleDurationMs
	}
	m.endPending(s.OffsetMs)
	s.Data = append([]byte(nil), s.Data...)
	m.pending = append(m.pending, s)
	m.nextOffsetMs = s.OffsetMs + 1
}

// endPending makes the last pending sample last until endMs.
func (m *FMP4Muxer) endPending(endMs int64) {
	if n := len(m.pending); n > 0 {
		last := &m.pending[n-1]
		last.DurationMs = max(endMs-last.OffsetMs, 1)
	}
}

// pendingBytes is the size of the fragment that FlushFragment returns.
func (m *FMP4Muxer) pendingBytes() int64 {
	if len(m.pending) == 0 {
		return 0
	}
	return int64(moofBytes(len(m.pending))) + mdatBytes(m.pending)
}

// FlushFragment serializes the pending samples into one `moof` + `mdat`
// fragment. It returns nil when no sample is pending.
func (m *FMP4Muxer) FlushFragment() []byte {
	if len(m.pending) == 0 {
		return nil
	}
	m.seqNum++
	frag := buildFragment(m.seqNum, uint64(m.pending[0].OffsetMs)*ticksPerMs, m.pending)
	m.pending = nil
	return frag
}

// ExtractClipFromFile extracts a standalone playable fMP4 clip that shows
// [startOffsetMs, endOffsetMs] of videoPath, and refuses one above maxBytes. The
// clip starts at the last fragment at or before startOffsetMs that a decoder can
// start at, so it can hold earlier pictures.
func ExtractClipFromFile(videoPath string, startOffsetMs, endOffsetMs int64, maxBytes int) ([]byte, error) {
	if startOffsetMs < 0 {
		return nil, &ArgumentError{Message: "start_offset_ms must not be negative"}
	}
	if endOffsetMs < startOffsetMs {
		return nil, &ArgumentError{Message: "end_offset_ms must be greater than or equal to start_offset_ms"}
	}
	if maxBytes <= 0 || maxBytes > MaxClipBytes {
		maxBytes = MaxClipBytes
	}
	f, err := os.Open(videoPath) // #nosec G304 -- validated recording directory path
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, &FailedPreconditionError{Message: "recording has no fMP4 video track"}
		}
		return nil, fmt.Errorf("open recording video: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read recording video: %w", err)
	}
	layout, err := scanFMP4(f, info.Size())
	if err != nil {
		return nil, fmt.Errorf("parse recording video: %w", err)
	}
	if len(layout.fragments) == 0 {
		return nil, &NotFoundError{Message: "recording contains no video fragments"}
	}
	selected := clipFragments(layout.fragments, startOffsetMs, endOffsetMs)
	if len(selected) == 0 {
		return nil, &NotFoundError{Message: "no video fragments cover the requested clip range"}
	}

	size := layout.initBytes
	for _, frag := range selected {
		size += frag.size
	}
	if size > int64(maxBytes) {
		return nil, &FailedPreconditionError{
			Message: fmt.Sprintf("requested clip exceeds the %d MiB limit; choose a shorter range", maxBytes>>20),
		}
	}
	clip := make([]byte, size)
	if _, err := f.ReadAt(clip[:layout.initBytes], 0); err != nil {
		return nil, fmt.Errorf("read recording video: %w", err)
	}
	rest := clip[layout.initBytes:]
	for i, frag := range selected {
		raw := rest[:frag.size]
		rest = rest[frag.size:]
		if _, err := f.ReadAt(raw, frag.offset); err != nil {
			return nil, fmt.Errorf("read clip fragment %d: %w", i, err)
		}
		if err := setFragmentTiming(raw, uint32(i+1), frag.baseDecodeTime-selected[0].baseDecodeTime); err != nil {
			return nil, fmt.Errorf("rewrite clip fragment %d: %w", i, err)
		}
	}
	return clip, nil
}

// clipFragments selects the fragments that show [startMs, endMs]. The first one
// starts with a keyframe, because a decoder cannot start anywhere else.
func clipFragments(frags []fmp4Fragment, startMs, endMs int64) []fmp4Fragment {
	if frags[0].startMs > startMs && frags[0].startMs >= endMs {
		return nil
	}
	first := 0
	for i, frag := range frags {
		if frag.startMs > startMs {
			break
		}
		first = i
	}
	end := first + 1
	for end < len(frags) && frags[end].startMs < endMs {
		end++
	}
	for first > 0 && !frags[first].startsWithSync {
		first--
	}
	return frags[first:end]
}

// ---- ISO BMFF box builders & parsers ----------------------------------------

func codecFourCC(codec leapmuxv1.MediaCodec) string {
	switch codec {
	case leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_H264_CONSTRAINED_BASELINE:
		// AVFoundation decodes no frame of an avc3 or hev1 track. Those types
		// permit parameter sets in the samples, and the keyframes of this
		// recorder hold them. Players accept such keyframes in avc1 and hvc1 also.
		return "avc1"
	case leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444:
		return "hvc1"
	case leapmuxv1.MediaCodec_MEDIA_CODEC_AV1:
		return "av01"
	default:
		return ""
	}
}

func codecConfigBoxType(codec leapmuxv1.MediaCodec) string {
	switch codec {
	case leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_H264_CONSTRAINED_BASELINE:
		return "avcC"
	case leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444:
		return "hvcC"
	case leapmuxv1.MediaCodec_MEDIA_CODEC_AV1:
		return "av1C"
	default:
		return ""
	}
}

func writeBox(w *bytes.Buffer, typ string, payload []byte) {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(8+len(payload)))
	copy(hdr[4:8], typ)
	w.Write(hdr[:])
	w.Write(payload)
}

func writeFullBox(w *bytes.Buffer, typ string, version byte, flags uint32, payload []byte) {
	var buf bytes.Buffer
	buf.WriteByte(version)
	buf.WriteByte(byte(flags >> 16))
	buf.WriteByte(byte(flags >> 8))
	buf.WriteByte(byte(flags))
	buf.Write(payload)
	writeBox(w, typ, buf.Bytes())
}

func buildFtypPayload() []byte {
	var b bytes.Buffer
	b.WriteString("isom")
	_ = binary.Write(&b, binary.BigEndian, uint32(0x00000200))
	for _, brand := range []string{"isom", "iso5", "iso6", "mp41", "cmfc"} {
		b.WriteString(brand)
	}
	return b.Bytes()
}

func (m *FMP4Muxer) buildMoovPayload() []byte {
	var moov bytes.Buffer
	// mvhd (version 0)
	var mvhd bytes.Buffer
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0))             // creation_time
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0))             // modification_time
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(fmp4Timescale)) // timescale
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0))             // duration (fragmented)
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0x00010000))    // rate = 1.0
	_ = binary.Write(&mvhd, binary.BigEndian, uint16(0x0100))        // volume = 1.0
	mvhd.Write(make([]byte, 10))                                     // reserved
	writeIdentityMatrix(&mvhd)
	mvhd.Write(make([]byte, 24))                         // pre_defined
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(2)) // next_track_ID
	writeFullBox(&moov, "mvhd", 0, 0, mvhd.Bytes())

	// mvex -> trex
	var mvex bytes.Buffer
	var trex bytes.Buffer
	_ = binary.Write(&trex, binary.BigEndian, uint32(1)) // track_ID
	_ = binary.Write(&trex, binary.BigEndian, uint32(1)) // default_sample_description_index
	_ = binary.Write(&trex, binary.BigEndian, uint32(0)) // default_sample_duration
	_ = binary.Write(&trex, binary.BigEndian, uint32(0)) // default_sample_size
	_ = binary.Write(&trex, binary.BigEndian, uint32(0)) // default_sample_flags
	writeFullBox(&mvex, "trex", 0, 0, trex.Bytes())
	writeBox(&moov, "mvex", mvex.Bytes())

	// trak
	writeBox(&moov, "trak", m.buildTrakPayload())
	return moov.Bytes()
}

func (m *FMP4Muxer) buildTrakPayload() []byte {
	var trak bytes.Buffer
	// tkhd (flags=3: enabled + in movie)
	var tkhd bytes.Buffer
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))            // creation_time
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))            // modification_time
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(1))            // track_ID
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))            // reserved
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))            // duration
	tkhd.Write(make([]byte, 8))                                     // reserved
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0))            // layer
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0))            // alternate_group
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0))            // volume
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0))            // reserved
	writeIdentityMatrix(&tkhd)                                      // matrix
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(m.width)<<16)  // width (16.16)
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(m.height)<<16) // height (16.16)
	writeFullBox(&trak, "tkhd", 0, 0x000003, tkhd.Bytes())

	// mdia
	var mdia bytes.Buffer
	var mdhd bytes.Buffer
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(fmp4Timescale))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&mdhd, binary.BigEndian, uint16(0x55c4)) // und
	_ = binary.Write(&mdhd, binary.BigEndian, uint16(0))
	writeFullBox(&mdia, "mdhd", 0, 0, mdhd.Bytes())

	var hdlr bytes.Buffer
	_ = binary.Write(&hdlr, binary.BigEndian, uint32(0))
	hdlr.WriteString("vide")
	hdlr.Write(make([]byte, 12))
	hdlr.WriteString("VideoHandler\x00")
	writeFullBox(&mdia, "hdlr", 0, 0, hdlr.Bytes())

	// minf
	var minf bytes.Buffer
	writeFullBox(&minf, "vmhd", 0, 1, make([]byte, 8))
	var dinf, dref bytes.Buffer
	_ = binary.Write(&dref, binary.BigEndian, uint32(1))
	writeFullBox(&dref, "url ", 0, 1, nil)
	writeFullBox(&dinf, "dref", 0, 0, dref.Bytes())
	writeBox(&minf, "dinf", dinf.Bytes())

	// stbl
	var stbl bytes.Buffer
	writeFullBox(&stbl, "stsd", 0, 0, m.buildStsdPayload())
	writeFullBox(&stbl, "stts", 0, 0, make([]byte, 4))
	writeFullBox(&stbl, "stsc", 0, 0, make([]byte, 4))
	writeFullBox(&stbl, "stsz", 0, 0, make([]byte, 8))
	writeFullBox(&stbl, "stco", 0, 0, make([]byte, 4))
	writeBox(&minf, "stbl", stbl.Bytes())

	writeBox(&mdia, "minf", minf.Bytes())
	writeBox(&trak, "mdia", mdia.Bytes())
	return trak.Bytes()
}

func (m *FMP4Muxer) buildStsdPayload() []byte {
	var stsd bytes.Buffer
	_ = binary.Write(&stsd, binary.BigEndian, uint32(1)) // entry_count
	var entry bytes.Buffer
	entry.Write(make([]byte, 6))                          // reserved
	_ = binary.Write(&entry, binary.BigEndian, uint16(1)) // data_reference_index
	entry.Write(make([]byte, 16))                         // pre_defined + reserved
	_ = binary.Write(&entry, binary.BigEndian, m.width)   // width
	_ = binary.Write(&entry, binary.BigEndian, m.height)  // height
	_ = binary.Write(&entry, binary.BigEndian, uint32(0x00480000))
	_ = binary.Write(&entry, binary.BigEndian, uint32(0x00480000))
	_ = binary.Write(&entry, binary.BigEndian, uint32(0)) // reserved
	_ = binary.Write(&entry, binary.BigEndian, uint16(1)) // frame_count
	entry.Write(make([]byte, 32))                         // compressorname
	_ = binary.Write(&entry, binary.BigEndian, uint16(0x0018))
	_ = binary.Write(&entry, binary.BigEndian, int16(-1))
	writeBox(&entry, codecConfigBoxType(m.codec), m.codecConfig)
	writeBox(&stsd, codecFourCC(m.codec), entry.Bytes())
	return stsd.Bytes()
}

func writeIdentityMatrix(w *bytes.Buffer) {
	matrix := [9]uint32{
		0x00010000, 0, 0,
		0, 0x00010000, 0,
		0, 0, 0x40000000,
	}
	for _, v := range matrix {
		_ = binary.Write(w, binary.BigEndian, v)
	}
}

const (
	// trunFlags selects the fields of a `trun` box: data-offset (0x001),
	// sample-duration (0x100), sample-size (0x200), and sample-flags (0x400).
	trunFlags      = 0x000701
	trunEntryBytes = 12
	boxHeaderBytes = 8
)

// moofBytes is the size of the `moof` box of a fragment with samples samples:
// the headers of moof and traf, then mfhd, tfhd, tfdt, and trun.
func moofBytes(samples int) int {
	return 2*boxHeaderBytes + 16 + 16 + 20 + 20 + samples*trunEntryBytes
}

// lastDurationOffset is the position in a fragment of the duration of its last
// sample.
func lastDurationOffset(samples int) int64 {
	return int64(moofBytes(samples) - trunEntryBytes)
}

func mdatBytes(samples []FMP4Sample) int64 {
	size := int64(boxHeaderBytes)
	for _, s := range samples {
		size += int64(len(s.Data))
	}
	return size
}

// durationTicks is a duration in the units of a `trun` entry, which holds at
// most 13 hours.
func durationTicks(ms int64) uint32 {
	return uint32(min(max(ms, 1)*ticksPerMs, math.MaxUint32))
}

func buildFragment(seqNum uint32, baseDecodeTime uint64, samples []FMP4Sample) []byte {
	var moof, mfhd bytes.Buffer
	_ = binary.Write(&mfhd, binary.BigEndian, seqNum)
	writeFullBox(&moof, "mfhd", 0, 0, mfhd.Bytes())

	// tfhd: flags = 0x020000 (default-base-is-moof)
	var traf, tfhd bytes.Buffer
	_ = binary.Write(&tfhd, binary.BigEndian, uint32(1)) // track_ID
	writeFullBox(&traf, "tfhd", 0, 0x020000, tfhd.Bytes())

	// tfdt: version 1 (64-bit baseMediaDecodeTime)
	var tfdt bytes.Buffer
	_ = binary.Write(&tfdt, binary.BigEndian, baseDecodeTime)
	writeFullBox(&traf, "tfdt", 1, 0, tfdt.Bytes())

	var trun bytes.Buffer
	_ = binary.Write(&trun, binary.BigEndian, uint32(len(samples)))
	_ = binary.Write(&trun, binary.BigEndian, int32(moofBytes(len(samples))+boxHeaderBytes)) // data_offset
	for _, s := range samples {
		var flags uint32 = 0x01000000 | nonSyncSampleFlag
		if s.Keyframe {
			flags = 0x02000000 // sync / IDR sample
		}
		_ = binary.Write(&trun, binary.BigEndian, durationTicks(s.DurationMs))
		_ = binary.Write(&trun, binary.BigEndian, uint32(len(s.Data)))
		_ = binary.Write(&trun, binary.BigEndian, flags)
	}
	writeFullBox(&traf, "trun", 0, trunFlags, trun.Bytes())
	writeBox(&moof, "traf", traf.Bytes())

	mdatSize := mdatBytes(samples)
	out := bytes.NewBuffer(make([]byte, 0, int64(moofBytes(len(samples)))+mdatSize))
	writeBox(out, "moof", moof.Bytes())
	_ = binary.Write(out, binary.BigEndian, uint32(mdatSize))
	out.WriteString("mdat")
	for _, s := range samples {
		out.Write(s.Data)
	}
	return out.Bytes()
}

// setFragmentTiming gives the fragment raw a new sequence number and a new
// start.
func setFragmentTiming(raw []byte, seqNum uint32, baseDecodeTime uint64) error {
	header, ok := parseBoxHeader(raw)
	if !ok || header.typ != "moof" || header.size > int64(len(raw)) {
		return errDamagedBox
	}
	return eachBox(raw[header.headerBytes:header.size], func(typ string, body []byte) error {
		switch typ {
		case "mfhd":
			if len(body) < 8 {
				return errDamagedBox
			}
			binary.BigEndian.PutUint32(body[4:], seqNum)
		case "traf":
			return eachBox(body, func(typ string, body []byte) error {
				if typ != "tfdt" {
					return nil
				}
				base, err := tfdtTime(body)
				if err != nil {
					return err
				}
				binary.BigEndian.PutUint64(base, baseDecodeTime)
				return nil
			})
		}
		return nil
	})
}
