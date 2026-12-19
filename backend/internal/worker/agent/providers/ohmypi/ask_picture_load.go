package ohmypi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/imageheader"
)

// Loading the pictures of a form's cards.
//
// omp's own form dialog loads each picture of a form when it shows the form
// (packages/coding-agent/src/ui/forms/html-form/media.ts, loadImage, in omp
// 19.6.0 and in its current source): it fetches an http or https URL, and it
// reads a `file:` URL, or any other source as a path relative to the
// session's working directory. The form that omp sends over RPC states the
// source alone, so the Worker loads the picture on the same machine, as omp's
// dialog would, and the published request carries it as a data URL. A fetch
// tells the server nothing that omp's own dialog does not tell it.
//
// omp sets no limit. The Worker loads within these:
//
//   - A picture holds at most askPictureMaxBytes.
//   - The pictures of a form load within askPictureLoadTimeout together.
//   - A redirect goes to http or https alone, never from https to http, and
//     at most askPictureMaxRedirects times.
//   - A file is a regular file.
//
// The bytes load as the type that their header shows, whatever the server or
// the name of the file states, and the form's reader then checks them as it
// checks a data URL (askPictureOf). A picture that does not load states why,
// and the form shows its card with a note in its place, as omp's own form
// shows a picture that does not load.
const (
	// askLoadedPicturesField is the field of a form's published payload that
	// holds the pictures that the Worker loaded for its cards: an object that
	// maps each source that the form states to an askLoadedPicture. omp's
	// frame has no such field. The Worker adds it to the payload that it
	// publishes, and the form's reader reads the pictures from it
	// (askFormRequest).
	askLoadedPicturesField = "leapmuxPictures"
	askPictureLoadTimeout  = 10 * time.Second
	askPictureMaxRedirects = 5
)

// askLoadedPicture is what loading the picture at one source gave: a data URL
// of the picture, or the reason that it did not load.
type askLoadedPicture struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// askPictureLoader loads the pictures at the sources that a form states.
type askPictureLoader struct {
	// client fetches a picture at an http or https URL.
	client *http.Client
	// workingDir resolves a relative path, as omp resolves it against the
	// working directory of its session.
	workingDir string
}

func newAskPictureLoader(workingDir string) askPictureLoader {
	return askPictureLoader{
		client:     &http.Client{Timeout: askPictureLoadTimeout, CheckRedirect: askPictureRedirect},
		workingDir: workingDir,
	}
}

// askPictureRedirect follows a redirect to http or https alone, never from
// https to http, and at most askPictureMaxRedirects times.
func askPictureRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= askPictureMaxRedirects {
		return fmt.Errorf("the picture redirects more than %d times", askPictureMaxRedirects)
	}
	from, to := via[len(via)-1].URL.Scheme, request.URL.Scheme
	if to != "http" && to != "https" || from == "https" && to == "http" {
		return fmt.Errorf("the picture redirects from %s to %s", from, to)
	}
	return nil
}

// Load small batches so the number of sources cannot multiply the memory
// needed for one download. Admit results in card order, regardless of latency.
// The control message carries both the encoded data and the decoded prompt.
func (loader askPictureLoader) load(ctx context.Context, sources []string, budget int) map[string]askLoadedPicture {
	loaded := make(map[string]askLoadedPicture)
	for batch := range slices.Chunk(sources, 4) {
		if ctx.Err() != nil || budget <= 0 {
			break
		}
		pictures := make([]askLoadedPicture, len(batch))
		var group sync.WaitGroup
		for i, source := range batch {
			group.Go(func() {
				encoded, err := loader.loadOne(ctx, source)
				if err != nil {
					pictures[i].Error = err.Error()
					return
				}
				pictures[i].URL = encoded
			})
		}
		group.Wait()
		for i, picture := range pictures {
			// Count the JSON key, quotes and delimiters. The base64 bytes
			// need no escaping. Reserve the same space for the prompt.
			key, _ := json.Marshal(batch[i])
			meta, _ := json.Marshal(askLoadedPicture{Error: picture.Error})
			size := len(key) + len(meta) + len(picture.URL) + 10
			if size > budget {
				continue
			}
			loaded[batch[i]] = picture
			budget -= size
		}
	}
	return loaded
}

// loadOne loads the picture at one source as a data URL.
func (loader askPictureLoader) loadOne(ctx context.Context, source string) (string, error) {
	var data []byte
	var err error
	if scheme, _, found := strings.Cut(source, ":"); found && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")) {
		data, err = loader.fetch(ctx, source)
	} else {
		data, err = loader.read(source)
	}
	if err != nil {
		return "", err
	}
	mimeType, err := askPictureTypeOf(data)
	if err != nil {
		return "", err
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// fetch fetches the picture at an http or https URL.
func (loader askPictureLoader) fetch(ctx context.Context, source string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	response, err := loader.client.Do(request)
	if err != nil {
		return nil, err
	}
	// A read error states the outcome; a close error after it adds nothing.
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("the server answered %s", response.Status)
	}
	return askReadPicture(response.Body)
}

// read reads the picture of a `file:` URL or of a path, which a relative path
// resolves against the working directory.
func (loader askPictureLoader) read(source string) ([]byte, error) {
	path := source
	if strings.HasPrefix(source, "file:") {
		location, err := url.Parse(source)
		if err != nil {
			return nil, err
		}
		path = location.Path
		// A file URL of Windows states the drive after a slash: /C:/logo.png.
		if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		path = filepath.FromSlash(path)
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(loader.workingDir, path)
	}
	file, err := os.OpenFile(path, askPictureReadFlags, 0)
	if err != nil {
		return nil, err
	}
	// The file is only read, so closing it loses nothing.
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the picture is no regular file")
	}
	return askReadPicture(file)
}

// askReadPicture reads the bytes of a picture, at most askPictureMaxBytes.
func askReadPicture(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, askPictureMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > askPictureMaxBytes {
		return nil, fmt.Errorf("the picture exceeds %d bytes", askPictureMaxBytes)
	}
	return data, nil
}

// askPictureTypeOf is the media type that the bytes of a loaded picture show:
// a raster type that their header states, or SVG.
func askPictureTypeOf(data []byte) (string, error) {
	if config, err := imageheader.Read(data); err == nil && askRasterTypes[config.MIMEType] {
		return config.MIMEType, nil
	}
	if askCheckSVG(data) == nil {
		return askSVGType, nil
	}
	return "", errors.New("the bytes are no picture that the form draws")
}

// askPayloadWithPictures is the payload of a form that carries the pictures
// that the Worker loaded for its cards: omp's frame, with
// askLoadedPicturesField.
func askPayloadWithPictures(raw []byte, loaded map[string]askLoadedPicture) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	pictures, err := json.Marshal(loaded)
	if err != nil {
		return nil, err
	}
	fields[askLoadedPicturesField] = pictures
	return json.Marshal(fields)
}

// askCardPictureSources lists the sources of the card pictures that the
// Worker loads: each source of an <img> on a named card that is no data URL,
// once, in form order. A picture outside a card shows as a note, so the
// Worker loads none. It lists none for a form that the reader cannot walk.
func askCardPictureSources(markup string) []string {
	reader, err := walkAskForm(markup, contracts.MaxMessageSize)
	if err != nil {
		return nil
	}
	var sources []string
	seen := make(map[string]bool)
	for _, card := range reader.cards {
		if card.name == "" {
			continue
		}
		for _, block := range card.blocks {
			picture := block.picture
			if picture == nil || picture.svg != nil || askDataSource(picture.src) || seen[picture.src] {
				continue
			}
			seen[picture.src] = true
			sources = append(sources, picture.src)
		}
	}
	return sources
}
