package providerkit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestOtherMembers(t *testing.T) {
	t.Parallel()
	for record, want := range map[string]string{
		`{"b":1,"known":"x","a":{"c":null}}`:            `{"b":1,"a":{"c":null}}`,
		`{"none":null,"text":"","list":[],"object":{}}`: `{}`,
		`{"off":false,"zero":0,"on":true}`:              `{"off":false,"zero":0,"on":true}`,
		`{"known":1}`:                                   `{}`,
		`{}`:                                            `{}`,
		`"text"`:                                        `{}`,
		`not JSON`:                                      `{}`,
		``:                                              `{}`,
	} {
		assert.Equal(t, want, string(OtherMembers(json.RawMessage(record), "known", "absent").Encode()), record)
	}
}

func TestPermissionInput(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ subject, arguments, other, want string }{
		"only arguments":                       {`{}`, `{ "path": "a" }`, `{}`, `{ "path": "a" }`},
		"only arguments that are no object":    {`{}`, `not JSON`, `{}`, `not JSON`},
		"nothing":                              {`{}`, ``, `{}`, ``},
		"no arguments":                         {`{"path":"/r/a"}`, ``, `{"other":1}`, `{"path":"/r/a","other":1}`},
		"arguments with names of their own":    {`{"target":"x"}`, `{"b":1,"a":2}`, `{"other":1}`, `{"target":"x","b":1,"a":2,"other":1}`},
		"an argument with a name of the first": {`{"target":"x"}`, `{"b":1,"target":"y"}`, `{}`, `{"target":"x","arguments":{"b":1,"target":"y"}}`},
		"an argument with a name of the last":  {`{}`, `{"other":"y"}`, `{"other":1}`, `{"arguments":{"other":"y"},"other":1}`},
		"an empty argument with such a name":   {`{"target":"x"}`, `{"target":null}`, `{}`, `{"target":"x","arguments":{"target":null}}`},
		"arguments that are no object":         {`{"path":"/r/a"}`, `not JSON`, `{}`, `{"path":"/r/a","arguments":"not JSON"}`},
		"arguments in a list":                  {`{"path":"/r/a"}`, `[1]`, `{}`, `{"path":"/r/a","arguments":[1]}`},
		"the same file":                        {`{"path":"/r/a"}`, `{"path":"/r/a","file_path":"a","line":3}`, `{}`, `{"path":"/r/a","line":3}`},
		"another file":                         {`{"path":"/r/a"}`, `{"file_path":"/r/b","line":3}`, `{}`, `{"path":"/r/a","arguments":{"file_path":"/r/b","line":3}}`},
		"a file beside something else":         {`{"target":"x"}`, `{"path":"/r/b"}`, `{}`, `{"target":"x","arguments":{"path":"/r/b"}}`},
		"a path that is no text":               {`{"path":"/r/a"}`, `{"path":["/r/a"]}`, `{}`, `{"path":"/r/a","arguments":{"path":["/r/a"]}}`},
	} {
		subject, other := ReadOrderedObject(json.RawMessage(c.subject)), ReadOrderedObject(json.RawMessage(c.other))
		assert.Equal(t, c.want, string(PermissionInput(subject, json.RawMessage(c.arguments), other)), name)
		assert.Equal(t, c.subject, string(subject.Encode()), "%s: the reader can use the subject again", name)
	}
}

func TestAddToFileChanges(t *testing.T) {
	t.Parallel()
	none, other := &OrderedObject{}, ReadOrderedObject(json.RawMessage(`{"mode":"755"}`))
	AddToFileChanges(nil, none, other)
	for arguments, want := range map[string]string{
		``:             `{"mode":"755"}`,
		`{"line":1}`:   `{"line":1,"mode":"755"}`,
		`{"mode":"x"}`: `{"arguments":{"mode":"x"},"mode":"755"}`,
		`"not JSON"`:   `{"arguments":"not JSON","mode":"755"}`,
	} {
		requested := &leapmuxv1.RequestedFileChanges{OtherArgumentsJson: arguments}
		AddToFileChanges(requested, none, none)
		assert.Equal(t, arguments, requested.GetOtherArgumentsJson(), "nothing to add")
		AddToFileChanges(requested, none, other)
		assert.Equal(t, want, requested.GetOtherArgumentsJson(), arguments)
	}
}
