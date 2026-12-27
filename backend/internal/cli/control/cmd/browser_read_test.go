package cmd

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// answerActivity makes a fake Worker answer the activity query with entries.
func answerActivity(entries ...*leapmuxv1.BrowserActivityEntry) func([]byte) (proto.Message, error) {
	return func([]byte) (proto.Message, error) {
		return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Activity{
			Activity: &leapmuxv1.BrowserActivityResult{Entries: entries},
		}}, nil
	}
}

// `log` prints one line per entry, oldest first: the time, the agent, the
// verb, the element, the site, and the result. Text from a page never reaches
// the terminal as an escape sequence.
func TestBrowserLog_PrintsEachEntry(t *testing.T) {
	at := time.Date(2026, 12, 4, 14, 3, 27, 0, time.Local).UnixMilli()
	agentID := fullTestID("agent")
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerActivity(
			&leapmuxv1.BrowserActivityEntry{Seq: 1, TimeUnixMs: at, AgentId: agentID, Verb: "goto", Origin: "https://github.com", Result: "ok"},
			&leapmuxv1.BrowserActivityEntry{
				Seq: 2, TimeUnixMs: at + 2000, AgentId: agentID, Verb: "click", Origin: "https://github.com", Ref: "e5",
				Element: "button \"Sign in\x1b[31m\"", Result: "the user denied this action",
			},
		),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "log")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 3, o.Stdout)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]", lines[0])
	short := cli.ShortID(agentID)
	assert.Equal(t, "14:03:27 agent "+short+" goto on https://github.com: ok", lines[1])
	assert.True(t, strings.HasPrefix(lines[2], "14:03:29 agent "+short+` click e5 button "Sign in`), lines[2])
	assert.True(t, strings.HasSuffix(lines[2], `" on https://github.com: the user denied this action`), lines[2])
	assert.NotContains(t, lines[2], "\x1b", "text from a page cannot reach the terminal as an escape sequence")

	data := runControl(t, "browser", "log").Data(t)
	entries, ok := data["entries"].([]any)
	require.True(t, ok)
	require.Len(t, entries, 2)
	assert.Equal(t, map[string]any{
		"seq": float64(1), "time_unix_ms": float64(at), "agent_id": agentID, "verb": "goto", "origin": "https://github.com", "result": "ok",
	}, entries[0])
}

// An empty log says so; the envelope holds an empty list, never null. log has
// no quiet form, and a negative --limit sends nothing.
func TestBrowserLog_RefusesWhatItCannotPrint(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerActivity(),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "log")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno activity\n", o.Stdout)
	data := runControl(t, "browser", "log").Data(t)
	assert.Equal(t, []any{}, data["entries"])

	calls := len(w.methods())
	runControl(t, "browser", "log", "--limit", "-1").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "log", "-q").requireFailure(t, cli.CodeUsage)
	assert.Len(t, w.methods(), calls, "a refused command line sends nothing")
}

// A user's entry, which has no agent, reads as the user's.
func TestBrowserActivityEntryView_NamesTheUserWithoutAnAgent(t *testing.T) {
	at := time.Date(2026, 12, 4, 8, 0, 0, 0, time.Local).UnixMilli()
	assert.Equal(t, "08:00:00 user reload: ok", browserActivityEntryView{TimeUnixMS: at, Verb: "reload", Result: "ok"}.line())
}

// testDownloads is the list of downloads that the fake Worker reports: one
// complete, one in progress.
func testDownloads() []*leapmuxv1.BrowserDownload {
	return []*leapmuxv1.BrowserDownload{
		{DownloadId: "d1complete000000", FileName: "report.pdf", Url: "http://localhost:5173/report.pdf", Bytes: 12, Complete: true, Path: "/data/browser/downloads/t/report.pdf"},
		{DownloadId: "d2running0000000", FileName: "big.zip", Url: "http://localhost:5173/big.zip", Bytes: 4096},
	}
}

// answerDownloads makes a fake Worker answer the downloads query with
// downloads.
func answerDownloads(downloads ...*leapmuxv1.BrowserDownload) func([]byte) (proto.Message, error) {
	return func([]byte) (proto.Message, error) {
		return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Downloads{
			Downloads: &leapmuxv1.BrowserDownloadsResult{Downloads: downloads},
		}}, nil
	}
}

// answerDownloadChunks makes a fake Worker read content in chunks of size
// bytes from the offset of each request, as ReadBrowserDownload does.
func answerDownloadChunks(content string, size int) func([]byte) (proto.Message, error) {
	return func(payload []byte) (proto.Message, error) {
		var req leapmuxv1.ReadBrowserDownloadRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		from := min(int(req.GetOffset()), len(content))
		to := min(from+size, len(content))
		return &leapmuxv1.ReadBrowserDownloadResponse{Data: []byte(content[from:to]), End: to == len(content)}, nil
	}
}

// recordedDownloadReads decodes every ReadBrowserDownload request that w
// received.
func recordedDownloadReads(t *testing.T, w *fakeBrowserWorker) []*leapmuxv1.ReadBrowserDownloadRequest {
	t.Helper()
	var out []*leapmuxv1.ReadBrowserDownloadRequest
	for _, call := range w.recorded(leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.ReadBrowserDownloadRequest{}).(*leapmuxv1.ReadBrowserDownloadRequest))
	}
	return out
}

// `downloads` prints one line per download and how to save one; the envelope
// holds the path on the Worker, and the quiet form prints the ids.
func TestBrowserDownloads_ListsTheDownloads(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerDownloads(testDownloads()...),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "downloads")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		"d1complete000000 report.pdf (12 bytes, complete) from http://localhost:5173/report.pdf",
		"d2running0000000 big.zip (4096 bytes, in progress) from http://localhost:5173/big.zip",
		`save one with "leapmux browser downloads --save <download-id>"`,
		"",
	}, "\n"), o.Stdout)

	data := runControl(t, "browser", "downloads").Data(t)
	downloads, ok := data["downloads"].([]any)
	require.True(t, ok)
	require.Len(t, downloads, 2)
	assert.Equal(t, map[string]any{
		"download_id": "d1complete000000", "file_name": "report.pdf", "url": "http://localhost:5173/report.pdf",
		"bytes": float64(12), "complete": true, "path": "/data/browser/downloads/t/report.pdf",
	}, downloads[0])

	quiet := runControlText(t, "browser", "downloads", "-q")
	assert.Equal(t, "d1complete000000\nd2running0000000\n", quiet.Stdout)
	assert.Empty(t, w.recorded(leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure), "a list reads no download")
}

// With no download, the text says so, with no hint to save one.
func TestBrowserDownloads_PrintsAnEmptyList(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerDownloads(),
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	o := runControlText(t, "browser", "downloads")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno downloads\n", o.Stdout)
	assert.Equal(t, []any{}, runControl(t, "browser", "downloads").Data(t)["downloads"])
}

// --save without --out copies the download in chunks to a new file under
// .leapmux/tmp/browser/ of the git repository, readable by its owner only,
// named after the browser tab and the download; .leapmux/tmp/ joins
// .git/info/exclude. Each read addresses the tab that the list reached, at the
// offset after the bytes already copied, under its own deadline.
func TestBrowserDownloadsSave_CopiesTheDownloadUnderTheRepositoryTmpDirectory(t *testing.T) {
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755))
	t.Chdir(repo)
	const content = "0123456789ab"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure:      answerDownloads(testDownloads()...),
		leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure: answerDownloadChunks(content, 5),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "downloads", "--save", "d1complete000000").Data(t)
	path, ok := data["path"].(string)
	require.True(t, ok)
	assert.Equal(t, float64(len(content)), data["bytes"])
	wantDir, err := filepath.EvalSymlinks(filepath.Join(repo, ".leapmux", "tmp", "browser"))
	require.NoError(t, err)
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, wantDir, dir)
	assert.True(t, strings.HasPrefix(filepath.Base(path), "browser0-"), path)
	assert.True(t, strings.HasSuffix(filepath.Base(path), "-report.pdf"), path)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, content, string(got))
	if filepath.Separator == '/' {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a download can hold private data, so only the owner reads the file")
	}
	exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Contains(t, string(exclude), ".leapmux/tmp/")

	reads := recordedDownloadReads(t, w)
	require.Len(t, reads, 3)
	for i, wantOffset := range []int64{0, 5, 10} {
		assert.Equal(t, testBrowserTabID, reads[i].GetTabId(), "the reads address the tab that the list reached")
		assert.Equal(t, "d1complete000000", reads[i].GetDownloadId())
		assert.Equal(t, wantOffset, reads[i].GetOffset())
	}
	for _, call := range w.recorded(leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure) {
		assert.Greater(t, call.deadline, defaultInnerRPCTimeout-15*time.Second, "each read has a deadline of its own")
	}

	second := runControl(t, "browser", "downloads", "--save", "d1complete000000").Data(t)
	assert.NotEqual(t, path, second["path"], "a second save never replaces the first file")
}

// --out writes the chosen file, and replaces it when it exists. The text form
// prints the file, and the quiet form its path.
func TestBrowserDownloadsSave_WritesTheChosenFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "new", "report.pdf")
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure:      answerDownloads(testDownloads()...),
		leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure: answerDownloadChunks("%PDF-1.7 fake", 4),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "downloads", "--save", "d1complete000000", "--out", out)
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nsaved report.pdf (13 bytes) to "+out+"\n", o.Stdout)
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "%PDF-1.7 fake", string(got))

	require.NoError(t, os.WriteFile(out, []byte("old"), 0o600))
	quiet := runControlText(t, "browser", "downloads", "--save", "d1complete000000", "--out", out, "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, out+"\n", quiet.Stdout)
	got, err = os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "%PDF-1.7 fake", string(got), "a chosen file is replaced")
}

// A download that the tab does not have fails with not_found, and a download
// that the Worker refuses to read, such as one in progress, fails with exit
// code 5. Neither leaves a file behind.
func TestBrowserDownloadsSave_LeavesNoFileWhenTheCopyFails(t *testing.T) {
	inProgress := func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the download is still in progress")
	}
	noData := func([]byte) (proto.Message, error) {
		return &leapmuxv1.ReadBrowserDownloadResponse{}, nil
	}
	for _, tc := range []struct {
		name       string
		downloadID string
		read       func([]byte) (proto.Message, error)
		want       cli.Code
		message    string
	}{
		{"an unknown download", "nope", nil, cli.CodeNotFound, `this browser tab has no download "nope"`},
		{"a download in progress", "d2running0000000", inProgress, cli.CodeBrowserRefused, "the download is still in progress"},
		{"a read that returns nothing before the end", "d1complete000000", noData, cli.CodeInternal, "the Worker returned no data at offset 0 before the end of the download"},
	} {
		for _, chosen := range []bool{false, true} {
			name := tc.name
			if chosen {
				name += " with --out"
			}
			t.Run(name, func(t *testing.T) {
				repo := t.TempDir()
				require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755))
				t.Chdir(repo)
				w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
					leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerDownloads(testDownloads()...),
				}}
				if tc.read != nil {
					w.setAnswer(leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, tc.read)
				}
				startBrowserIPC(t, &recordingHub{}, w)
				args := []string{"browser", "downloads", "--save", tc.downloadID}
				out := filepath.Join(repo, "out", "file.bin")
				if chosen {
					args = append(args, "--out", out)
				}
				f := runControl(t, args...).requireFailure(t, tc.want)
				assert.Contains(t, f.Message, tc.message)
				_, err := os.Stat(out)
				assert.ErrorIs(t, err, os.ErrNotExist, "no chosen file: %v", err)
				entries, err := os.ReadDir(filepath.Join(repo, ".leapmux", "tmp", "browser"))
				if err == nil {
					assert.Empty(t, entries, "no file in the output directory")
				} else {
					assert.ErrorIs(t, err, os.ErrNotExist, err)
				}
				if tc.read == nil {
					assert.Empty(t, recordedDownloadReads(t, w), "an unknown download reads nothing")
				}
			})
		}
	}
}

// --out needs --save, and neither may be empty; each refusal sends nothing.
func TestBrowserDownloads_RefusesAnInvalidCommandLine(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"--out", "x.pdf"}, "--out needs --save"},
		{[]string{"--save", " "}, "--save is empty"},
		{[]string{"--save", "d1complete000000", "--out", " "}, "--out is empty"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser", "downloads"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

func TestBrowserDownloadOutputName(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 45, 12, 123e6, time.UTC)
	for fileName, want := range map[string][2]string{
		"report.pdf":     {"browser0-20261204T104512.123Z-report", ".pdf"},
		"archive.tar.gz": {"browser0-20261204T104512.123Z-archive.tar", ".gz"},
		"README":         {"browser0-20261204T104512.123Z-README", ""},
		"보고서.pdf":        {"browser0-20261204T104512.123Z-___", ".pdf"},
		"a b.txt":        {"browser0-20261204T104512.123Z-a_b", ".txt"},
		// A name that is all extension keeps it, with no stem after the time.
		".bashrc": {"browser0-20261204T104512.123Z", ".bashrc"},
		"":        {"browser0-20261204T104512.123Z", ""},
		// The extension is a page's choice too, so it is made safe as well.
		"x.p df": {"browser0-20261204T104512.123Z-x", ".p_df"},
	} {
		base, ext := browserDownloadOutputName(testBrowserTabID, fileName, now)
		assert.Equal(t, want, [2]string{base, ext}, fileName)
	}
}

// A streamed file takes the next free name, as a file in memory does, and
// an error of the writer returns as it is and leaves no file.
func TestPlaceBrowserStream(t *testing.T) {
	t.Chdir(t.TempDir())
	write := func(content string) func(io.Writer) error {
		return func(w io.Writer) error {
			_, err := io.WriteString(w, content)
			return err
		}
	}
	first, err := placeBrowserStream("", "browser0-x", ".bin", write("one"))
	require.NoError(t, err)
	second, err := placeBrowserStream("", "browser0-x", ".bin", write("two"))
	require.NoError(t, err)
	assert.Equal(t, "browser0-x.bin", filepath.Base(first))
	assert.Equal(t, "browser0-x-2.bin", filepath.Base(second))
	got, err := os.ReadFile(first)
	require.NoError(t, err)
	assert.Equal(t, "one", string(got))

	refusal := cli.Newf(cli.CodeBrowserRefused, "the download is still in progress")
	_, err = placeBrowserStream("", "browser0-y", ".bin", func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return refusal
	})
	assert.Same(t, refusal, err, "the writer's error keeps its code")
	_, err = os.Stat(filepath.Join(filepath.Dir(first), "browser0-y.bin"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the reserved name is released: %v", err)

	chosen := filepath.Join(t.TempDir(), "chosen.bin")
	require.NoError(t, os.WriteFile(chosen, []byte("old"), 0o600))
	_, err = placeBrowserStream(chosen, "unused", ".bin", func(io.Writer) error { return refusal })
	assert.Same(t, refusal, err)
	got, err = os.ReadFile(chosen)
	require.NoError(t, err)
	assert.Equal(t, "old", string(got), "a failed copy leaves the chosen file as it was")
}

// A read leaf checks its arguments and flags before any connection opens:
// each refusal is a usage error that states why, and the command sends
// nothing.
func TestBrowserReadLeaves_RefuseAnInvalidCommandLine(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"snapshot", "--depth", "-1"}, "--depth must be 0 or more"},
		{[]string{"snapshot", "--max-chars", "-1"}, "--max-chars must be 0 or more"},
		{[]string{"find", " "}, "the text is empty"},
		{[]string{"find", "Save", "--limit", "-1"}, "--limit must be 0 or more"},
		{[]string{"get", "attr", " ", "e5"}, "the attribute name is empty"},
		{[]string{"get", "value", "e3", "--page", " "}, "--page is empty"},
		{[]string{"is", "checked", "5"}, `"5" is not a ref`},
		{[]string{"console", "--level", "loud"}, `--level must be one of debug, info, warning, error; got "loud"`},
		{[]string{"console", "--limit", "-1"}, "--limit must be 0 or more"},
		{[]string{"network", "--limit", "-1"}, "--limit must be 0 or more"},
		{[]string{"network", "show", " "}, "the request id is empty"},
		{[]string{"network", "show", "1000.5", "--max-body-bytes", "10"}, "--max-body-bytes needs --bodies"},
		{[]string{"network", "show", "1000.5", "--bodies", "--out-dir", " "}, "--out-dir is empty"},
		{[]string{"network", "show", "1000.5", "--bodies", "--max-body-bytes", "-1"}, "--max-body-bytes must be 0 or more"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// answerInspect makes a fake Worker answer InspectBrowser with result, for the
// default target.
func answerInspect(result func(*leapmuxv1.InspectBrowserResponse)) func([]byte) (proto.Message, error) {
	return func([]byte) (proto.Message, error) {
		resp := &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget()}
		result(resp)
		return resp, nil
	}
}

// `snapshot` prints the header, the outline without its trailing newline, and,
// for a truncated outline, the Worker's hint to narrow it. Escape sequences
// from the page never reach the terminal.
func TestBrowserSnapshot_PrintsTheOutlineAndHowToNarrowIt(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
			r.Result = &leapmuxv1.InspectBrowserResponse_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotResult{
				Text:      "- main\n  - button \"Save\x1b[2J\" [ref=e5]\n",
				Truncated: true,
				Hint:      "pass --interactive, or --ref with --depth",
			}}
		}),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "snapshot")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(o.Stdout, "\n")
	require.Len(t, lines, 5, o.Stdout)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]", lines[0])
	assert.Equal(t, "- main", lines[1])
	assert.True(t, strings.HasPrefix(lines[2], `  - button "Save`), lines[2])
	assert.True(t, strings.HasSuffix(lines[2], `" [ref=e5]`), lines[2])
	assert.NotContains(t, o.Stdout, "\x1b", "text from a page cannot reach the terminal as an escape sequence")
	assert.Equal(t, "truncated: pass --interactive, or --ref with --depth", lines[3])
	assert.Empty(t, lines[4])

	data := runControl(t, "browser", "snapshot").Data(t)
	assert.Equal(t, true, data["truncated"])
	assert.Equal(t, "pass --interactive, or --ref with --depth", data["hint"])

	runControl(t, "browser", "snapshot", "-q").requireFailure(t, cli.CodeUsage)
}

// `find` prints each element with its ref, role, name, and the named element
// around it; with none, it says so, and the envelope holds an empty list. A
// truncated result says how to narrow it, and the quiet form prints the refs.
func TestBrowserFind_PrintsEachElement(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
			r.Result = &leapmuxv1.InspectBrowserResponse_Find{Find: &leapmuxv1.BrowserFindResult{
				Elements: []*leapmuxv1.BrowserFoundElement{
					{Ref: "e5", Role: "button", Name: "Save", Context: `  - dialog "Settings" `},
					{Ref: "e9", Role: "link", Name: "Save as"},
				},
				Truncated: true,
			}}
		}),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "find", "save")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		`e5 button "Save" in: dialog "Settings"`,
		`e9 link "Save as"`,
		"more elements match; raise --limit, or give a longer text or --role",
		"",
	}, "\n"), o.Stdout)
	quiet := runControlText(t, "browser", "find", "save", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "e5\ne9\n", quiet.Stdout)

	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
		r.Result = &leapmuxv1.InspectBrowserResponse_Find{Find: &leapmuxv1.BrowserFindResult{}}
	}))
	o = runControlText(t, "browser", "find", "nothing")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno element matches\n", o.Stdout)
	data := runControl(t, "browser", "find", "nothing").Data(t)
	assert.Equal(t, []any{}, data["elements"], "the envelope holds an empty list, never null")
	assert.Equal(t, false, data["truncated"])
}

// `get box` prints the box as four numbers, and the envelope holds it; a
// multi-line value keeps its lines but loses its trailing newline.
func TestBrowserGet_PrintsTheBoxAndTheValue(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
			r.Result = &leapmuxv1.InspectBrowserResponse_Read{Read: &leapmuxv1.BrowserReadResult{
				Present: true, Box: &leapmuxv1.BrowserRect{X: 10.5, Y: 0, Width: 80, Height: 32.25},
			}}
		}),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "get", "box", "e5")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nx=10.5 y=0 width=80 height=32.25\n", o.Stdout)
	data := runControl(t, "browser", "get", "box", "e5").Data(t)
	assert.Equal(t, map[string]any{"x": 10.5, "y": float64(0), "width": float64(80), "height": 32.25}, data["box"])
	assert.Equal(t, "box", data["field"])
	assert.Equal(t, "e5", data["ref"])

	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
		r.Result = &leapmuxv1.InspectBrowserResponse_Read{Read: &leapmuxv1.BrowserReadResult{Value: "first line\nsecond line\n", Present: true}}
	}))
	o = runControlText(t, "browser", "get", "text", "e5")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nfirst line\nsecond line\n", o.Stdout)
	data = runControl(t, "browser", "get", "text", "e5").Data(t)
	assert.NotContains(t, data, "box", "a read without a box states none")
	assert.Equal(t, "first line\nsecond line\n", data["value"], "the envelope keeps the value exactly")
}

// `console` prints each message with its level and where the page logged it,
// says when there is none, and says how to read more of a truncated list.
func TestBrowserConsole_PrintsEachMessage(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
			r.Result = &leapmuxv1.InspectBrowserResponse_Console{Console: &leapmuxv1.BrowserConsoleResult{
				Entries: []*leapmuxv1.BrowserConsoleEntry{
					{Seq: 1, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, Text: "boom", Url: "http://localhost:5173/app.js", Line: 3, TimeUnixMs: 1700000000000},
					{Seq: 2, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING, Text: "slow", Url: "http://localhost:5173/app.js"},
					{Seq: 3, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO, Text: "two\nlines\x1b[0m"},
				},
				Truncated: true,
			}}
		}),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "console")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 5, "a message on two lines prints on one: %s", o.Stdout)
	assert.Equal(t, "[error] boom (http://localhost:5173/app.js:3)", lines[1])
	assert.Equal(t, "[warning] slow (http://localhost:5173/app.js)", lines[2], "a message without a line states its URL alone")
	assert.True(t, strings.HasPrefix(lines[3], "[info] two"), lines[3])
	assert.NotContains(t, lines[3], "\x1b")
	assert.Equal(t, "more messages remain; run the command again, or raise --limit", lines[4])

	data := runControl(t, "browser", "console").Data(t)
	entries, ok := data["entries"].([]any)
	require.True(t, ok)
	require.Len(t, entries, 3)
	assert.Equal(t, map[string]any{
		"seq": float64(1), "level": "error", "text": "boom", "url": "http://localhost:5173/app.js", "line": float64(3), "time_unix_ms": float64(1700000000000),
	}, entries[0])

	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
		r.Result = &leapmuxv1.InspectBrowserResponse_Console{Console: &leapmuxv1.BrowserConsoleResult{}}
	}))
	o = runControlText(t, "browser", "console")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno console messages\n", o.Stdout)
	assert.Equal(t, []any{}, runControl(t, "browser", "console").Data(t)["entries"])
}

// `browser network` prints one line per request: a request without a response
// shows "-" for its status, and a failed one its failure. The quiet form
// prints the request ids, which `network show` takes.
func TestBrowserNetworkList_PrintsEachRequest(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
			r.Result = &leapmuxv1.InspectBrowserResponse_NetworkList{NetworkList: &leapmuxv1.BrowserNetworkListResult{
				Entries: []*leapmuxv1.BrowserNetworkEntry{
					{RequestId: "1000.1", Method: "GET", Url: "http://localhost:5173/", Status: 200, ResourceType: "document", DurationMs: 12, EncodedBytes: 512},
					{RequestId: "1000.2", Method: "POST", Url: "http://localhost:5173/api", Failure: "net::ERR_CONNECTION_REFUSED", DurationMs: 3},
				},
				Truncated: true,
			}}
		}),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "network")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		"1000.1 GET 200 http://localhost:5173/ (document, 12 ms, 512 bytes)",
		"1000.2 POST - http://localhost:5173/api (3 ms, 0 bytes) failed: net::ERR_CONNECTION_REFUSED",
		"more requests remain; run the command again, or raise --limit",
		"",
	}, "\n"), o.Stdout)
	quiet := runControlText(t, "browser", "network", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "1000.1\n1000.2\n", quiet.Stdout)
	data := runControl(t, "browser", "network").Data(t)
	requests, ok := data["requests"].([]any)
	require.True(t, ok)
	require.Len(t, requests, 2)
	assert.NotContains(t, requests[1].(map[string]any), "status", "a request without a response states no status")

	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, answerInspect(func(r *leapmuxv1.InspectBrowserResponse) {
		r.Result = &leapmuxv1.InspectBrowserResponse_NetworkList{NetworkList: &leapmuxv1.BrowserNetworkListResult{}}
	}))
	o = runControlText(t, "browser", "network")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno requests\n", o.Stdout)
	assert.Equal(t, []any{}, runControl(t, "browser", "network").Data(t)["requests"])
}

// `network show` prints the request, each group of headers, and the file of
// each body with the truncation that both share. Header values from a page stay
// on their line.
func TestBrowserNetworkShow_PrintsTheRequestHeadersAndBodies(t *testing.T) {
	outDir := t.TempDir()
	// The command writes no file outside --out-dir unless a test fails.
	t.Chdir(t.TempDir())
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.InspectBrowserRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			got := &leapmuxv1.BrowserNetworkGetResult{
				Entry:          &leapmuxv1.BrowserNetworkEntry{RequestId: "1000.5", Method: "POST", Url: "http://localhost:5173/api", Status: 201, DurationMs: 4, EncodedBytes: 11},
				RequestHeaders: []*leapmuxv1.BrowserHeader{{Name: "X-Note", Value: "a\nb"}},
				BodyTruncated:  true,
			}
			// The Worker reads the bodies only when the request asks for them.
			if req.GetNetworkGet().GetIncludeBodies() {
				got.RequestBody, got.ResponseBody = []byte(`{"q":1}`), []byte(`{"ok":true}`)
			}
			return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_NetworkGet{NetworkGet: got}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "network", "show", "1000.5", "--bodies", "--out-dir", outDir)
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 6, o.Stdout)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]", lines[0])
	assert.Equal(t, "1000.5 POST 201 http://localhost:5173/api (4 ms, 11 bytes)", lines[1])
	assert.Equal(t, "request headers:", lines[2], "an empty group of headers prints no title")
	assert.True(t, strings.HasPrefix(lines[3], "  X-Note: a"), lines[3])
	require.True(t, strings.HasPrefix(lines[4], "request body: "+outDir), lines[4])
	assert.True(t, strings.HasSuffix(lines[4], "-1000.5-request.body (truncated)"), lines[4])
	require.True(t, strings.HasPrefix(lines[5], "response body: "+outDir), lines[5])
	assert.True(t, strings.HasSuffix(lines[5], "-1000.5-response.body (truncated)"), lines[5])
	requestBody, err := os.ReadFile(strings.TrimSuffix(strings.TrimPrefix(lines[4], "request body: "), " (truncated)"))
	require.NoError(t, err)
	assert.Equal(t, `{"q":1}`, string(requestBody))

	data := runControl(t, "browser", "network", "show", "1000.5").Data(t)
	assert.Equal(t, true, data["body_truncated"])
	assert.NotContains(t, data, "request_body_path", "without --bodies, no body is written")
	assert.NotContains(t, data, "response_body_path")
	assert.Equal(t, []any{}, data["response_headers"], "an empty group is an empty list, never null")
}

// A write that fails stops the copy of a download with an internal error,
// after the bytes that reached the writer, and reads no further chunk.
func TestBrowserCopyDownload_StopsAtAWriteThatFails(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure: answerDownloadChunks("0123456789", 4),
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	b, _ := cappedBrowserCall(t)

	full := writerFunc(func(p []byte) (int, error) { return 2, errors.New("no space left on device") })
	copied, err := b.copyDownload(full, testBrowserTabID, "d1complete000000")
	assert.Equal(t, int64(2), copied, "the copy counts the bytes that the writer took")
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeInternal, e.Code)
	assert.Contains(t, e.Message, "write the download")
	assert.Len(t, recordedDownloadReads(t, w), 1, "no chunk is read after the write fails")
}

func TestBrowserNetworkHelpListsTheRunnableParentAndChild(t *testing.T) {
	out := runControlText(t, "browser", "network", "--help")
	require.Equal(t, cli.ExitOK, out.Code)
	assert.Contains(t, out.Stdout, "leapmux browser network [flags]")
	assert.Contains(t, out.Stdout, "leapmux browser network <command>")
	assert.Contains(t, out.Stdout, "--url")
	assert.Contains(t, out.Stdout, "show")
}

func fakeArtifactView(artID, revID string, ord uint64, kind leapmuxv1.ArtifactKind, mediaType, title, fileName string, size uint64, prov *leapmuxv1.ArtifactProvenance) *leapmuxv1.ArtifactRevisionView {
	return &leapmuxv1.ArtifactRevisionView{
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
		Revision: &leapmuxv1.ArtifactRevision{
			Ref:        &leapmuxv1.ArtifactRef{ArtifactId: artID, RevisionId: revID},
			Ordinal:    ord,
			Kind:       kind,
			MediaType:  mediaType,
			Title:      title,
			FileName:   fileName,
			SourceSize: size,
			Provenance: prov,
		},
	}
}

func encodeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

type crossWorkerPublishEnv struct {
	remoteTabID string
	local       *fakeBrowserWorker
	remote      *fakeBrowserWorker
	localPubReq **leapmuxv1.PublishArtifactRequest
}

func startCrossWorkerPublishTest(
	t *testing.T,
	tabSeed string,
	artifactID string,
	mediaType string,
	remoteAnswers map[string]func([]byte) (proto.Message, error),
) crossWorkerPublishEnv {
	t.Helper()
	remoteTabID := fullTestID(tabSeed)
	remoteRow := &leapmuxv1.WorkspaceTab{
		Tab:      &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: remoteTabID},
		TileId:   "root-1",
		WorkerId: "worker-B",
	}
	var localPubReq *leapmuxv1.PublishArtifactRequest
	local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			localPubReq = &req
			return fakeArtifactView(artifactID, "rev-1", 1, req.GetKind(), mediaType, req.GetTitle(), req.GetFileName(), uint64(len(req.GetSource())), nil), nil
		},
	}}
	remote := &fakeBrowserWorker{answers: remoteAnswers}
	hub := &recordingHub{locateTab: remoteRow, tabs: []*leapmuxv1.WorkspaceTab{remoteRow}}
	startBrowserIPCWithSibling(t, hub, local, remote)
	return crossWorkerPublishEnv{
		remoteTabID: remoteTabID,
		local:       local,
		remote:      remote,
		localPubReq: &localPubReq,
	}
}

func TestBrowserScreenshot_PublishLocalWorkerAndRevise(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	var lastPubReq *leapmuxv1.PublishArtifactRequest
	// Actual captured image pixel dimensions (320x240) differ from CSS viewport (1280x800).
	storedPNG := encodeTestPNG(t, 320, 240)
	prov := &leapmuxv1.ArtifactProvenance{
		Source: &leapmuxv1.ArtifactProvenance_Browser{
			Browser: &leapmuxv1.ArtifactBrowserProvenance{
				TabId:          testBrowserTabID,
				PageId:         "p1",
				SanitizedUrl:   "http://localhost:5173/settings",
				PageTitle:      "Settings",
				CaptureKind:    leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
				ViewportWidth:  1280,
				ViewportHeight: 800,
				ImageWidth:     320,
				ImageHeight:    240,
			},
		},
	}

	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			lastPubReq = &req
			ord := uint64(1)
			artID := "art-1"
			revID := "rev-1"
			if req.GetBase() != nil {
				artID = req.GetBase().GetRef().GetArtifactId()
				revID = "rev-2"
				ord = 2
			}
			return fakeArtifactView(artID, revID, ord, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", req.GetTitle(), "screenshot.png", uint64(len(storedPNG)), prov), nil
		},
		leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.GetArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			view := fakeArtifactView(req.GetAddress().GetRef().GetArtifactId(), req.GetAddress().GetRef().GetRevisionId(), 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", "Settings", "screenshot.png", uint64(len(storedPNG)), prov)
			return &leapmuxv1.GetArtifactResponse{
				View:           view,
				Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
				TotalSize:      uint64(len(storedPNG)),
				Chunk:          storedPNG,
			}, nil
		},
		leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListArtifactRevisionsResponse{
				Revisions: []*leapmuxv1.ArtifactRevisionView{
					fakeArtifactView("art-1", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", "Saved Login Screen", "screenshot.png", uint64(len(storedPNG)), prov),
				},
			}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	// 1. --publish without --out writes no scratch file, uses Worker-local
	// browser_capture, and reports the persisted pixel dimensions from provenance.
	data := runControl(t, "browser", "screenshot", "--publish", "--full-page", "--title", "Settings Shot").Data(t)
	require.NotNil(t, lastPubReq)
	assert.Empty(t, lastPubReq.GetSource(), "local Worker publish sends browser_capture, not inline bytes")
	require.NotNil(t, lastPubReq.GetBrowserCapture().GetScreenshot())
	assert.True(t, lastPubReq.GetBrowserCapture().GetScreenshot().GetFullPage())
	assert.Equal(t, "Settings Shot", lastPubReq.GetTitle())
	assert.Empty(t, w.recorded(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure), "local publish skips InspectBrowser")
	assert.NotContains(t, data, "path", "no scratch file path when --out is omitted")
	assert.Equal(t, float64(320), data["width"], "zero-copy publish reports persisted pixel width, not CSS viewport width")
	assert.Equal(t, float64(240), data["height"], "zero-copy publish reports persisted pixel height, not CSS viewport height")
	artData, ok := data["artifact"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "art-1", artData["artifactId"])
	assert.Equal(t, "rev-1", artData["revisionId"])
	entries, err := os.ReadDir(workDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "no scratch files written to working directory")

	// 2. --publish --out writes exact stored bytes from GetArtifact and reports
	// the decoded image pixel dimensions rather than the CSS viewport.
	outPath := filepath.Join(workDir, "shot.png")
	o := runControlText(t, "browser", "screenshot", "--publish", "--out", outPath)
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	gotBytes, err := os.ReadFile(outPath)
	require.NoError(t, err)
	assert.Equal(t, storedPNG, gotBytes)
	assert.Contains(t, o.Stdout, "320x240 image/png")
	assert.NotContains(t, o.Stdout, "1280x800")
	assert.Contains(t, o.Stdout, "art-1")

	outJSON := runControl(t, "browser", "screenshot", "--publish", "--out", outPath).Data(t)
	assert.Equal(t, float64(320), outJSON["width"])
	assert.Equal(t, float64(240), outJSON["height"])

	// 3. --revise inherits base title when --title is omitted.
	revData := runControl(t, "browser", "screenshot", "--revise", "art-1").Data(t)
	require.NotNil(t, lastPubReq.GetBase())
	assert.Equal(t, "art-1", lastPubReq.GetBase().GetRef().GetArtifactId())
	assert.Equal(t, "rev-1", lastPubReq.GetBase().GetRef().GetRevisionId())
	assert.Equal(t, "Saved Login Screen", lastPubReq.GetTitle())
	assert.Equal(t, float64(2), revData["artifact"].(map[string]any)["revision"])

	// 4. Flag validation & --hub refusal inside a tab.
	runControl(t, "browser", "screenshot", "--publish", "--revise", "art-1").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "screenshot", "--title", "OnlyTitle").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "screenshot", "--publish", "--hub", "http://127.0.0.1:9999").requireFailure(t, cli.CodeUsage)

	// 5. Browser-domain FailedPrecondition maps to browser_refused with no artifact tab hint,
	// whereas artifact-domain FailedPrecondition stays conflict with the artifact tab hint.
	w.setAnswer(leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code:    int32(connect.CodeFailedPrecondition),
			Message: "the user controls this browser tab",
			Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		}
	})
	browserFail := runControl(t, "browser", "screenshot", "--publish").requireFailure(t, cli.CodeBrowserRefused)
	assert.Contains(t, browserFail.Message, "the user controls this browser tab")
	assert.Empty(t, browserFail.Hints)

	w.setAnswer(leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code:    int32(connect.CodeFailedPrecondition),
			Message: "subagents cannot publish artifacts",
			Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT,
		}
	})
	artifactFail := runControl(t, "browser", "screenshot", "--publish").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, artifactFail.Message, "subagents cannot publish artifacts")
	require.NotEmpty(t, artifactFail.Hints)
	assert.Contains(t, artifactFail.Hints[0], "quake terminals are not supported")
}

func TestBrowserArtifactPublishSupportsForkAndGroup(t *testing.T) {
	t.Chdir(t.TempDir())
	var published []*leapmuxv1.PublishArtifactRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: answerRPC(func(req *leapmuxv1.PublishArtifactRequest) (proto.Message, error) {
			published = append(published, req)
			return fakeArtifactView("a1", "r1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", "", "", 1, nil), nil
		}),
		leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListArtifactRevisionsResponse{Revisions: []*leapmuxv1.ArtifactRevisionView{
				fakeArtifactView("a1", "r1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", "", "", 1, nil),
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	for name, command := range map[string]struct{ capture, publish []string }{
		"screenshot": {[]string{"screenshot"}, []string{"--publish"}},
		"downloads":  {[]string{"downloads", "--save", "d1complete000000"}, []string{"--publish"}},
		"report":     {[]string{"report"}, []string{"--publish"}},
		"picks":      {[]string{"picks", "--publish-crop", "pick-1"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			run := func(args ...string) cliOutcome {
				published = nil
				return runControl(t, slices.Concat([]string{"browser"}, command.capture, args)...)
			}
			run(append(command.publish, "--group", "g1", "--group-path", "shot.png", "--no-card")...).Data(t)
			require.Len(t, published, 1)
			assert.Equal(t, "g1", published[0].GetParentGroupId())
			assert.Equal(t, "shot.png", published[0].GetGroupRelativePath())
			assert.True(t, published[0].GetSuppressCard())
			assert.False(t, published[0].GetFork())

			run("--revise", "a1", "--fork", "--group", "g1").Data(t)
			require.Len(t, published, 1)
			assert.True(t, published[0].GetFork())
			assert.Equal(t, "g1", published[0].GetParentGroupId())
			assert.Equal(t, "a1", published[0].GetBase().GetRef().GetArtifactId())

			for _, args := range [][]string{
				append(command.publish, "--fork"),
				append(command.publish, "--group-path", "x.png"),
				append(command.publish, "--group", "g1", "--group-path", "x/y.png"),
				{"--revise", "a1", "--group", "g1"},
			} {
				run(args...).requireFailure(t, cli.CodeUsage)
				assert.Empty(t, published, "%v", args)
			}
		})
	}
	for _, flag := range []string{"--fork", "--no-card", "--group=g1", "--group-path=x"} {
		runControl(t, "browser", "screenshot", flag).requireFailure(t, cli.CodeUsage)
		runControl(t, "browser", "picks", flag).requireFailure(t, cli.CodeUsage)
	}
}

func TestBrowserScreenshot_PublishCrossWorkerFallback(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	remotePNG := []byte("\x89PNG\r\n\x1a\nremote-browser-png")
	var lastInspectReq *leapmuxv1.InspectBrowserRequest
	env := startCrossWorkerPublishTest(t, "remote", "art-remote", "image/png", map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.InspectBrowserRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			lastInspectReq = &req
			return &leapmuxv1.InspectBrowserResponse{
				Target: &leapmuxv1.BrowserTargetInfo{TabId: fullTestID("remote"), PageId: "p9", Url: "http://remote:3000/", Title: "Remote App"},
				Result: &leapmuxv1.InspectBrowserResponse_Screenshot{
					Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: remotePNG, MimeType: "image/png", Width: 800, Height: 600},
				},
			}, nil
		},
	})

	outPath := filepath.Join(workDir, "remote.png")
	data := runControl(t, "browser", "screenshot", "--tab", cli.ShortID(env.remoteTabID), "--publish", "--out", outPath).Data(t)
	require.NotNil(t, *env.localPubReq)
	assert.Nil(t, (*env.localPubReq).GetBrowserCapture(), "cross-Worker fallback sends inline source, not browser_capture")
	assert.Equal(t, remotePNG, (*env.localPubReq).GetSource())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, (*env.localPubReq).GetKind())
	assert.Equal(t, "Remote App", (*env.localPubReq).GetTitle())
	assert.Len(t, env.remote.recorded(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure), 1)
	require.NotNil(t, lastInspectReq.GetScreenshot())
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), lastInspectReq.GetScreenshot().GetMaxHeight(), "cross-Worker screenshot clamps MaxHeight to artifact limit")
	assert.Equal(t, int64(contracts.MaxArtifactRasterPixels), lastInspectReq.GetScreenshot().GetMaxPixels(), "cross-Worker screenshot clamps MaxPixels to artifact limit")
	assert.Empty(t, env.local.recorded(leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure), "cross-Worker --out reuses fetched bytes without extra GetArtifact")
	gotBytes, err := os.ReadFile(outPath)
	require.NoError(t, err)
	assert.Equal(t, remotePNG, gotBytes)
	assert.Equal(t, "art-remote", data["artifact"].(map[string]any)["artifactId"])

	// Oversized --max-width is also clamped to MaxArtifactRasterDimension.
	runControl(t, "browser", "screenshot", "--tab", cli.ShortID(env.remoteTabID), "--publish", "--max-width", "99999").Data(t)
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), lastInspectReq.GetScreenshot().GetMaxWidth())
}

func TestBrowserDownloads_SavePublishLocalAndCrossWorker(t *testing.T) {
	t.Chdir(t.TempDir())

	// Local Worker path.
	var lastPubReq *leapmuxv1.PublishArtifactRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			lastPubReq = &req
			return fakeArtifactView("art-dl", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, "application/pdf", "report.pdf", "report.pdf", 12, nil), nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	runControl(t, "browser", "downloads", "--publish").requireFailure(t, cli.CodeUsage)

	data := runControl(t, "browser", "downloads", "--save", "d1complete000000", "--publish").Data(t)
	require.NotNil(t, lastPubReq)
	assert.Equal(t, "d1complete000000", lastPubReq.GetBrowserCapture().GetDownloadId())
	assert.Equal(t, "art-dl", data["artifact"].(map[string]any)["artifactId"])
	assert.NotContains(t, data, "path")

	// Cross-Worker fallback path.
	env := startCrossWorkerPublishTest(t, "remotedl", "art-dl-remote", "text/csv", map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerDownloads(
			&leapmuxv1.BrowserDownload{DownloadId: "d-csv", FileName: "metrics.csv", Bytes: 10, Complete: true},
		),
		leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure: answerDownloadChunks("a,b\n1,2\n", 4),
	})

	remoteData := runControl(t, "browser", "downloads", "--tab", cli.ShortID(env.remoteTabID), "--save", "d-csv", "--publish").Data(t)
	require.NotNil(t, *env.localPubReq)
	assert.Nil(t, (*env.localPubReq).GetBrowserCapture())
	assert.Equal(t, []byte("a,b\n1,2\n"), (*env.localPubReq).GetSource())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, (*env.localPubReq).GetKind())
	assert.Equal(t, "metrics.csv", (*env.localPubReq).GetFileName())
	assert.Equal(t, "art-dl-remote", remoteData["artifact"].(map[string]any)["artifactId"])
}

func TestBrowserPicks_PublishCropLocalAndCrossWorker(t *testing.T) {
	t.Chdir(t.TempDir())

	var lastPubReq *leapmuxv1.PublishArtifactRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			lastPubReq = &req
			return fakeArtifactView("art-pick", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", req.GetTitle(), "pick-p1.png", 16, nil), nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	runControl(t, "browser", "picks", "--publish-crop", "pick-1", "--all").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "picks", "--publish-crop", "pick-1", "--save-crops").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "picks", "--title", "NoPick").requireFailure(t, cli.CodeUsage)

	data := runControl(t, "browser", "picks", "--publish-crop", "pick-1", "--title", "Save Button").Data(t)
	require.NotNil(t, lastPubReq)
	assert.Equal(t, "pick-1", lastPubReq.GetBrowserCapture().GetPickId())
	assert.Equal(t, "Save Button", lastPubReq.GetTitle())
	assert.Equal(t, "art-pick", data["artifact"].(map[string]any)["artifactId"])

	// Cross-Worker fallback.
	var remotePicksQuery *leapmuxv1.BrowserPicksQuery
	env := startCrossWorkerPublishTest(t, "remotepick", "art-pick-remote", "image/png", map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.InspectBrowserRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			remotePicksQuery = req.GetPicks()
			return &leapmuxv1.InspectBrowserResponse{
				Target: &leapmuxv1.BrowserTargetInfo{TabId: fullTestID("remotepick"), PageId: "p1", Url: "http://remote:3000/"},
				Result: &leapmuxv1.InspectBrowserResponse_Picks{
					Picks: &leapmuxv1.BrowserPicksResult{
						Picks: []*leapmuxv1.BrowserPick{
							{PickId: "pick-9", Role: "button", Name: "Submit", CropPng: testPNG},
						},
					},
				},
			}, nil
		},
	})

	remoteData := runControl(t, "browser", "picks", "--tab", cli.ShortID(env.remoteTabID), "--publish-crop", "pick-9").Data(t)
	require.NotNil(t, remotePicksQuery)
	assert.Equal(t, "pick-9", remotePicksQuery.GetPickId(), "cross-Worker --publish-crop must request only the target pick by ID")
	assert.False(t, remotePicksQuery.GetIncludeRead(), "cross-Worker --publish-crop must not sweep read history")
	assert.Zero(t, remotePicksQuery.GetLimit(), "cross-Worker --publish-crop must not request a 50-pick batch")
	require.NotNil(t, *env.localPubReq)
	assert.Nil(t, (*env.localPubReq).GetBrowserCapture())
	assert.Equal(t, testPNG, (*env.localPubReq).GetSource())
	assert.Equal(t, "button Submit", (*env.localPubReq).GetTitle())
	assert.Equal(t, "art-pick-remote", remoteData["artifact"].(map[string]any)["artifactId"])
}

func TestParseBrowserViewportsFlag(t *testing.T) {
	t.Parallel()
	got, err := parseBrowserViewportsFlag("1440x900, 390x844")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, int32(1440), got[0].GetWidth())
	assert.Equal(t, int32(900), got[0].GetHeight())
	assert.Equal(t, int32(390), got[1].GetWidth())
	assert.Equal(t, int32(844), got[1].GetHeight())

	empty, err := parseBrowserViewportsFlag("")
	require.NoError(t, err)
	assert.Nil(t, empty)

	for _, raw := range []string{
		"1440x900px",
		"1440x900@2x",
		"1440 900x",
		"1440x900,",
		"1440X900",
		"0x900",
		"-1x900",
		"1440",
		"100x100,200x200,300x300,400x400,500x500,600x600,700x700,800x800,900x900",
	} {
		_, err := parseBrowserViewportsFlag(raw)
		require.Error(t, err, raw)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code, raw)
	}
}

func TestBrowserReportAndViewportMatrixCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	var lastPubReq *leapmuxv1.PublishArtifactRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			lastPubReq = &req
			return fakeArtifactView("art-rep", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "text/markdown", "Report", "report.md", 128, nil), nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	runControl(t, "browser", "report").requireFailure(t, cli.CodeUsage)
	f := runControl(t, "browser", "report", "--publish", "--min-console-level", "loud").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "debug, info, warning, error")
	runControl(t, "browser", "screenshot", "--viewports", "1440x900").requireFailure(t, cli.CodeUsage)

	data := runControl(t, "browser", "report", "--publish", "--full-page", "--failed-only", "--min-console-level", "error").Data(t)
	require.NotNil(t, lastPubReq)
	diag := lastPubReq.GetBrowserCapture().GetDiagnosticReport()
	require.NotNil(t, diag)
	assert.True(t, diag.GetIncludeScreenshot())
	assert.True(t, diag.GetFullPageScreenshot())
	assert.True(t, diag.GetFailedNetworkOnly())
	assert.Equal(t, leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, diag.GetMinConsoleLevel())
	assert.Equal(t, "art-rep", data["artifact"].(map[string]any)["artifactId"])

	matrixData := runControl(t, "browser", "screenshot", "--publish", "--viewports", "1440x900,390x844").Data(t)
	matrix := lastPubReq.GetBrowserCapture().GetViewportMatrix()
	require.NotNil(t, matrix)
	require.Len(t, matrix.GetViewports(), 2)
	assert.Equal(t, int32(1440), matrix.GetViewports()[0].GetWidth())
	assert.Equal(t, int32(390), matrix.GetViewports()[1].GetWidth())
	assert.Equal(t, "art-rep", matrixData["artifact"].(map[string]any)["artifactId"])

	// Contradictory flags fail with usage error before contacting the Worker.
	runControl(t, "browser", "report", "--publish", "--no-screenshot", "--full-page").requireFailure(t, cli.CodeUsage)
	runControl(t, "browser", "screenshot", "--publish", "--viewports", "1440x900", "--max-width", "800").requireFailure(t, cli.CodeUsage)
}

func TestBrowserReportLeaf_MarksMutates(t *testing.T) {
	tree := cli.Describe(newBrowserRunRoot())
	var found bool
	for _, c := range tree.Commands {
		if c.Path == "browser report" {
			found = true
			assert.True(t, c.Mutates, "browser report always publishes or revises an artifact")
		}
	}
	require.True(t, found, "browser report leaf must appear in command tree")
}

func TestBrowserScreenshot_PublishAllowsExplicitViaWorkerFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			return fakeArtifactView("art-via", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", req.GetTitle(), "screenshot.png", 16, nil), nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "screenshot", "--publish", "--via-worker", "worker-A").Data(t)
	assert.Equal(t, "art-via", data["artifact"].(map[string]any)["artifactId"])
}

func TestBrowserDownloads_CrossWorkerPublishFallsBackToBinaryOnWorkerRejection(t *testing.T) {
	t.Chdir(t.TempDir())
	remoteTabID := fullTestID("remotedl-bin")
	remoteRow := &leapmuxv1.WorkspaceTab{
		Tab:      &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: remoteTabID},
		TileId:   "root-1",
		WorkerId: "worker-B",
	}
	var seenKinds []leapmuxv1.ArtifactKind
	local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			seenKinds = append(seenKinds, req.GetKind())
			if req.GetKind() == leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF {
				return nil, connect.NewError(connect.CodeInvalidArgument, "invalid PDF artifact source")
			}
			return fakeArtifactView("art-bin", "rev-1", 1, req.GetKind(), "application/octet-stream", req.GetTitle(), req.GetFileName(), uint64(len(req.GetSource())), nil), nil
		},
	}}
	remote := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerDownloads(
			&leapmuxv1.BrowserDownload{DownloadId: "d-badpdf", FileName: "broken.pdf", Bytes: 5, Complete: true},
		),
		leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure: answerDownloadChunks("notpdf", 16),
	}}
	hub := &recordingHub{locateTab: remoteRow, tabs: []*leapmuxv1.WorkspaceTab{remoteRow}}
	startBrowserIPCWithSibling(t, hub, local, remote)

	data := runControl(t, "browser", "downloads", "--tab", cli.ShortID(remoteTabID), "--save", "d-badpdf", "--publish").Data(t)
	assert.Equal(t, []leapmuxv1.ArtifactKind{
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
	}, seenKinds)
	assert.Equal(t, "art-bin", data["artifact"].(map[string]any)["artifactId"])
}

func TestBrowserReportAndViewportMatrix_CrossWorkerCaptureAndProvenanceParity(t *testing.T) {
	t.Chdir(t.TempDir())
	remoteTabID := fullTestID("remoterep")
	remoteRow := &leapmuxv1.WorkspaceTab{
		Tab:      &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: remoteTabID},
		TileId:   "root-1",
		WorkerId: "worker-B",
	}
	var pubReqs []*leapmuxv1.PublishArtifactRequest
	local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			pubReqs = append(pubReqs, &req)
			var prov *leapmuxv1.ArtifactProvenance
			if bp := req.GetBrowserProvenance(); bp != nil {
				prov = &leapmuxv1.ArtifactProvenance{Source: &leapmuxv1.ArtifactProvenance_Browser{Browser: bp}}
			}
			return fakeArtifactView("art-remote", "rev-1", 1, req.GetKind(), req.GetMediaType(), req.GetTitle(), req.GetFileName(), uint64(len(req.GetSource())), prov), nil
		},
	}}
	remote := &fakeBrowserWorker{}
	hub := &recordingHub{locateTab: remoteRow, tabs: []*leapmuxv1.WorkspaceTab{remoteRow}}
	startBrowserIPCWithSibling(t, hub, local, remote)

	// 1. Cross-Worker `browser report --publish` calls CaptureBrowserReport and attaches BrowserProvenance.
	repData := runControl(t, "browser", "report", "--tab", cli.ShortID(remoteTabID), "--publish").Data(t)
	assert.Equal(t, "art-remote", repData["artifact"].(map[string]any)["artifactId"])
	require.Len(t, remote.recorded(leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure), 1)
	require.Len(t, pubReqs, 1)
	assert.Nil(t, pubReqs[0].GetBrowserCapture())
	require.NotNil(t, pubReqs[0].GetBrowserProvenance())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT, pubReqs[0].GetBrowserProvenance().GetCaptureKind())
	assert.Equal(t, int32(1280), pubReqs[0].GetBrowserProvenance().GetViewportWidth())

	// 2. Cross-Worker `browser screenshot --viewports --publish` calls CaptureBrowserViewportMatrix and attaches BrowserProvenance.
	matData := runControl(t, "browser", "screenshot", "--tab", cli.ShortID(remoteTabID), "--viewports", "1440x900,390x844", "--publish").Data(t)
	assert.Equal(t, "art-remote", matData["artifact"].(map[string]any)["artifactId"])
	require.Len(t, remote.recorded(leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure), 1)
	require.Len(t, pubReqs, 2)
	assert.Nil(t, pubReqs[1].GetBrowserCapture())
	require.NotNil(t, pubReqs[1].GetBrowserProvenance())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_VIEWPORT_MATRIX, pubReqs[1].GetBrowserProvenance().GetCaptureKind())

	// 3. Cross-Worker `browser screenshot --publish` attaches BrowserProvenance and default summary.
	shotData := runControl(t, "browser", "screenshot", "--tab", cli.ShortID(remoteTabID), "--publish").Data(t)
	assert.Equal(t, "art-remote", shotData["artifact"].(map[string]any)["artifactId"])
	require.Len(t, pubReqs, 3)
	require.NotNil(t, pubReqs[2].GetBrowserProvenance())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT, pubReqs[2].GetBrowserProvenance().GetCaptureKind())
	assert.Equal(t, int32(1280), pubReqs[2].GetBrowserProvenance().GetImageWidth())
	assert.Equal(t, int32(800), pubReqs[2].GetBrowserProvenance().GetImageHeight())
	assert.Contains(t, pubReqs[2].GetSummary(), "1280x800")
}
