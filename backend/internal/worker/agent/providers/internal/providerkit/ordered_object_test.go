package providerkit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrderedObjectZeroValueIsAnEmptyObject(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	assert.Equal(t, `{}`, string(object.Encode()))
	assert.Nil(t, object.Get("missing"))
	object.Set("b", json.RawMessage(`2`))
	object.Set("a", json.RawMessage(`1`))
	object.Set("b", json.RawMessage(`3`))
	assert.Equal(t, `{"b":3,"a":1}`, string(object.Encode()), "a key set again keeps its place and takes the new value")
	assert.JSONEq(t, `1`, string(object.Get("a")))
}

func TestReadOrderedObject(t *testing.T) {
	t.Parallel()
	object := ReadOrderedObject(json.RawMessage(`{ "z": { "deep": [1, 2] }, "a": "x", "z": "last" }`))
	assert.Equal(t, `{"z":"last","a":"x"}`, string(object.Encode()), "a key stated twice keeps its first place and its last value")

	for _, raw := range []string{``, `null`, `[]`, `"text"`, `{`, `{"a":}`, `not json`} {
		assert.Equal(t, `{}`, string(ReadOrderedObject(json.RawMessage(raw)).Encode()), "%q reads as an empty object", raw)
	}
}

func TestOrderedObjectMergeKeepsTheOrderOfEachSide(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	object.Set("patterns", json.RawMessage(`["ls"]`))
	object.Set("cwd", json.RawMessage(`"/old"`))
	object.Merge(ReadOrderedObject(json.RawMessage(`{"timeout":5,"cwd":"/new"}`)))
	assert.Equal(t, `{"patterns":["ls"],"cwd":"/new","timeout":5}`, string(object.Encode()), "a merged key that the object holds keeps its place, as Object.assign keeps it")
}

func TestOrderedObjectMergeIgnoresNil(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	object.Set("a", json.RawMessage(`1`))
	assert.NotPanics(t, func() { object.Merge(nil) })
	assert.Equal(t, `{"a":1}`, string(object.Encode()))
}

func TestOrderedObjectEncodesKeysAsJSONStringify(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	object.Set("a<b>\u2028", json.RawMessage(`"v"`))
	assert.Equal(t, "{\"a<b>\u2028\":\"v\"}", string(object.Encode()))
}

func TestOrderedObjectEncodePanicsOnAValueThatIsNotJSON(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	object.Set("a", json.RawMessage(`not json`))
	assert.Panics(t, func() { object.Encode() })
}

func TestOrderedObjectDelete(t *testing.T) {
	t.Parallel()
	object := ReadOrderedObject(json.RawMessage(`{"a":1,"b":2,"c":3}`))
	object.Delete("b")
	object.Delete("missing")
	assert.Equal(t, []string{"a", "c"}, object.Keys())
	assert.Nil(t, object.Get("b"))
	object.Set("b", json.RawMessage(`4`))
	assert.Equal(t, `{"a":1,"c":3,"b":4}`, string(object.Encode()), "a key that comes back stands at the end")
	var empty OrderedObject
	assert.NotPanics(t, func() { empty.Delete("a") })
	assert.Empty(t, empty.Keys())
}

func TestOrderedObjectDeletePairs(t *testing.T) {
	object := ReadOrderedObject([]byte(`{"a":false,"b":true,"c":"x","d":false}`))
	pairs := map[string]string{"a": "false", "b": "false", "c": `"x"`, "e": "1"}
	assert.True(t, object.DeletePairs(pairs))
	assert.JSONEq(t, `{"b":true,"d":false}`, string(object.Encode()), "only the exact value goes, and only a listed name")
	assert.False(t, object.DeletePairs(pairs))
	assert.False(t, object.DeletePairs(nil))
}

func TestOrderedObjectTakeKeepsWhatItDoesNotRead(t *testing.T) {
	t.Parallel()
	object := ReadOrderedObject(json.RawMessage(`{"a":"x","b":7,"c":{"d":"y","e":1},"f":null,"g":""}`))
	text, isText := object.TakeString("a")
	assert.True(t, isText)
	assert.Equal(t, "x", text)
	_, isText = object.TakeString("b")
	assert.False(t, isText, "another value stays")
	text, isText = object.TakeString("g")
	assert.True(t, isText, "an empty text is a text")
	assert.Empty(t, text)

	nested, isObject := object.TakeObject("c")
	require.True(t, isObject)
	_, _ = nested.TakeString("d")
	assert.Equal(t, []string{"b", "f"}, object.Keys())
	object.KeepRest("c", nested)
	assert.Equal(t, `{"b":7,"f":null,"c":{"e":1}}`, object.Text())

	nothing, isObject := object.TakeObject("b")
	assert.False(t, isObject)
	object.KeepRest("z", nothing)
	assert.Equal(t, []string{"b", "f", "c"}, object.Keys(), "an object without a statement leaves no member")
}

func TestOrderedObjectDeleteEmpty(t *testing.T) {
	t.Parallel()
	object := ReadOrderedObject(json.RawMessage(`{"a":null,"b":"","c":[],"d":{},"e":false,"f":0,"g":[null]}`))
	object.DeleteEmpty()
	assert.Equal(t, `{"e":false,"f":0,"g":[null]}`, object.Text(), "a false value can turn a protection off")
	object.Delete("e", "f", "g")
	assert.Empty(t, object.Text())
	assert.Equal(t, `{}`, string(object.Encode()))
}

func TestOrderedObjectSetBeside(t *testing.T) {
	t.Parallel()
	var object OrderedObject
	for _, value := range []string{`1`, ` 1 `, `2`, `3`, `2`} {
		object.SetBeside("a", json.RawMessage(value))
	}
	assert.Equal(t, `{"a":1,"a (2)":2,"a (3)":3}`, object.Text(), "each other value stands once")
	object.MergeBeside(ReadOrderedObject(json.RawMessage(`{"b":1,"a":4,"a (2)":2}`)))
	assert.Equal(t, `{"a":1,"a (2)":2,"a (3)":3,"b":1,"a (4)":4}`, object.Text())
}

func TestOrderedObjectAddArguments(t *testing.T) {
	t.Parallel()
	for arguments, want := range map[string]string{
		`{"b":2}`:                           `{"path":"/a","n":0,"b":2}`,
		`{"path":"/a","n":0}`:               `{"path":"/a","n":0}`,
		`{"path":"/b","n":1,"b":2}`:         `{"path":"/a","n":0,"b":2,"arguments":{"path":"/b","n":1}}`,
		`{"path":"/b","arguments":{"x":1}}`: `{"path":"/a","n":0,"arguments":{"x":1},"arguments (2)":{"path":"/b"}}`,
		`{"path":null,"n":""}`:              `{"path":"/a","n":0}`,
		`"text"`:                            `{"path":"/a","n":0,"arguments":"text"}`,
		`not JSON`:                          `{"path":"/a","n":0,"arguments":"not JSON"}`,
		``:                                  `{"path":"/a","n":0}`,
		`{}`:                                `{"path":"/a","n":0}`,
	} {
		object := ReadOrderedObject(json.RawMessage(`{"path":"/a","n":0}`))
		object.AddArguments(json.RawMessage(arguments))
		assert.Equal(t, want, object.Text(), arguments)
	}
	object := ReadOrderedObject(json.RawMessage(`{"input":{"a":1}}`))
	object.AddArguments(json.RawMessage(`{ "a": 1 }`))
	assert.Equal(t, `{"input":{"a":1}}`, object.Text(), "a member has the arguments already")
}
