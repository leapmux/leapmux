package ohmypi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// pictureServer serves each path of pictures with its bytes, and answers any
// other path with a 404.
func pictureServer(t *testing.T, pictures map[string][]byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := pictures[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)
	return server
}

// The Worker loads a picture as omp's own form dialog does: an http or https
// URL from the server, and a file: URL or a path, relative to the working
// directory or absolute, from the file. Each loads as a data URL of the type
// that its bytes show, whatever the server or the name of the file states.
func TestAskPictureLoaderLoadsAPictureAsOmpDoes(t *testing.T) {
	t.Parallel()
	png := testPNG(t, 2, 3)
	server := pictureServer(t, map[string][]byte{"/logo.png": png, "/chart.svg": []byte(testSVG), "/named.gif": png})
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "shots"), 0o755))
	absolute := filepath.Join(dir, "shots", "badge #1.png")
	require.NoError(t, os.WriteFile(absolute, png, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "chart.svg"), []byte(testSVG), 0o600))
	// A drive letter belongs in the path (file:///C:/...), and a literal
	// '#' in a filename must not start a URL fragment.
	fileURL := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(absolute), "/")}
	loader := newAskPictureLoader(dir)
	sources := map[string]askLoadedPicture{
		server.URL + "/logo.png":  {URL: dataURL("image/png", png)},
		server.URL + "/chart.svg": {URL: dataURL("image/svg+xml", []byte(testSVG))},
		server.URL + "/named.gif": {URL: dataURL("image/png", png)},
		"shots/badge #1.png":      {URL: dataURL("image/png", png)},
		"./chart.svg":             {URL: dataURL("image/svg+xml", []byte(testSVG))},
		absolute:                  {URL: dataURL("image/png", png)},
		fileURL.String():          {URL: dataURL("image/png", png)},
	}
	list := make([]string, 0, len(sources))
	for source := range sources {
		list = append(list, source)
	}
	loaded := loader.load(t.Context(), list, contracts.MaxMessageSize)
	assert.Equal(t, sources, loaded)
}

// A picture that does not load states why, so the form shows its card with
// a note in its place, as omp's own form does: a server that answers no
// success, bytes of no picture, more bytes than a picture holds, a path to no
// regular file, and a source of no scheme that omp loads.
func TestAskPictureLoaderStatesWhyAPictureDoesNotLoad(t *testing.T) {
	t.Parallel()
	png := testPNG(t, 1, 1)
	huge := append(append([]byte(nil), png...), make([]byte, askPictureMaxBytes)...)
	server := pictureServer(t, map[string][]byte{"/page.html": []byte("<html></html>"), "/huge.png": huge})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "huge.png"), huge, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder"), 0o755))
	loader := newAskPictureLoader(dir)
	reasons := map[string]string{
		server.URL + "/missing.png": "the server answered 404 Not Found",
		server.URL + "/page.html":   "the bytes are no picture that the form draws",
		server.URL + "/huge.png":    "the picture exceeds 2097152 bytes",
		"huge.png":                  "the picture exceeds 2097152 bytes",
		"notes.txt":                 "the bytes are no picture that the form draws",
		"folder":                    "the picture is no regular file",
		// The operating system states why a file does not open.
		"missing.png":                "",
		"ftp://example.com/logo.png": "",
	}
	sources := make([]string, 0, len(reasons))
	for source := range reasons {
		sources = append(sources, source)
	}
	loaded := loader.load(t.Context(), sources, contracts.MaxMessageSize)
	require.Len(t, loaded, len(reasons))
	for source, reason := range reasons {
		picture := loaded[source]
		assert.Empty(t, picture.URL, source)
		if reason == "" {
			assert.NotEmpty(t, picture.Error, source)
		} else {
			assert.Equal(t, reason, picture.Error, source)
		}
	}
}

// A redirect stays on http or https and never leaves https for http, and a
// picture stops loading at the deadline of its form.
func TestAskPictureLoaderLimitsRedirectsAndTime(t *testing.T) {
	t.Parallel()
	png := testPNG(t, 1, 1)
	target := pictureServer(t, map[string][]byte{"/logo.png": png})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(slow.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-picture":
			http.Redirect(w, r, target.URL+"/logo.png", http.StatusFound)
		case "/to-file":
			http.Redirect(w, r, "file:///etc/hosts", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		}
	}))
	t.Cleanup(redirect.Close)
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/logo.png", http.StatusFound)
	}))
	t.Cleanup(tls.Close)
	loader := newAskPictureLoader(t.TempDir())
	loader.client.Transport = tls.Client().Transport
	loaded := loader.load(t.Context(), []string{redirect.URL + "/to-picture", redirect.URL + "/to-file", redirect.URL + "/loop", tls.URL + "/downgrade"}, contracts.MaxMessageSize)
	assert.Equal(t, askLoadedPicture{URL: dataURL("image/png", png)}, loaded[redirect.URL+"/to-picture"])
	for source, reason := range map[string]string{
		redirect.URL + "/to-file": "the picture redirects from http to file",
		redirect.URL + "/loop":    "the picture redirects more than 5 times",
		tls.URL + "/downgrade":    "the picture redirects from https to http",
	} {
		assert.Empty(t, loaded[source].URL, source)
		assert.Contains(t, loaded[source].Error, reason, source)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	slowPicture := loader.load(ctx, []string{slow.URL + "/logo.png"}, contracts.MaxMessageSize)[slow.URL+"/logo.png"]
	assert.Empty(t, slowPicture.URL)
	assert.Contains(t, slowPicture.Error, context.DeadlineExceeded.Error())
	assert.Less(t, time.Since(started), askPictureLoadTimeout, "the deadline of the form stops the load")
}

// The sources that the Worker loads are the sources of the pictures on named
// cards that are no data URL, each once, in form order. A picture outside a
// card shows as a note, so the Worker loads none.
func TestAskCardPictureSources(t *testing.T) {
	t.Parallel()
	inline := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testPNG(t, 1, 1))
	markup := `<form><img src="outside.png"><booldeck>` +
		`<card name=a><img src="https://example.com/a.png"><img src="` + inline + `"><svg viewBox="0 0 1 1"></svg></card>` +
		`<card name=b><img src="  shots/b.png "><img src="https://example.com/a.png"></card>` +
		`<card><img src="unnamed.png"></card>` +
		`</booldeck></form>`
	assert.Equal(t, []string{"https://example.com/a.png", "shots/b.png"}, askCardPictureSources(markup))
	assert.Empty(t, askCardPictureSources(strings.Repeat("<div>", maxAskFormDepth+1)), "a form that the reader cannot walk loads nothing")
}

// awaitRequest waits for the test server to report its next request.
func awaitRequest(t *testing.T, requested <-chan struct{}) {
	t.Helper()
	select {
	case <-requested:
	case <-time.After(10 * time.Second):
		t.Fatal("the Worker requested no picture")
	}
}

// pausedPictureServer serves one picture once release closes, and reports each
// request on requested.
func pausedPictureServer(t *testing.T, data []byte) (server *httptest.Server, requested <-chan struct{}, release chan<- struct{}) {
	t.Helper()
	asked := make(chan struct{}, 8)
	open := make(chan struct{})
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-open:
			_, _ = w.Write(data)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-open:
		default:
			close(open)
		}
	})
	return server, asked, open
}

// A form whose cards show pictures at an address is published once the
// Worker loaded them: its payload carries each picture as a data URL, and its
// prompt shows them. The form states the `ask` call that started while its
// pictures loaded.
func TestAFormIsPublishedWithTheCardPicturesThatTheWorkerLoads(t *testing.T) {
	t.Parallel()
	png := testPNG(t, 2, 1)
	server, requested, release := pausedPictureServer(t, png)
	r := newRig(t)
	r.agent.workingDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(r.agent.workingDir, "cli.png"), png, 0o600))
	markup := `<form><booldeck>` +
		`<card name=web><p>Ship the web app?</p><img src="` + server.URL + `/web.png" alt="The web app"></card>` +
		`<card name=cli><p>Ship the CLI?</p><img src="cli.png" alt="The CLI"></card>` +
		`</booldeck></form>`
	r.emit(formDialog(t, "form-1", markup))
	awaitRequest(t, requested)
	assert.Zero(t, r.sink.PublishedControlCount(), "the form waits for its pictures")
	r.emit(askFormStart(t, "call_ask", markup))
	close(release)
	waitFor(t, func() bool { return r.sink.PublishedControlCount() == 1 })

	control := r.sink.PublishedControls()[0]
	assert.Equal(t, "form-1", control.RequestID)
	assert.Equal(t, "call_ask", control.SpanID, "the form states the call that started while its pictures loaded")
	assert.Equal(t, int64(1), control.SourceSeq)
	var published map[string]any
	require.NoError(t, json.Unmarshal(control.Payload, &published))
	assert.Equal(t, map[string]any{
		server.URL + "/web.png": map[string]any{"url": dataURL("image/png", png)},
		"cli.png":               map[string]any{"url": dataURL("image/png", png)},
	}, published[askLoadedPicturesField])
	assert.Equal(t, markup, published["html"], "the frame keeps omp's form")
	elicitation := agenttest.ControlPromptOf(ompProvider{}, control.Payload).GetElicitation()
	require.NotNil(t, elicitation)
	require.Len(t, elicitation.GetFieldRules(), 2)
	for index, alt := range []string{"The web app", "The CLI"} {
		pictures := elicitation.GetFieldRules()[index].GetPictures()
		require.Len(t, pictures, 1)
		assert.Equal(t, png, pictures[0].GetData())
		assert.Equal(t, alt, pictures[0].GetAlt())
	}

	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: formReply(t, "form-1", map[string]any{"web": true})}))
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, map[string]any{"web": true}, answers[0]["data"])
}

func TestFormPicturesShareTheWireBudget(t *testing.T) {
	t.Parallel()
	body := []byte(strings.Replace(testSVG, "</svg>", "<!--"+strings.Repeat("x", askPictureMaxBytes-256)+"--></svg>", 1))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(server.Close)
	var cards strings.Builder
	for i := range 7 {
		fmt.Fprintf(&cards, `<card name="c%d"><p>Card %d?</p><img src="%s/%d.svg"></card>`, i, i, server.URL, i)
	}
	r := newRig(t)
	r.emit(formDialog(t, "large", "<form><booldeck>"+cards.String()+"</booldeck></form>"))
	waitFor(t, func() bool { return r.sink.PublishedControlCount() == 1 })
	raw := r.sink.LastPublishedControl().Payload
	require.Less(t, len(raw), contracts.MaxMessageSize)
	prompt := agenttest.ControlPromptOf(ompProvider{}, raw)
	require.Less(t, len(raw)+proto.Size(prompt), contracts.MaxMessageSize)
	rules := prompt.GetElicitation().GetFieldRules()
	require.NotEmpty(t, rules)
	require.Less(t, len(rules), 7)
	assert.Equal(t, "card1", rules[0].GetKey())
	assert.NotEmpty(t, rules[0].GetPictures())
	assert.Contains(t, prompt.GetElicitation().GetSchemaJson(), "cannot show")
}

func TestUnreadableFormCancelsWithoutPublication(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	markup := "<form><label>" + strings.Repeat("x", contracts.MaxMessageSize/64) + strings.Repeat(`<input type=checkbox name=target value=x>`, 64) + "</label></form>"
	r.emit(formDialog(t, "large", markup))
	require.Zero(t, r.sink.PublishedControlCount())
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, true, answers[0]["cancelled"])
	assert.Equal(t, "large", answers[0]["id"])
}

// A card shows why its picture did not load.
func TestAFormShowsACardWhosePictureDoesNotLoad(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.workingDir = t.TempDir()
	r.emit(formDialog(t, "form-1", `<form><booldeck><card name=web><p>Ship it?</p><img src="missing.png" alt="The web app"><p>Tests pass.</p></card></booldeck></form>`))
	waitFor(t, func() bool { return r.sink.PublishedControlCount() == 1 })
	control := r.sink.PublishedControls()[0]
	var published map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(control.Payload, &published))
	var loaded map[string]askLoadedPicture
	require.NoError(t, json.Unmarshal(published[askLoadedPicturesField], &loaded))
	reason := loaded["missing.png"].Error
	require.NotEmpty(t, reason, "the payload states why the picture did not load")
	elicitation := agenttest.ControlPromptOf(ompProvider{}, control.Payload).GetElicitation()
	require.NotNil(t, elicitation, "the form shows the card")
	assert.Empty(t, elicitation.GetFieldRules(), "the card shows no picture")
	var schema struct {
		Properties map[string]struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(elicitation.GetSchemaJson()), &schema))
	assert.Equal(t, "Ship it?", schema.Properties["card1"].Title)
	// Windows already ends the file error with a period.
	if !strings.HasSuffix(reason, ".") {
		reason += "."
	}
	assert.Equal(t, askMarkdownText(`[LeapMux cannot show the picture "The web app": `+reason+`]`)+"\n\nTests pass.", schema.Properties["card1"].Description)
}

// omp withdraws a form while its pictures load: the form is never published.
func TestAFormWithdrawnWhileItsPicturesLoadIsNeverPublished(t *testing.T) {
	t.Parallel()
	server, requested, release := pausedPictureServer(t, testPNG(t, 1, 1))
	r := newRig(t)
	r.emit(formDialog(t, "form-1", `<form><booldeck><card name=web><p>Ship it?</p><img src="`+server.URL+`/web.png"></card></booldeck></form>`))
	awaitRequest(t, requested)
	r.emit(`{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"form-1"}`)
	close(release)
	assert.Never(t, func() bool { return r.sink.PublishedControlCount() > 0 }, 200*time.Millisecond, 5*time.Millisecond)
	err := r.agent.SendRawInput(agent.RawInput{Data: formReply(t, "form-1", map[string]any{"web": true})})
	require.ErrorIs(t, err, agent.ErrControlRequestNotPending)
}
