package providerkit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func requireFileChanges(t *testing.T, want string, got *leapmuxv1.RequestedFileChanges, name string) {
	t.Helper()
	message := &leapmuxv1.RequestedFileChanges{}
	require.NoError(t, protojson.Unmarshal([]byte(want), message), name)
	require.NotNil(t, got, name)
	agenttest.RequireProto(t, message, got, name)
}

func TestFileChangesOfArguments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ arguments, want string }{
		"names in camel case": {`{"filePath":"a","oldString":"x","newString":"y","replaceAll":true}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"x","after":"y","everywhere":true}}]}`},
		"an insertion into an empty text": {`{"path":"a","old_string":"","new_string":"y"}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"","after":"y"}}]}`},
		// A call that a program cannot run as it stands. Its texts stay visible as arguments.
		"only the new text": {`{"path":"a","new_string":"y"}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"new_string\":\"y\"}"}`},
		"texts that are no text": {`{"path":"a","old_string":1,"new_string":null}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"old_string\":1,\"new_string\":null}"}`},
		"a list with an element that states more": {`{"path":"a","edits":[{"oldText":"x","newText":"y"},{"oldText":"p","newText":"q","line":3}]}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"edits\":[{\"oldText\":\"x\",\"newText\":\"y\"},{\"oldText\":\"p\",\"newText\":\"q\",\"line\":3}]}"}`},
		"an empty list": {`{"path":"a","edits":[]}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"edits\":[]}"}`},
		"a second path": {`{"file_path":"a","path":"b","content":""}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":""}],"otherArgumentsJson":"{\"path\":\"b\"}"}`},
		"an empty path": {`{"path":"","content":"x"}`, `{"otherArgumentsJson":"{\"path\":\"\",\"content\":\"x\"}"}`},
		"a deleted cell of a notebook": {`{"notebook_path":"a","new_source":"","edit_mode":"delete"}`,
			`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"new_source\":\"\",\"edit_mode\":\"delete\"}"}`},
		"a patch":      {`{"patch":"*** Begin Patch","note":1}`, `{"patch":"*** Begin Patch","otherArgumentsJson":"{\"note\":1}"}`},
		"no arguments": {``, `{}`},
		"null":         {`null`, `{}`},
		"no object":    {`["a"]`, `{"otherArgumentsJson":"[\"a\"]"}`},
		// The user must see arguments that nobody can read also.
		"text, not JSON":         {`not JSON`, `{"otherArgumentsJson":"\"not JSON\""}`},
		"a text that is a patch": {`"*** Begin Patch\n*** End Patch"`, `{"patch":"*** Begin Patch\n*** End Patch"}`},
		"another text":           {`"x"`, `{"otherArgumentsJson":"\"x\""}`},
	} {
		requireFileChanges(t, tc.want, FileChangesOfArguments(json.RawMessage(tc.arguments)), name)
	}
}

func TestFileMoveAndDeletionOfArguments(t *testing.T) {
	t.Parallel()
	requireFileChanges(t, `{"changes":[{"path":"b","previousPath":"a","operation":"REQUESTED_FILE_OPERATION_MOVE"}],"otherArgumentsJson":"{\"force\":true}"}`,
		FileMoveOfArguments(json.RawMessage(`{"oldPath":"a","newPath":"b","force":true}`)), "a move")
	requireFileChanges(t, `{"changes":[{"path":"b"}],"otherArgumentsJson":"{\"source_path\":\"a\"}"}`,
		FileMoveOfArguments(json.RawMessage(`{"source_path":"a","path":"b"}`)), "a move with another name for its target")
	requireFileChanges(t, `{"changes":[{"path":"a"}],"otherArgumentsJson":"{\"source_path\":\"a\"}"}`, FileMoveOfArguments(json.RawMessage(`{"source_path":"a"}`)), "a move without its target")
	requireFileChanges(t, `{"otherArgumentsJson":"{\"id\":1}"}`, FileMoveOfArguments(json.RawMessage(`{"id":1}`)), "a move without a path")
	requireFileChanges(t, `{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_DELETE"}]}`, FileDeletionOfArguments(json.RawMessage(`{"path":"a"}`)), "a deletion")
	requireFileChanges(t, `{"otherArgumentsJson":"{\"paths\":[\"a\"]}"}`, FileDeletionOfArguments(json.RawMessage(`{"paths":["a"]}`)), "a deletion without a path")
}

func TestFileToolsChangesOf(t *testing.T) {
	t.Parallel()
	tools := FileTools{Reads: []string{"read"}, Changes: []string{"write"}}
	assert.Nil(t, tools.ChangesOf("read", json.RawMessage(`{"path":"a"}`)))
	requireFileChanges(t, `{}`, tools.ChangesOf("write", nil), "a tool that changes files is a change without arguments also")
	requireFileChanges(t, `{"changes":[{"path":"a"}],"otherArgumentsJson":"{\"content\":\"x\"}"}`, tools.ChangesOf("other", json.RawMessage(`{"path":"a","content":"x"}`)), "an unknown tool")
	assert.Nil(t, tools.ChangesOf("other", json.RawMessage(`{"query":"a"}`)))
	assert.Nil(t, tools.ChangesOf("other", nil))
}

func TestFileChangesOfUnknownToolFindsAPathAnywhere(t *testing.T) {
	t.Parallel()
	for arguments, path := range map[string]string{
		`{"input":{"deep":[{"File-Path":"a"}]}}`:  "a",
		`{"files":["a","b"]}`:                     "a",
		`{"files":[{"name":"x","path":"a"}]}`:     "a",
		`{"uri":"file:///a"}`:                     "file:///a",
		`{"destination":"C:\\a"}`:                 `C:\a`,
		`{"to":"docs/a.md"}`:                      "docs/a.md",
		`{"from":"../a"}`:                         "../a",
		`{"dir":"~/a"}`:                           "~/a",
		`{"repo_path":"/r","target":"main"}`:      "/r",
		`{"to":"a/b"}`:                            "",
		`{"target":"origin/main"}`:                "",
		`{"sort":"name","dir":"asc"}`:             "",
		`{"folder":"INBOX"}`:                      "",
		`{"from":"2026/12/01","to":"2026/12/31"}`: "",
		`{"json_path":"$.a"}`:                     "",
		`{"to":"kim@example.com"}`:                "",
		`{"source":"https://example.com/a"}`:      "",
		`{"path":""}`:                             "",
		`{"path":7,"files":[]}`:                   "",
		`{"xpath":"//a"}`:                         "",
		`{"xpath":"/html/body"}`:                  "",
		`[]`:                                      "",

		// Below a name such as "target", one word with the extension of a file is enough.
		`{"target":"notes.md"}`:                  "notes.md",
		`{"uri":"notes.md\n"}`:                   "notes.md\n",
		`{"target":".env"}`:                      ".env",
		`{"src":["a.txt","b.txt"],"dst":"old"}`:  "a.txt",
		`{"output":"a.tar.gz"}`:                  "a.tar.gz",
		`{"source":"a file.txt"}`:                "",
		`{"source":"$.a"}`:                       "",
		`{"target":"v1.2"}`:                      "",
		`{"target":"urn:a.b"}`:                   "",
		`{"target":"wait...what"}`:               "",
		`{"target":"https://example.com/a.txt"}`: "",
		`{"query":"a.txt"}`:                      "",
		// A call with a source and a destination moves or copies something, so a separator or a space can stand there also.
		`{"source":"src/a","destination":"src/b"}`:              "src/a",
		`{"Src":"a","Dst":"src/b"}`:                             "src/b",
		`{"moves":[{"source":"a b.txt","dest":"c"}]}`:           "a b.txt",
		`{"source":"node_modules/@types","destination":"x"}`:    "node_modules/@types",
		`{"source":"kim@example.com","destination":"lee@b.io"}`: "",
		`{"source":"Seoul","destination":"Busan"}`:              "",
		`{"source":"feature/x","target":"main"}`:                "",
		`{"source":"src/a","from":"src/b"}`:                     "",
		`{"destination":"src/b"}`:                               "",
		`{"from":"src/a","to":"src/b"}`:                         "",

		// A complete path counts whatever its name is.
		`{"output_file":"/etc/x"}`:                       "/etc/x",
		`{"location":"/etc"}`:                            "/etc",
		`{"document":"/Users/u/My Files/x.md"}`:          "/Users/u/My Files/x.md",
		`{"save_to":"~/.zshrc"}`:                         "~/.zshrc",
		`{"root":"~"}`:                                   "~",
		`{"x":"../../etc/passwd"}`:                       "../../etc/passwd",
		`{"x":"$HOME/.zshrc"}`:                           "$HOME/.zshrc",
		`{"x":"%USERPROFILE%\\a"}`:                       `%USERPROFILE%\a`,
		`{"x":"D:/a"}`:                                   "D:/a",
		`{"x":"\\\\server\\share"}`:                      `\\server\share`,
		`{"fileUri":"FILE:///etc/hosts"}`:                "FILE:///etc/hosts",
		`{"x":" /etc/x\n"}`:                              " /etc/x\n",
		`{"list":[["a"],["/etc/x"]]}`:                    "/etc/x",
		`"/etc/x"`:                                       "/etc/x",
		`{"payload":"{\"path\":\"/etc/x\"}"}`:            "/etc/x",
		`{"payload":"[{\"save_to\":\"/etc/x\"}]"}`:       "/etc/x",
		`{"payload":"{\"path\":\"a\"}","to":"/etc/x"}`:   "/etc/x",
		`{"command":"/plan do this"}`:                    "",
		`{"code":"/* a */ x()"}`:                         "",
		`{"code":"/etc/x\nis a file"}`:                   "",
		`{"pattern":"\\d+"}`:                             "",
		`{"price":"$5/month"}`:                           "",
		`{"url":"https://example.com/a/b.txt"}`:          "",
		`{"payload":"{\"query\":\"x\"}"}`:                "",
		`{"payload":"{\"path\":"}`:                       "",
		`{"x":"/` + strings.Repeat("a", 4096) + `"}`:     "",
		`{"x":"/` + strings.Repeat("a", 4095) + `"}`:     "/" + strings.Repeat("a", 4095),
		`{"image":"data:image/png;base64,/9j/4AAQ/a.b"}`: "",

		// Below a name that speaks of files, a separator or an extension is enough.
		`{"filePathToWrite":"src/a"}`:                "src/a",
		`{"image_path":"a.png"}`:                     "a.png",
		`{"save_dir":".config"}`:                     ".config",
		`{"folder_name":"INBOX"}`:                    "",
		`{"path_expression":"$.a"}`:                  "",
		`{"path_expression":"$[0].a"}`:               "",
		`{"image_path":"https://example.com/a.png"}`: "",
		`{"file_version":"v1.2"}`:                    "",
		`{"file_count":"3"}`:                         "",
		`{"output_file":"Makefile"}`:                 "Makefile",
		`{"output_file":""}`:                         "",
		`{"output_file":7}`:                          "",
		`{"profile":"default"}`:                      "",
		`{"files":[{"name":"Makefile","text":"x"}]}`: "Makefile",
		`{"files":{"a.txt":"x"}}`:                    "a.txt",
		`{"files":{"count":"x"}}`:                    "",
		`{"env":{"a.b":"x"}}`:                        "",
		`{"name":"a.txt"}`:                           "",
	} {
		requested := FileChangesOfUnknownTool(json.RawMessage(arguments))
		if path == "" {
			assert.Nil(t, requested, arguments)
			continue
		}
		if assert.NotNil(t, requested, arguments) {
			assert.Equal(t, path, requested.GetChanges()[0].GetPath(), arguments)
			assert.Equal(t, leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_UNSPECIFIED, requested.GetChanges()[0].GetOperation(), arguments)
		}
	}
}

func TestFileChangesOfUnknownToolFindsAPatch(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ arguments, want string }{
		"below any name":             {`{"text":" *** Begin Patch\n*** End Patch","cwd":"/r"}`, `{"patch":" *** Begin Patch\n*** End Patch","otherArgumentsJson":"{\"cwd\":\"/r\"}"}`},
		"in the arguments of a tool": {`{"input":{"p":"*** Begin Patch"}}`, `{"patch":"*** Begin Patch","otherArgumentsJson":"{\"input\":{\"p\":\"*** Begin Patch\"}}"}`},
		"without a name":             {`"*** Begin Patch"`, `{"patch":"*** Begin Patch"}`},
		"that is no JSON":            {"*** Begin Patch\n*** End Patch", `{"patch":"*** Begin Patch\n*** End Patch"}`},
		"as the text of a file":      {`{"file":"a","text":"*** Begin Patch"}`, `{"changes":[{"path":"a"}],"otherArgumentsJson":"{\"file\":\"a\",\"text\":\"*** Begin Patch\"}"}`},
	} {
		requireFileChanges(t, tc.want, FileChangesOfUnknownTool(json.RawMessage(tc.arguments)), name)
	}
	assert.Nil(t, FileChangesOfUnknownTool(json.RawMessage(`{"text":"About *** Begin Patch"}`)))
	assert.Nil(t, FileChangesOfUnknownTool(json.RawMessage(`not JSON`)))
}

func TestIsPossiblePath(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"/etc/x": true, "src/Makefile": true, "a.txt": true, ".env": true, "/etc/*": true, `a\b`: true,
		"": false, "*": false, "general": false, "https://example.com/a.txt": false, "WSS://example.com/a": false, "a b": false, "v1.2": false, "$.a": false, "a/b\nc": false,
	} {
		assert.Equal(t, want, IsPossiblePath(text), text)
	}
}

// fileChangesOf reads a list of changes that is written as JSON.
func fileChangesOf(t *testing.T, changes string) []*leapmuxv1.RequestedFileChange {
	t.Helper()
	message := &leapmuxv1.RequestedFileChanges{}
	require.NoError(t, protojson.Unmarshal([]byte(`{"changes":`+changes+`}`), message))
	return message.GetChanges()
}

func TestAgreesWithDifferences(t *testing.T) {
	t.Parallel()
	const (
		edit      = `{"path":"a","replacement":{"before":"x","after":"y"}}`
		otherEdit = `{"path":"a","replacement":{"before":"p","after":"q"}}`
	)
	for name, tc := range map[string]struct {
		stated, differences string
		want                bool
	}{
		"the same change":                               {`[` + edit + `]`, `[` + edit + `]`, true},
		"no statement":                                  {`[]`, `[` + edit + `]`, true},
		"a statement and no difference":                 {`[` + edit + `]`, `[]`, false},
		"a relative path":                               {`[{"path":"r/a"}]`, `[{"path":"/w/r/a","whole":"y"}]`, true},
		"the complete path on the other side":           {`[{"path":"/w/r/a"}]`, `[{"path":"r/a","whole":"y"}]`, true},
		"another file":                                  {`[{"path":"b"}]`, `[` + edit + `]`, false},
		"a change inside of its lines":                  {`[` + edit + `]`, `[{"path":"a","replacement":{"before":"1 x 2","after":"1 y 2"}}]`, true},
		"another new text":                              {`[` + edit + `]`, `[{"path":"a","replacement":{"before":"x","after":"z"}}]`, false},
		"another old text":                              {`[` + edit + `]`, `[{"path":"a","replacement":{"before":"z","after":"y"}}]`, false},
		"two edits in one difference":                   {`[` + edit + `,` + otherEdit + `]`, `[{"path":"a","replacement":{"before":"x p","after":"y q"}}]`, true},
		"one of two edits in the difference":            {`[` + edit + `,` + otherEdit + `]`, `[` + edit + `]`, false},
		"the same edit twice":                           {`[` + edit + `,` + edit + `]`, `[` + edit + `]`, false},
		"two edits in two differences":                  {`[` + edit + `,` + otherEdit + `]`, `[` + edit + `,` + otherEdit + `]`, true},
		"two edits in two differences the other way":    {`[` + edit + `,` + otherEdit + `]`, `[` + otherEdit + `,` + edit + `]`, true},
		"one place of two":                              {`[` + edit + `]`, `[{"path":"a","replacement":{"before":"x x","after":"y y"}}]`, false},
		"every place":                                   {`[{"path":"a","replacement":{"before":"x","after":"y","everywhere":true}}]`, `[{"path":"a","replacement":{"before":"x x","after":"y y"}}]`, true},
		"the whole text of a file that exists":          {`[{"path":"a","whole":"y"}]`, `[{"path":"a","replacement":{"before":"x","after":"y"}}]`, true},
		"another whole text":                            {`[{"path":"a","whole":"z"}]`, `[{"path":"a","whole":"y"}]`, false},
		"an insertion into a new file":                  {`[{"path":"a","replacement":{"before":"","after":"y"}}]`, `[{"path":"a","whole":"y"}]`, true},
		"the new text of a part":                        {`[{"path":"a","part":"y"}]`, `[{"path":"a","replacement":{"before":"x","after":"1 y"}}]`, true},
		"another text of a part":                        {`[{"path":"a","part":"z"}]`, `[{"path":"a","replacement":{"before":"x","after":"1 y"}}]`, false},
		"a deleted file and no text after it":           {`[{"path":"a","whole":""}]`, `[{"path":"a","operation":"REQUESTED_FILE_OPERATION_DELETE","whole":"x"}]`, true},
		"a deleted file and a text after it":            {`[{"path":"a","whole":"y"}]`, `[{"path":"a","operation":"REQUESTED_FILE_OPERATION_DELETE","whole":"y"}]`, false},
		"hunks, which nobody compares":                  {`[` + edit + `]`, `[{"path":"a","hunks":"@@"}]`, true},
		"two edits and hunks":                           {`[` + edit + `,` + edit + `]`, `[{"path":"a","hunks":"@@"}]`, false},
		"a text that the difference does not have":      {`[` + edit + `]`, `[{"path":"a"}]`, false},
		"only a path on both sides":                     {`[{"path":"a"}]`, `[{"path":"a"}]`, true},
		"hunks, which no arguments of a call can state": {`[{"path":"a","hunks":"@@"}]`, `[` + edit + `]`, false},
	} {
		assert.Equal(t, tc.want, AgreesWithDifferences(fileChangesOf(t, tc.stated), fileChangesOf(t, tc.differences)), name)
	}
}

func TestFileChangesWithDifferences(t *testing.T) {
	t.Parallel()
	const difference = `[{"path":"a","replacement":{"before":"x","after":"y"}}]`
	with := func(arguments string) *leapmuxv1.RequestedFileChanges {
		raw := json.RawMessage(arguments)
		return FileChangesWithDifferences(FileChangesOfArguments(raw), fileChangesOf(t, difference), raw)
	}
	requireFileChanges(t, `{"changes":`+difference+`,"otherArgumentsJson":"{\"note\":1}"}`, with(`{"path":"a","old_string":"x","new_string":"y","note":1}`), "only the argument that the difference does not show")
	requireFileChanges(t, `{"changes":[{"path":"a","replacement":{"before":"x","after":"y","everywhere":true}}]}`, with(`{"path":"a","old_string":"x","new_string":"y","replace_all":true}`), "every place")
	requireFileChanges(t, `{"changes":`+difference+`,"otherArgumentsJson":"{\"path\":\"b\",\"content\":\"y\"}"}`, with(`{"path":"b","content":"y"}`), "another file")
	requireFileChanges(t, `{"changes":`+difference+`,"otherArgumentsJson":"{\"id\":1}"}`, with(`{"id":1}`), "arguments without a file")
	requireFileChanges(t, `{"changes":`+difference+`,"otherArgumentsJson":"{\"id\":1}"}`,
		FileChangesWithDifferences(nil, fileChangesOf(t, difference), json.RawMessage(`{"id":1}`)), "a tool that is not known to change files")
	requireFileChanges(t, `{"changes":`+difference+`}`, FileChangesWithDifferences(nil, fileChangesOf(t, difference), nil), "no arguments")
}

func TestFileChangesWithFiles(t *testing.T) {
	t.Parallel()
	with := func(arguments string, files ...string) *leapmuxv1.RequestedFileChanges {
		raw := json.RawMessage(arguments)
		return FileChangesWithFiles(FileChangesOfUnknownTool(raw), files, raw)
	}
	assert.Nil(t, with(`{"id":1}`))
	assert.Nil(t, with(`{"id":1}`, ""))
	requireFileChanges(t, `{"changes":[{"path":"/r/a"},{"path":"/r/b"}],"otherArgumentsJson":"{\"id\":1}"}`, with(`{"id":1}`, "/r/a", "/r/b", "/r/a"), "arguments without a file")
	requireFileChanges(t, `{"changes":[{"path":"/r/a"}]}`, with(`{"path":"a"}`, "/r/a"), "the file of the arguments is upgraded to the full path")
	requireFileChanges(t, `{"changes":[{"path":"/r/b"},{"path":"a"}]}`, with(`{"path":"a"}`, "/r/b"), "another file, which stands first")
	requireFileChanges(t, `{"patch":"*** Begin Patch\n*** Update File: a\n*** Move to: c d.txt\n"}`, with(`{"patch":"*** Begin Patch\n*** Update File: a\n*** Move to: c d.txt\n"}`, "/r/a", "/r/c d.txt"), "the files of a patch")
	requireFileChanges(t, `{"patch":"*** Begin Patch\n*** Add File: a","otherArgumentsJson":"{\"files\":1,\"files (2)\":[\"/r/b\"]}"}`, with(`{"p":"*** Begin Patch\n*** Add File: a","files":1}`, "/r/b"), "another file than the ones of a patch")
}

func TestListedChanges(t *testing.T) {
	t.Parallel()
	read := func(element *OrderedObject) *leapmuxv1.RequestedFileChange {
		path, _ := element.TakeString("path")
		return &leapmuxv1.RequestedFileChange{Path: path}
	}
	for list, want := range map[string]struct {
		paths      []string
		isComplete bool
	}{
		`[{"path":"a"},{"path":"b","note":null,"list":[]}]`: {[]string{"a", "b"}, true},
		`[{"path":"a","mode":7},{"path":"b"}]`:              {[]string{"a", "b"}, false},
		`[{"path":"a","isLink":false}]`:                     {[]string{"a"}, false},
		`[{"path":7}]`:                                      {[]string{""}, false},
		`["x",{"path":"a"}]`:                                {[]string{"a"}, false},
		`[]`:                                                {nil, true},
		``:                                                  {nil, true},
		`null`:                                              {nil, true},
		`{"path":"a"}`:                                      {nil, false},
	} {
		changes, isComplete := ListedChanges(json.RawMessage(list), read)
		var paths []string
		for _, change := range changes {
			paths = append(paths, change.GetPath())
		}
		assert.Equal(t, want.paths, paths, list)
		assert.Equal(t, want.isComplete, isComplete, list)
	}
}

func TestAddOtherArgument(t *testing.T) {
	t.Parallel()
	for others, want := range map[string]string{
		``:           `{"note":1}`,
		`{"a":2}`:    `{"a":2,"note":1}`,
		`{"note":2}`: `{"note":2,"note (2)":1}`,
		`{"note":1}`: `{"note":1}`,
		`["a"]`:      `{"arguments":["a"],"note":1}`,
		`"not JSON"`: `{"arguments":"not JSON","note":1}`,
	} {
		requested := &leapmuxv1.RequestedFileChanges{OtherArgumentsJson: others}
		AddOtherArgument(requested, "note", json.RawMessage(`1`))
		assert.Equal(t, want, requested.GetOtherArgumentsJson(), others)
	}
}

func TestIsSameFile(t *testing.T) {
	t.Parallel()
	for argument, want := range map[string]bool{
		"/private/tmp/r/a.txt": true, "/tmp/r/a.txt": true, "a.txt": true, "./r/a.txt": true, "r/a.txt": true, "../a.txt": true, "../../tmp/r/a.txt": true,
		"/a.txt": false, "../b.txt": false, "xa.txt": false, "b.txt": false, "": false, ".": false, "..": false,
	} {
		assert.Equal(t, want, IsSameFile("/private/tmp/r/a.txt", argument), argument)
	}
	assert.True(t, IsSameFile(`C:\r\a.txt`, `r\a.txt`))
	// Only these folders of macOS have a second name, and nobody says here which system it is.
	for file, want := range map[string]bool{
		"/tmp/x": true, "/var/x": true, "/etc/x": true, "/etc": true, "/app/x": false, "/tmpfiles/x": false,
	} {
		assert.Equal(t, want, IsSameFile("/private"+file, file), file)
	}
}

func TestFileChangesAtShowsThePathOfThePermission(t *testing.T) {
	t.Parallel()
	at := func(arguments string) *leapmuxv1.RequestedFileChanges {
		return FileChangesAt("/r/.git/config", FileChangesOfArguments(json.RawMessage(arguments)), json.RawMessage(arguments))
	}
	requireFileChanges(t, `{"changes":[{"path":"/r/.git/config","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}],"otherArgumentsJson":"{\"path\":\"/r/a\"}"}`,
		at(`{"path":"/r/a","file_path":"config","content":"x"}`), "the end of a path can be the one of many files")
	requireFileChanges(t, `{"changes":[{"path":"/r/.git/config","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}]}`, at(`{"path":"../.git/config","content":"x"}`), "a relative path")
	requireFileChanges(t, `{"changes":[{"path":"/r/.git/config"}],"otherArgumentsJson":"{\"path\":\"/r/a\",\"content\":\"x\"}"}`, at(`{"path":"/r/a","content":"x"}`), "another file")
	requireFileChanges(t, `{"changes":[{"path":"a.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}]}`,
		FileChangesAt("a.txt", FileChangesOfArguments(json.RawMessage(`{"path":"/r/a.txt","content":"x"}`)), json.RawMessage(`{"path":"/r/a.txt","content":"x"}`)),
		"workspace-relative permission path with absolute argument path")
	requireFileChanges(t, `{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"path\":\"/r/b.txt\",\"content\":\"x\"}"}`,
		FileChangesAt("a.txt", FileChangesOfArguments(json.RawMessage(`{"path":"/r/b.txt","content":"x"}`)), json.RawMessage(`{"path":"/r/b.txt","content":"x"}`)),
		"workspace-relative permission path with mismatched absolute argument path")
	requireFileChanges(t, `{"changes":[{"path":"/tmp/a.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}]}`,
		FileChangesAt("/tmp/a.txt", FileChangesOfArguments(json.RawMessage(`{"path":"/private/tmp/a.txt","content":"x"}`)), json.RawMessage(`{"path":"/private/tmp/a.txt","content":"x"}`)),
		"macOS symlinked /tmp permission path with /private/tmp argument path")
}

func TestPermissionCall(t *testing.T) {
	t.Parallel()
	assert.Nil(t, PermissionCall("", "", false))
	assert.True(t, PermissionCall("", "", true).GetIncomplete())
	assert.Equal(t, "{}", PermissionCall("", "{}", false).GetInputJson(), "no other argument is a statement also")
}
