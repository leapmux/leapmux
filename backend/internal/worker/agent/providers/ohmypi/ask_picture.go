package ohmypi

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/leapmux/leapmux/util/imageheader"
)

// The pictures of a swipe card. A card shows its picture so that the reader
// can judge it, and the form of an elicitation draws each picture that the
// form carries itself:
//
//   - The picture is a `data:` URL of a raster image (PNG, JPEG, GIF or WebP)
//     or of an SVG document, or an inline <svg> of the card. The Worker loads
//     a picture at another address, such as an http URL or a local file,
//     before it publishes the form, as a data URL (ask_picture_load.go).
//   - The bytes of a raster image are of the type that the URL states, as
//     their header shows (imageheader.Read), so a URL cannot pass one type
//     off as another. An SVG is a well-formed XML document whose root is an
//     svg element of the SVG namespace.
//   - An SVG needs no sanitizer, and keeps the bytes that the form states.
//     The browser draws it in an <img> element, whose secure static mode runs
//     no script, loads no resource and follows no link, and the form never
//     puts its markup into the page.
//   - The picture holds at most askPictureMaxBytes, and each side of a raster
//     image at most askPictureMaxSide pixels.
//   - The pictures of one form hold at most askPictureMaxPixels together. A
//     browser decodes each raster image whole, so many small files of many
//     pixels each would exhaust the reader's memory. A browser draws an SVG
//     at the size of its box, so an SVG counts as askPictureSVGPixels.
//
// In place of any other picture, the card shows a note that states why the
// form cannot draw it, as omp's own form shows a picture that does not load
// (formCards).
const (
	askPictureMaxBytes  = 2 << 20
	askPictureMaxSide   = 4096
	askPictureMaxPixels = askPictureMaxSide * askPictureMaxSide
	askPictureSVGPixels = 1024 * 1024
	askSVGType          = "image/svg+xml"
	askSVGNamespace     = "http://www.w3.org/2000/svg"
	askXLinkNamespace   = "http://www.w3.org/1999/xlink"
)

// askRasterTypes are the media types of a raster picture that the form draws.
var askRasterTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

// askPicture is one picture of a card: its bytes, their media type, its
// alternative text, and the size in pixels of a raster image. An SVG states
// no size: the form draws it in a box of its own.
type askPicture struct {
	MIMEType      string
	Data          []byte
	Alt           string
	Width, Height int
}

// pixels is what drawing the picture costs a browser.
func (picture askPicture) pixels() int {
	if picture.MIMEType == askSVGType {
		return askPictureSVGPixels
	}
	return picture.Width * picture.Height
}

// askDataSource reports whether the source of a picture is a data URL, which
// the form carries itself. The Worker loads a picture of any other source
// (ask_picture_load.go).
func askDataSource(src string) bool {
	scheme, _, found := strings.Cut(strings.TrimFunc(src, func(character rune) bool { return character <= ' ' }), ":")
	return found && strings.EqualFold(scheme, "data")
}

// readAskPicture reads the picture of an <img> whose source is src, and
// refuses one that the form cannot draw.
func readAskPicture(src, alt string) (askPicture, error) {
	mimeType, data, err := askDataURL(src)
	if err != nil {
		return askPicture{}, err
	}
	return askPictureOf(mimeType, data, alt)
}

// askDataURL reads a data URL as a browser reads it: the URL parser trims the
// controls and the spaces around the URL, removes each tab and line break,
// and ends the URL at its fragment. The data: URL processor of Fetch then
// percent-decodes the body, and decodes base64 when the media type ends with
// `;base64`.
func askDataURL(src string) (string, []byte, error) {
	src = strings.TrimFunc(src, func(character rune) bool { return character <= ' ' })
	src = strings.Map(func(character rune) rune {
		if character == '\t' || character == '\n' || character == '\r' {
			return -1
		}
		return character
	}, src)
	scheme, rest, found := strings.Cut(src, ":")
	if !found || !strings.EqualFold(scheme, "data") {
		return "", nil, errors.New("the picture is no data URL")
	}
	rest, _, _ = strings.Cut(rest, "#")
	header, body, found := strings.Cut(rest, ",")
	if !found {
		return "", nil, errors.New("the data URL of the picture states no data")
	}
	parameters := strings.Split(header, ";")
	mimeType := strings.ToLower(strings.TrimFunc(parameters[0], askHTMLSpace))
	encoded := len(parameters) > 1 && strings.EqualFold(strings.TrimFunc(parameters[len(parameters)-1], askHTMLSpace), "base64")
	// A base64 body takes 4 characters for every 3 bytes, and a plain body
	// takes at most 3 characters for a byte.
	if encoded && len(body)/4*3 > askPictureMaxBytes+3 || !encoded && len(body)/3 > askPictureMaxBytes {
		return "", nil, fmt.Errorf("the picture exceeds %d bytes", askPictureMaxBytes)
	}
	data := askPercentDecode(body)
	if !encoded {
		return mimeType, data, nil
	}
	data, err := askForgivingBase64(string(data))
	if err != nil {
		return "", nil, err
	}
	return mimeType, data, nil
}

// askPercentDecode decodes each `%` and two hex digits to its byte, as the
// URL standard does, and keeps a `%` that no two hex digits follow.
func askPercentDecode(text string) []byte {
	decoded := make([]byte, 0, len(text))
	for index := 0; index < len(text); index++ {
		if text[index] == '%' && index+2 < len(text) {
			if value, err := strconv.ParseUint(text[index+1:index+3], 16, 8); err == nil {
				decoded = append(decoded, byte(value))
				index += 2
				continue
			}
		}
		decoded = append(decoded, text[index])
	}
	return decoded
}

// askPictureOf reads data as a picture of the given media type, and refuses
// a picture that the form cannot draw.
func askPictureOf(mimeType string, data []byte, alt string) (askPicture, error) {
	if len(data) == 0 {
		return askPicture{}, errors.New("the picture holds no bytes")
	}
	if len(data) > askPictureMaxBytes {
		return askPicture{}, fmt.Errorf("the picture exceeds %d bytes", askPictureMaxBytes)
	}
	if mimeType == askSVGType {
		if err := askCheckSVG(data); err != nil {
			return askPicture{}, err
		}
		return askPicture{MIMEType: mimeType, Data: data, Alt: alt}, nil
	}
	if !askRasterTypes[mimeType] {
		return askPicture{}, fmt.Errorf("the picture is of the type %q, which the form does not draw", mimeType)
	}
	config, err := imageheader.Read(data)
	if err != nil {
		return askPicture{}, fmt.Errorf("the picture is no readable image: %w", err)
	}
	if config.MIMEType != mimeType {
		return askPicture{}, fmt.Errorf("the picture states the type %q, but its bytes are %q", mimeType, config.MIMEType)
	}
	if config.Width > askPictureMaxSide || config.Height > askPictureMaxSide {
		return askPicture{}, fmt.Errorf("the picture is %dx%d pixels, more than %d on a side", config.Width, config.Height, askPictureMaxSide)
	}
	return askPicture{MIMEType: mimeType, Data: data, Alt: alt, Width: config.Width, Height: config.Height}, nil
}

// askCheckSVG refuses bytes that a browser does not draw as an SVG image: UTF-8
// text that is no well-formed XML, or whose root is no svg element of the SVG
// namespace.
func askCheckSVG(data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("the SVG picture is no UTF-8 text")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	rooted := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the SVG picture is no well-formed XML: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || rooted {
			continue
		}
		if start.Name.Local != "svg" || start.Name.Space != askSVGNamespace {
			return errors.New("the root of the SVG picture is no svg element of the SVG namespace")
		}
		rooted = true
	}
	if !rooted {
		return errors.New("the SVG picture holds no svg element")
	}
	return nil
}

// askInlineSVG is the SVG document of an inline <svg> of the form: its markup,
// with the namespaces that HTML leaves out and an XML document needs.
func askInlineSVG(node *html.Node) ([]byte, error) {
	var markup bytes.Buffer
	if err := html.Render(&markup, node); err != nil {
		return nil, fmt.Errorf("the inline SVG picture does not render: %w", err)
	}
	var namespaces string
	if !slices.ContainsFunc(node.Attr, func(attribute html.Attribute) bool {
		return attribute.Namespace == "" && attribute.Key == "xmlns"
	}) {
		namespaces += ` xmlns="` + askSVGNamespace + `"`
	}
	if bytes.Contains(markup.Bytes(), []byte("xlink:")) && !slices.ContainsFunc(node.Attr, func(attribute html.Attribute) bool {
		return attribute.Namespace == "xmlns" && attribute.Key == "xlink"
	}) {
		namespaces += ` xmlns:xlink="` + askXLinkNamespace + `"`
	}
	return append([]byte("<svg"+namespaces), bytes.TrimPrefix(markup.Bytes(), []byte("<svg"))...), nil
}

// askForgivingBase64 decodes base64 as the data URL of a browser does
// ("forgiving-base64 decode"): it ignores ASCII white space, and accepts
// missing padding.
func askForgivingBase64(text string) ([]byte, error) {
	text = strings.Map(func(character rune) rune {
		switch character {
		case ' ', '\t', '\n', '\f', '\r':
			return -1
		}
		return character
	}, text)
	if len(text)%4 == 0 {
		text = strings.TrimSuffix(strings.TrimSuffix(text, "="), "=")
	}
	data, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("the data URL of the picture is no valid base64: %w", err)
	}
	return data, nil
}
