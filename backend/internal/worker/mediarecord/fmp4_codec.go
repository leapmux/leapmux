package mediarecord

import (
	"bytes"
	"encoding/binary"
	"math"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// recordingCodecConfig converts a companion's Annex B SPS/PPS to the avcC
// format. An encoder may instead supply an MP4 configuration record. config is nil
// when the keyframe holds no usable configuration.
//
// annexB reports the form of every sample of the encoder: Annex B start codes, or
// the four-byte NAL lengths of a configuration record. Only the configuration tells
// them apart. The length 0x0000_01xx of a NAL unit of 256 to 511 bytes is also a
// start code.
func recordingCodecConfig(sample FMP4Sample) (config []byte, annexB bool) {
	switch sample.Codec {
	case leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED, leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG:
		return nil, false
	case leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_H264_CONSTRAINED_BASELINE:
		if config := sample.CodecConfig; len(config) >= 7 && config[0] == 1 {
			return config, false
		}
		var sps, pps []byte
		for _, stream := range [][]byte{sample.CodecConfig, sample.Data} {
			for _, nalu := range annexBNALUnits(stream) {
				switch nalu[0] & 0x1f {
				case 7:
					if len(nalu) >= 4 && len(nalu) <= math.MaxUint16 {
						sps = nalu
					}
				case 8:
					if len(nalu) <= math.MaxUint16 {
						pps = nalu
					}
				}
			}
			if len(sps) > 0 && len(pps) > 0 {
				config := []byte{1, sps[1], sps[2], sps[3], 0xff, 0xe1}
				config = binary.BigEndian.AppendUint16(config, uint16(len(sps)))
				config = append(config, sps...)
				config = append(config, 1)
				config = binary.BigEndian.AppendUint16(config, uint16(len(pps)))
				return append(config, pps...), true
			}
		}
	case leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444:
		if config := sample.CodecConfig; len(config) >= 23 && config[0] == 1 {
			return config, false
		}
	case leapmuxv1.MediaCodec_MEDIA_CODEC_AV1:
		if config := sample.CodecConfig; len(config) >= 4 && config[0] == 0x81 {
			return config, false
		}
	}
	return nil, false
}

// lengthPrefixedSample converts the start codes of an Annex B picture to the
// four-byte NAL lengths that the recording's avcC specifies.
func lengthPrefixedSample(annexB []byte) []byte {
	nalus := annexBNALUnits(annexB)
	if len(nalus) == 0 {
		return annexB
	}
	data := make([]byte, 0, len(annexB))
	for _, nalu := range nalus {
		data = binary.BigEndian.AppendUint32(data, uint32(len(nalu)))
		data = append(data, nalu...)
	}
	return data
}

func annexBNALUnits(stream []byte) [][]byte {
	prefix := []byte{0, 0, 1}
	first := bytes.Index(stream, prefix)
	if first < 0 || first > 1 || (first == 1 && stream[0] != 0) {
		return nil
	}
	stream = stream[first+len(prefix):]
	var nalus [][]byte
	for {
		next := bytes.Index(stream, prefix)
		if next < 0 {
			if len(stream) > 0 {
				nalus = append(nalus, stream)
			}
			return nalus
		}
		end := next
		if end > 0 && stream[end-1] == 0 {
			end--
		}
		if end > 0 {
			nalus = append(nalus, stream[:end])
		}
		stream = stream[next+len(prefix):]
	}
}
