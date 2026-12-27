package artifact

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Thumbnail holds the bytes that represent an artifact in a gallery.
type Thumbnail struct {
	Data []byte
	// MediaType is the type of re-encoded bytes. It is empty when Data is the
	// source itself, whose type the revision states.
	MediaType string
}

// IsSource tells whether the thumbnail is the unchanged source.
func (t Thumbnail) IsSource() bool { return t.MediaType == "" }

// thumbnailJPEGQualities are the qualities that the encoder tries at each size.
var thumbnailJPEGQualities = [...]int{82, 70}

// GenerateThumbnail returns a small representation of an image. It returns the
// source unchanged when the source already fits both limits, and it never makes
// an image larger. An SVG has no raster form here, so a large one is refused.
func GenerateThumbnail(kind leapmuxv1.ArtifactKind, source []byte) (Thumbnail, error) {
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG:
		if len(source) > contracts.MaxArtifactThumbnailBytes {
			return Thumbnail{}, invalid("artifact SVG exceeds thumbnail size limit")
		}
		return Thumbnail{Data: source}, nil
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE:
		return generateRasterThumbnail(source)
	default:
		return Thumbnail{}, invalid("this artifact has no thumbnail representation")
	}
}

func generateRasterThumbnail(source []byte) (Thumbnail, error) {
	config, mediaType, err := decodeRasterConfig(source)
	if err != nil {
		return Thumbnail{}, err
	}
	if config.Width <= contracts.MaxArtifactThumbnailDimension && config.Height <= contracts.MaxArtifactThumbnailDimension &&
		len(source) <= contracts.MaxArtifactThumbnailBytes {
		return Thumbnail{Data: source}, nil
	}
	decoded, err := decodeRaster(mediaType, source)
	if err != nil {
		return Thumbnail{}, err
	}
	scaled := scaleRaster(decoded, config.Width, config.Height, contracts.MaxArtifactThumbnailDimension)
	if mediaType == "image/jpeg" {
		// A browser applies the EXIF orientation of the source. The thumbnail
		// carries no EXIF data, so its pixels must already have that orientation.
		scaled = orientRaster(scaled, jpegOrientation(source))
	}
	return encodeThumbnail(scaled)
}

func decodeRaster(mediaType string, source []byte) (image.Image, error) {
	stream := bytes.NewReader(source)
	var decoded image.Image
	var err error
	switch mediaType {
	case "image/png":
		decoded, err = png.Decode(stream)
	case "image/jpeg":
		decoded, err = jpeg.Decode(stream)
	case "image/gif":
		decoded, err = gif.Decode(stream)
	default:
		if animatedWebP(source) {
			return nil, invalid("animated WebP has no thumbnail representation")
		}
		decoded, err = webp.Decode(stream)
	}
	if err != nil {
		// The header is valid, so the pixel data is the problem of the source.
		return nil, invalid("artifact image has no thumbnail representation: %v", err)
	}
	return decoded, nil
}

// animatedWebP reads the animation bit of an extended WebP header. The decoder
// supports still images only.
func animatedWebP(source []byte) bool {
	const flagsOffset, animationBit = 20, 1 << 1
	return len(source) > flagsOffset && string(source[12:16]) == "VP8X" && source[flagsOffset]&animationBit != 0
}

func scaledLength(length int, scale float64) int {
	return max(1, int(math.Round(float64(length)*scale)))
}

// scaleRaster fits an image of width by height into a square of limit pixels per
// side. The first frame of a GIF can cover only a part of the image, so the frame
// keeps its position inside the scaled canvas.
func scaleRaster(source image.Image, width, height, limit int) *image.RGBA {
	scale := min(1, float64(limit)/float64(max(width, height)))
	canvas := image.NewRGBA(image.Rect(0, 0, scaledLength(width, scale), scaledLength(height, scale)))
	bounds := source.Bounds()
	target := canvas.Bounds()
	if bounds.Dx() != width || bounds.Dy() != height {
		target = image.Rect(
			int(math.Round(float64(bounds.Min.X)*scale)), int(math.Round(float64(bounds.Min.Y)*scale)),
			int(math.Round(float64(bounds.Max.X)*scale)), int(math.Round(float64(bounds.Max.Y)*scale)),
		)
	}
	draw.CatmullRom.Scale(canvas, target, source, bounds, draw.Src, nil)
	return canvas
}

// encodeThumbnail prefers PNG, which keeps transparency and sharp text. An image
// that does not fit as PNG becomes a JPEG on a white background, first with a
// lower quality and then with half the size.
func encodeThumbnail(img *image.RGBA) (Thumbnail, error) {
	levels := []png.CompressionLevel{png.BestSpeed}
	if !img.Opaque() {
		levels = append(levels, png.BestCompression)
	}
	for _, level := range levels {
		var encoded bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: level}).Encode(&encoded, img); err != nil {
			return Thumbnail{}, err
		}
		if encoded.Len() <= contracts.MaxArtifactThumbnailBytes {
			return Thumbnail{Data: encoded.Bytes(), MediaType: "image/png"}, nil
		}
	}
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
	for {
		for _, quality := range thumbnailJPEGQualities {
			var encoded bytes.Buffer
			if err := jpeg.Encode(&encoded, flat, &jpeg.Options{Quality: quality}); err != nil {
				return Thumbnail{}, err
			}
			if encoded.Len() <= contracts.MaxArtifactThumbnailBytes {
				return Thumbnail{Data: encoded.Bytes(), MediaType: "image/jpeg"}, nil
			}
		}
		width, height := flat.Bounds().Dx(), flat.Bounds().Dy()
		if width == 1 && height == 1 {
			return Thumbnail{}, invalid("artifact image exceeds thumbnail size limit")
		}
		flat = scaleRaster(flat, width, height, max(width, height)/2)
	}
}

// jpegOrientation returns the EXIF orientation of a JPEG, from 1 to 8. It returns
// 1, which means upright, when the image states no valid orientation.
func jpegOrientation(source []byte) int {
	const upright = 1
	if len(source) < 2 || source[0] != 0xff || source[1] != 0xd8 {
		return upright
	}
	offset := 2
	for offset < len(source) {
		if source[offset] != 0xff {
			return upright
		}
		for offset < len(source) && source[offset] == 0xff {
			offset++
		}
		if offset >= len(source) {
			return upright
		}
		marker := source[offset]
		offset++
		if marker == 0x00 || marker == 0xda || marker == 0xd9 {
			return upright
		}
		// Standalone markers (TEM and RST0..RST7, plus SOI) carry no length field.
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if offset+2 > len(source) {
			return upright
		}
		length := int(binary.BigEndian.Uint16(source[offset:]))
		if length < 2 || offset+length > len(source) {
			return upright
		}
		if body := source[offset+2 : offset+length]; marker == 0xe1 && bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
			return exifOrientation(body[6:])
		}
		offset += length
	}
	return upright
}

func exifOrientation(tiff []byte) int {
	const upright, orientationTag, entrySize, tiffShort, tiffLong = 1, 0x0112, 12, 3, 4
	if len(tiff) < 8 {
		return upright
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return upright
	}
	directory := uint64(order.Uint32(tiff[4:]))
	if directory+2 > uint64(len(tiff)) {
		return upright
	}
	entries := uint64(order.Uint16(tiff[directory:]))
	for i := range entries {
		start := directory + 2 + i*entrySize
		if start+entrySize > uint64(len(tiff)) {
			return upright
		}
		if order.Uint16(tiff[start:]) != orientationTag {
			continue
		}
		if order.Uint32(tiff[start+4:]) != 1 {
			return upright
		}
		var value uint32
		switch order.Uint16(tiff[start+2:]) {
		case tiffShort:
			value = uint32(order.Uint16(tiff[start+8:]))
		case tiffLong:
			value = order.Uint32(tiff[start+8:])
		default:
			return upright
		}
		if value >= 1 && value <= 8 {
			return int(value)
		}
		return upright
	}
	return upright
}

// orientRaster applies an EXIF orientation. Values from 5 to 8 exchange the width
// and the height.
func orientRaster(source *image.RGBA, orientation int) *image.RGBA {
	if orientation <= 1 || orientation > 8 {
		return source
	}
	width, height := source.Bounds().Dx(), source.Bounds().Dy()
	size := image.Rect(0, 0, width, height)
	if orientation >= 5 {
		size = image.Rect(0, 0, height, width)
	}
	oriented := image.NewRGBA(size)
	for y := range height {
		for x := range width {
			targetX, targetY := x, y
			switch orientation {
			case 2:
				targetX = width - 1 - x
			case 3:
				targetX, targetY = width-1-x, height-1-y
			case 4:
				targetY = height - 1 - y
			case 5:
				targetX, targetY = y, x
			case 6:
				targetX, targetY = height-1-y, x
			case 7:
				targetX, targetY = height-1-y, width-1-x
			case 8:
				targetX, targetY = y, width-1-x
			}
			oriented.SetRGBA(targetX, targetY, source.RGBAAt(x, y))
		}
	}
	return oriented
}
