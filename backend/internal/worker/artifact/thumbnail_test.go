package artifact

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const imageKind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE

// noisyImage defeats every compressor, so its size depends on its dimensions only.
func noisyImage(width, height int, opaque bool) *image.NRGBA {
	random := rand.New(rand.NewPCG(1, 2))
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i := range img.Pix {
		img.Pix[i] = byte(random.Uint32())
		if opaque && i%4 == 3 {
			img.Pix[i] = 0xff
		}
	}
	return img
}

func flatImage(width, height int, fill color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, fill)
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, img))
	return out.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}))
	return out.Bytes()
}

func decodeThumbnail(t *testing.T, thumbnail Thumbnail) image.Image {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(thumbnail.Data))
	require.NoError(t, err)
	assert.Equal(t, thumbnail.MediaType, "image/"+format)
	return img
}

func requireInputError(t *testing.T, err error, text string) {
	t.Helper()
	var input *InputError
	require.ErrorAs(t, err, &input)
	assert.Contains(t, input.Error(), text)
}

func TestGenerateThumbnailScalesProportionally(t *testing.T) {
	t.Parallel()
	animation := &gif.GIF{Config: image.Config{Width: 960, Height: 600}}
	for _, fill := range []color.Color{color.NRGBA{R: 200, A: 255}, color.NRGBA{B: 200, A: 255}} {
		frame := image.NewPaletted(image.Rect(0, 0, 960, 600), color.Palette{fill, color.White})
		animation.Image, animation.Delay = append(animation.Image, frame), append(animation.Delay, 10)
	}
	var animated bytes.Buffer
	require.NoError(t, gif.EncodeAll(&animated, animation))

	for name, tc := range map[string]struct {
		source        []byte
		width, height int
	}{
		"a wide PNG":            {encodePNG(t, flatImage(1920, 1200, color.NRGBA{R: 200, A: 255})), 480, 300},
		"a tall JPEG":           {encodeJPEG(t, flatImage(390, 844, color.NRGBA{R: 200, A: 255})), 222, 480},
		"the first GIF frame":   {animated.Bytes(), 480, 300},
		"an extreme proportion": {encodePNG(t, flatImage(4000, 2, color.NRGBA{R: 200, A: 255})), 480, 1},
		"a still WebP":          {flatWebP(960, 600, color.NRGBA{R: 200, A: 255}), 480, 300},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			thumbnail, err := GenerateThumbnail(imageKind, tc.source)
			require.NoError(t, err)
			require.False(t, thumbnail.IsSource())
			assert.LessOrEqual(t, len(thumbnail.Data), contracts.MaxArtifactThumbnailBytes)
			img := decodeThumbnail(t, thumbnail)
			assert.Equal(t, image.Pt(tc.width, tc.height), img.Bounds().Size())
			red, _, blue, _ := img.At(tc.width/2, tc.height/2).RGBA()
			assert.Greater(t, red, blue, "the thumbnail must show the pixels of the source")
		})
	}
}

func TestGenerateThumbnailKeepsTheOffsetOfAPartialGIFFrame(t *testing.T) {
	t.Parallel()
	frame := image.NewPaletted(image.Rect(500, 0, 1000, 500), color.Palette{color.NRGBA{R: 200, A: 255}, color.White})
	var out bytes.Buffer
	require.NoError(t, gif.EncodeAll(&out, &gif.GIF{
		Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{Width: 1000, Height: 500},
	}))
	thumbnail, err := GenerateThumbnail(imageKind, out.Bytes())
	require.NoError(t, err)
	img := decodeThumbnail(t, thumbnail)
	require.Equal(t, image.Pt(480, 240), img.Bounds().Size())
	_, _, _, left := img.At(60, 120).RGBA()
	_, _, _, right := img.At(420, 120).RGBA()
	assert.Zero(t, left, "the frame does not cover the left half")
	assert.NotZero(t, right)
}

func TestGenerateThumbnailReturnsASmallSourceUnchanged(t *testing.T) {
	t.Parallel()
	limit := contracts.MaxArtifactThumbnailDimension
	atLimit := encodePNG(t, flatImage(limit, limit, color.White))
	thumbnail, err := GenerateThumbnail(imageKind, atLimit)
	require.NoError(t, err)
	assert.True(t, thumbnail.IsSource())
	assert.Equal(t, atLimit, thumbnail.Data)

	pastLimit, err := GenerateThumbnail(imageKind, encodePNG(t, flatImage(limit+1, limit, color.White)))
	require.NoError(t, err)
	assert.False(t, pastLimit.IsSource())
	assert.Equal(t, limit, decodeThumbnail(t, pastLimit).Bounds().Dx())
}

func TestGenerateThumbnailNeverExceedsTheByteLimit(t *testing.T) {
	t.Parallel()
	for name, opaque := range map[string]bool{"opaque noise": true, "transparent noise": false} {
		for _, side := range []int{contracts.MaxArtifactThumbnailDimension, 1600} {
			source := encodePNG(t, noisyImage(side, side, opaque))
			require.Greater(t, len(source), contracts.MaxArtifactThumbnailBytes, "the source must not pass through")
			thumbnail, err := GenerateThumbnail(imageKind, source)
			require.NoError(t, err, name)
			assert.LessOrEqual(t, len(thumbnail.Data), contracts.MaxArtifactThumbnailBytes, name)
			assert.LessOrEqual(t, decodeThumbnail(t, thumbnail).Bounds().Dx(), contracts.MaxArtifactThumbnailDimension, name)
			if side == contracts.MaxArtifactThumbnailDimension {
				assert.Equal(t, "image/jpeg", thumbnail.MediaType, "%s of %d pixels does not fit as PNG", name, side)
			}
		}
	}
}

func TestEncodeThumbnailHalvesAnImageThatDoesNotFit(t *testing.T) {
	t.Parallel()
	source := scaleRaster(noisyImage(2400, 2400, true), 2400, 2400, 2400)
	thumbnail, err := encodeThumbnail(source)
	require.NoError(t, err)
	assert.Equal(t, "image/jpeg", thumbnail.MediaType)
	assert.LessOrEqual(t, len(thumbnail.Data), contracts.MaxArtifactThumbnailBytes)
	assert.Equal(t, image.Pt(1200, 1200), decodeThumbnail(t, thumbnail).Bounds().Size(), "the first smaller size that fits")
}

func TestGenerateThumbnailRefusesAnImageBeforeItDecodesPixels(t *testing.T) {
	t.Parallel()
	header := func(width, height uint32) []byte {
		source := encodePNG(t, flatImage(1, 1, color.White))
		binary.BigEndian.PutUint32(source[16:], width)
		binary.BigEndian.PutUint32(source[20:], height)
		return withPNGHeaderChecksum(source)
	}
	for name, source := range map[string][]byte{
		"too wide":        header(contracts.MaxArtifactRasterDimension+1, 1),
		"too many pixels": header(contracts.MaxArtifactRasterDimension, contracts.MaxArtifactRasterPixels/contracts.MaxArtifactRasterDimension+1),
	} {
		_, err := GenerateThumbnail(imageKind, source)
		require.Error(t, err, name)
		requireInputError(t, err, "dimensions")
	}
	truncated := encodePNG(t, noisyImage(600, 600, true))
	_, err := GenerateThumbnail(imageKind, truncated[:len(truncated)/2])
	requireInputError(t, err, "no thumbnail representation")
}

func TestGenerateThumbnailRefusesAnimatedWebP(t *testing.T) {
	t.Parallel()
	_, err := GenerateThumbnail(imageKind, animatedWebPHeader(1200, 800))
	requireInputError(t, err, "animated WebP has no thumbnail representation")
}

func TestGenerateThumbnailAppliesTheExifOrientation(t *testing.T) {
	t.Parallel()
	// The left half is red. Orientation 6 means that the viewer must turn the
	// image clockwise, which moves the left side to the top.
	img := flatImage(1000, 600, color.NRGBA{B: 255, A: 255})
	for y := range 600 {
		for x := range 500 {
			img.Set(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	source := withExifOrientation(encodeJPEG(t, img), 6)
	thumbnail, err := GenerateThumbnail(imageKind, source)
	require.NoError(t, err)
	turned := decodeThumbnail(t, thumbnail)
	require.Equal(t, image.Pt(288, 480), turned.Bounds().Size())
	red, _, _, _ := turned.At(144, 60).RGBA()
	_, _, blue, _ := turned.At(144, 420).RGBA()
	assert.Greater(t, red, uint32(0xc000), "the left half of the source must be at the top")
	assert.Greater(t, blue, uint32(0xc000))
}

func TestOrientRasterCoversEveryOrientation(t *testing.T) {
	t.Parallel()
	// Mark the top left corner of a 3 by 2 image and follow it.
	want := map[int]image.Point{
		1: {0, 0}, 2: {2, 0}, 3: {2, 1}, 4: {0, 1}, 5: {0, 0}, 6: {1, 0}, 7: {1, 2}, 8: {0, 2},
	}
	for orientation, corner := range want {
		source := image.NewRGBA(image.Rect(0, 0, 3, 2))
		source.Set(0, 0, color.White)
		assert.Equal(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, orientRaster(source, orientation).At(corner.X, corner.Y), "orientation %d", orientation)
	}
}

func TestJPEGOrientationToleratesDamagedExifData(t *testing.T) {
	t.Parallel()
	plain := encodeJPEG(t, flatImage(4, 4, color.White))
	valid := withExifOrientation(plain, 3)
	assert.Equal(t, 3, jpegOrientation(valid))
	assert.Equal(t, 1, jpegOrientation(plain))
	assert.Equal(t, 1, jpegOrientation(withExifOrientation(plain, 9)))

	// Cameras write either byte order, put other tags first, and other segments first.
	entry := func(order binary.AppendByteOrder, tag, value uint16) []byte {
		entry := order.AppendUint16(nil, tag)
		entry = order.AppendUint32(order.AppendUint16(entry, 3), 1)
		return append(order.AppendUint16(entry, value), 0, 0)
	}
	tiff := func(mark string, order binary.AppendByteOrder, entries ...[]byte) []byte {
		data := order.AppendUint32(order.AppendUint16([]byte(mark), 42), 8)
		data = order.AppendUint16(data, uint16(len(entries)))
		return append(data, bytes.Join(entries, nil)...)
	}
	little, big := binary.LittleEndian, binary.BigEndian
	const width, orientation = 0x0100, 0x0112
	for name, tc := range map[string]struct {
		tiff []byte
		want int
	}{
		"little endian":                   {tiff("II", little, entry(little, orientation, 6)), 6},
		"another tag first":               {tiff("MM", big, entry(big, width, 5), entry(big, orientation, 8)), 8},
		"no orientation":                  {tiff("MM", big, entry(big, width, 5)), 1},
		"no entry":                        {tiff("MM", big), 1},
		"an unknown byte order":           {tiff("XX", big, entry(big, orientation, 6)), 1},
		"a directory past the end":        {[]byte("MM\x00\x2a\xff\xff\xff\xff"), 1},
		"more entries than the data hold": {[]byte("MM\x00\x2a\x00\x00\x00\x08\x00\x09"), 1},
	} {
		source := withExifData(plain, tc.tiff)
		assert.Equal(t, tc.want, jpegOrientation(source), name)
		comment := append([]byte{0xff, 0xfe, 0x00, 0x06}, "note"...)
		assert.Equal(t, tc.want, jpegOrientation(slices.Insert(source, 2, comment...)), "%s, after a comment", name)
	}
	for length := range len(valid) {
		assert.NotPanics(t, func() { jpegOrientation(valid[:length]) })
	}

	// Fill 0xff bytes and lengthless markers (TEM 0x01, RST 0xd0..0xd7) before APP1.
	withFill := slices.Insert(valid, 2, 0xff, 0xff, 0x01, 0xff, 0xd0)
	assert.Equal(t, 3, jpegOrientation(withFill), "0xff fill bytes and standalone markers before APP1")

	// TIFF LONG orientation tag (type 4, count 1) in big-endian and little-endian, and invalid type/count.
	longEntry := func(order binary.AppendByteOrder, tag uint16, tagType uint16, count, value uint32) []byte {
		e := order.AppendUint16(nil, tag)
		e = order.AppendUint16(e, tagType)
		e = order.AppendUint32(e, count)
		return order.AppendUint32(e, value)
	}
	assert.Equal(t, 6, jpegOrientation(withExifData(plain, tiff("MM", big, longEntry(big, orientation, 4, 1, 6)))), "big-endian LONG orientation")
	assert.Equal(t, 8, jpegOrientation(withExifData(plain, tiff("II", little, longEntry(little, orientation, 4, 1, 8)))), "little-endian LONG orientation")
	assert.Equal(t, 1, jpegOrientation(withExifData(plain, tiff("MM", big, longEntry(big, orientation, 3, 2, 6<<16)))), "count != 1 must be ignored")
	assert.Equal(t, 1, jpegOrientation(withExifData(plain, tiff("MM", big, longEntry(big, orientation, 2, 1, 6<<16)))), "unsupported TIFF type must be ignored")
}

func TestGenerateThumbnailOfVectorAndUnsupportedKinds(t *testing.T) {
	t.Parallel()
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	thumbnail, err := GenerateThumbnail(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, svg)
	require.NoError(t, err)
	assert.True(t, thumbnail.IsSource())
	assert.Equal(t, svg, thumbnail.Data)
	_, err = GenerateThumbnail(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, []byte(strings.Repeat("x", contracts.MaxArtifactThumbnailBytes+1)))
	requireInputError(t, err, "artifact SVG exceeds thumbnail size limit")

	for ordinal := range leapmuxv1.ArtifactKind_name {
		kind := leapmuxv1.ArtifactKind(ordinal)
		if kind == imageKind || kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG {
			continue
		}
		_, err := GenerateThumbnail(kind, []byte("x"))
		requireInputError(t, err, "this artifact has no thumbnail representation")
	}
}

func withPNGHeaderChecksum(source []byte) []byte {
	// The IHDR chunk starts at 8: length, type, 13 bytes of data, checksum.
	binary.BigEndian.PutUint32(source[29:], crc32.ChecksumIEEE(source[12:29]))
	return source
}

func withExifOrientation(source []byte, orientation uint16) []byte {
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01")
	tiff = binary.BigEndian.AppendUint16(tiff, orientation)
	return withExifData(source, append(tiff, 0, 0, 0, 0, 0, 0))
}

// withExifData adds an EXIF segment directly after the start marker of a JPEG.
func withExifData(source, tiff []byte) []byte {
	body := append([]byte("Exif\x00\x00"), tiff...)
	segment := binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(body)+2))
	segment = append(segment, body...)
	return append(append(append([]byte{}, source[:2]...), segment...), source[2:]...)
}

// flatWebP encodes an image of one color as lossless WebP, because the standard
// library has no encoder. Each prefix code holds one symbol, so a pixel takes no bit.
func flatWebP(width, height int, fill color.NRGBA) []byte {
	var data []byte
	bits := 0
	put := func(value uint32, count int) {
		for i := range count {
			if bits%8 == 0 {
				data = append(data, 0)
			}
			data[bits/8] |= byte(value>>i&1) << (bits % 8)
			bits++
		}
	}
	put(0x2f, 8)
	put(uint32(width-1), 14)
	put(uint32(height-1), 14)
	put(0, 1+3)   // no alpha hint, version 0
	put(0, 1+1+1) // no transform, no color cache, one group of prefix codes
	for _, symbol := range []uint8{fill.G, fill.R, fill.B, fill.A, 0} {
		put(1, 2) // a simple code with one symbol
		put(1, 1) // of 8 bits
		put(uint32(symbol), 8)
	}
	if len(data)%2 == 1 {
		data = append(data, 0)
	}
	chunk := append(binary.LittleEndian.AppendUint32([]byte("VP8L"), uint32(len(data))), data...)
	source := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(chunk)+4))
	return append(append(source, []byte("WEBP")...), chunk...)
}

func animatedWebPHeader(width, height int) []byte {
	chunk := []byte("VP8X\x0a\x00\x00\x00")
	chunk = append(chunk, 1<<1, 0, 0, 0)
	for _, side := range []int{width - 1, height - 1} {
		chunk = append(chunk, byte(side), byte(side>>8), byte(side>>16))
	}
	chunk = append(chunk, []byte("ANIM\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00")...)
	source := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(chunk)+4))
	return append(append(source, []byte("WEBP")...), chunk...)
}
