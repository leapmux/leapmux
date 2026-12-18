package ohmypi

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testPNG encodes a PNG of width by height pixels.
func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewGray(image.Rect(0, 0, width, height))))
	return encoded.Bytes()
}

// testWebP is the header of a lossless WebP of width by height pixels, which
// is all that the type and the size read.
func testWebP(width, height int) []byte {
	data := []byte("RIFF\x00\x00\x00\x00WEBPVP8L\x00\x00\x00\x00\x2f")
	bits := make([]byte, 4)
	binary.LittleEndian.PutUint32(bits, uint32(width-1)|uint32(height-1)<<14)
	return append(data, bits...)
}

func dataURL(mimeType string, data []byte) string {
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// testSVG is an SVG document with a color, whose `#` a plain-text data URL
// must escape.
const testSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4" fill="#123456"/></svg>`

// The form draws a raster picture that the form carries in a data URL, with
// its type, its bytes, its alternative text and its size.
func TestReadAskPictureAcceptsTheRasterTypesOfADataURL(t *testing.T) {
	t.Parallel()
	var jpegData, gifData bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 4, 5)), nil))
	require.NoError(t, gif.Encode(&gifData, image.NewPaletted(image.Rect(0, 0, 6, 7), color.Palette{color.Black, color.White}), nil))
	for name, tc := range map[string]struct {
		mimeType      string
		data          []byte
		width, height int
	}{
		"PNG":  {"image/png", testPNG(t, 2, 3), 2, 3},
		"JPEG": {"image/jpeg", jpegData.Bytes(), 4, 5},
		"GIF":  {"image/gif", gifData.Bytes(), 6, 7},
		"WebP": {"image/webp", testWebP(8, 9), 8, 9},
	} {
		picture, err := readAskPicture(dataURL(tc.mimeType, tc.data), "A logo")
		require.NoError(t, err, name)
		assert.Equal(t, askPicture{MIMEType: tc.mimeType, Data: tc.data, Alt: "A logo", Width: tc.width, Height: tc.height}, picture, name)
	}
}

// A data URL reads as a browser reads it: the type ignores its case and its
// parameters, and the base64 ignores white space and missing padding.
func TestReadAskPictureReadsADataURLAsABrowserDoes(t *testing.T) {
	t.Parallel()
	data := testPNG(t, 1, 1)
	encoded := base64.StdEncoding.EncodeToString(data)
	for name, src := range map[string]string{
		"an upper-case scheme and type":   "DATA:Image/PNG;BASE64," + encoded,
		"a parameter before base64":       "data:image/png;name=logo.png;base64," + encoded,
		"white space around and inside":   "  data:image/png;base64," + encoded[:8] + "\n " + encoded[8:] + "\n",
		"missing padding":                 "data:image/png;base64," + strings.TrimRight(encoded, "="),
		"a percent-encoded base64 letter": "data:image/png;base64," + strings.Replace(encoded, "/", "%2F", 1),
		"percent-encoded bytes":           "data:image/png," + url.PathEscape(string(data)),
		"a fragment after the data":       "data:image/png;base64," + encoded + "#logo",
	} {
		picture, err := readAskPicture(src, "")
		require.NoError(t, err, name)
		assert.Equal(t, data, picture.Data, name)
	}
}

// The form draws no picture that it does not carry, no type other than a
// raster one, and no bytes that are not of the stated type or that exceed the
// limits.
func TestReadAskPictureRefusesAPictureThatTheFormCannotDraw(t *testing.T) {
	t.Parallel()
	small := testPNG(t, 2, 2)
	var jpegData bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil))
	for name, src := range map[string]string{
		"a remote address":            "https://example.com/logo.png",
		"a plain web address":         "http://example.com/logo.png",
		"a file URL":                  "file:///etc/passwd",
		"a local path":                "/tmp/logo.png",
		"a relative path":             "logo.png",
		"another type":                dataURL("image/bmp", small),
		"no type":                     "data:;base64," + base64.StdEncoding.EncodeToString(small),
		"a data URL with no data":     "data:image/png;base64",
		"invalid base64":              "data:image/png;base64,!!!!",
		"bytes of another type":       dataURL("image/png", jpegData.Bytes()),
		"bytes of no image":           dataURL("image/png", []byte("not an image")),
		"a picture too wide":          dataURL("image/png", testPNG(t, askPictureMaxSide+1, 1)),
		"a picture too tall":          dataURL("image/png", testPNG(t, 1, askPictureMaxSide+1)),
		"a picture of too many bytes": dataURL("image/png", append(testPNG(t, 1, 1), make([]byte, askPictureMaxBytes)...)),
	} {
		_, err := readAskPicture(src, "")
		assert.Error(t, err, name)
	}
	picture, err := readAskPicture(dataURL("image/png", testPNG(t, askPictureMaxSide, askPictureMaxSide)), "")
	require.NoError(t, err, "a picture of the largest size")
	assert.Equal(t, askPictureMaxSide, picture.Width)
}

// An SVG picture reads from a data URL in base64 or in plain text, as a
// browser reads it. The form draws it in an <img>, whose secure static mode
// runs no script and loads nothing, so its bytes stay as the form states them.
// It states no size in pixels: the form draws it in a box of its own.
func TestReadAskPictureAcceptsAnSVGDocument(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"base64":                     dataURL("image/svg+xml", []byte(testSVG)),
		"percent-encoded":            "data:image/svg+xml," + url.PathEscape(testSVG),
		"plain text with a charset":  "data:image/svg+xml;charset=utf-8," + strings.ReplaceAll(testSVG, "#", "%23"),
		"an upper-case type":         "data:Image/SVG+XML;base64," + base64.StdEncoding.EncodeToString([]byte(testSVG)),
		"an XML declaration first":   dataURL("image/svg+xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"+testSVG)),
		"a line break in plain text": "data:image/svg+xml," + strings.Replace(strings.ReplaceAll(testSVG, "#", "%23"), "><", ">\n<", 1),
		"a malformed escape kept":    "data:image/svg+xml," + strings.Replace(strings.ReplaceAll(testSVG, "#", "%23"), "</svg>", "<!--%zz--></svg>", 1),
	} {
		picture, err := readAskPicture(src, "A circle")
		require.NoError(t, err, name)
		assert.Equal(t, "image/svg+xml", picture.MIMEType, name)
		assert.Zero(t, picture.Width, name)
		assert.Zero(t, picture.Height, name)
		assert.Equal(t, "A circle", picture.Alt, name)
		assert.Contains(t, string(picture.Data), `fill="#123456"`, name)
	}
}

// An SVG picture is a well-formed XML document whose root is an svg element
// of the SVG namespace, within the byte limit. A browser draws nothing else in
// an <img>.
func TestReadAskPictureRefusesAnSVGThatABrowserCannotDraw(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"an unescaped # ends the data": "data:image/svg+xml," + testSVG,
		"bytes that are no XML":        dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"`)),
		"an unclosed element":          dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><g></svg>`)),
		"a root of no svg element":     dataURL("image/svg+xml", []byte(`<html xmlns="http://www.w3.org/1999/xhtml"/>`)),
		"an svg of no namespace":       dataURL("image/svg+xml", []byte(`<svg viewBox="0 0 1 1"/>`)),
		"an svg of another namespace":  dataURL("image/svg+xml", []byte(`<svg xmlns="urn:example"/>`)),
		"raster bytes":                 dataURL("image/svg+xml", testPNG(t, 1, 1)),
		"SVG bytes of a raster type":   dataURL("image/png", []byte(testSVG)),
		"an SVG of too many bytes":     dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><!--`+strings.Repeat("x", askPictureMaxBytes)+`--></svg>`)),
		"no bytes":                     "data:image/svg+xml,",
	} {
		_, err := readAskPicture(src, "")
		assert.Error(t, err, name)
	}
}
