package yamlfile

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

// sample has one key for each kind of value.
type sample struct {
	Name   Value[string]
	Dir    Value[string]
	Dirs   []Value[string]
	On     Value[bool]
	Count  Value[uint32]
	Number Value[int]
	Ratio  Value[float64]
	Ratios Value[[]float64]
	Texts  map[string]Value[string]
	Child  *sample
	Items  []sample
}

func readSample(o *Object) sample {
	s := sample{
		Name:   Take[string](o, "name"),
		Dir:    TakePath(o, "dir"),
		Dirs:   TakePaths(o, "dirs"),
		On:     Take[bool](o, "on"),
		Count:  Take[uint32](o, "count"),
		Number: Take[int](o, "number"),
		Ratio:  Take[float64](o, "ratio"),
		Ratios: Take[[]float64](o, "ratios"),
		Texts:  TakeTexts(o, "texts"),
	}
	if child := o.Object("child"); child != nil {
		read := readSample(child)
		s.Child = &read
	}
	for _, item := range o.Objects("items") {
		s.Items = append(s.Items, readSample(item))
	}
	return s
}

func read(t *testing.T, data string) (sample, error) {
	t.Helper()
	var s sample
	err := Read([]byte(data), func(o *Object) { s = readSample(o) })
	return s, err
}

func at[T any](line int, v T) Value[T] { return Value[T]{V: v, Set: true, Line: line} }

func TestRead_KeepsTheLineOfEachValue(t *testing.T) {
	t.Parallel()
	got, err := read(t, `name: 2026
dir: ~/src
dirs:
  - /a
  - "/b,c "
on: true
count: 2
number: -1
ratio: 1
ratios: [0.5, 1]
texts:
  fastMode: true
  sandbox: ""
child:
  name: x
items:
  - name: y
  - {}
`)
	require.NoError(t, err)
	assert.Equal(t, sample{
		Name:   at(1, "2026"),
		Dir:    at(2, "~/src"),
		Dirs:   []Value[string]{at(4, "/a"), at(5, "/b,c ")},
		On:     at(6, true),
		Count:  at(7, uint32(2)),
		Number: at(8, -1),
		Ratio:  at(9, 1.0),
		Ratios: at(10, []float64{0.5, 1}),
		Texts:  map[string]Value[string]{"fastMode": at(12, "true"), "sandbox": at(13, "")},
		Child:  &sample{Name: at(15, "x")},
		Items:  []sample{{Name: at(17, "y")}, {}},
	}, got)
}

func TestRead_ReadsJSON(t *testing.T) {
	t.Parallel()
	got, err := read(t, "{\n  \"name\": \"x\",\n  \"dirs\": [\"/a\"]\n}\n")
	require.NoError(t, err)
	assert.Equal(t, sample{Name: at(2, "x"), Dirs: []Value[string]{at(3, "/a")}}, got)
}

// A program such as the json.dumps of Python writes each emoji as two escapes. YAML knows no such pair.
func TestRead_JoinsTheSurrogatesOfJSON(t *testing.T) {
	t.Parallel()
	got, err := read(t, `{
  "name": "\ud83d\ude80 \uD83D\uDE00 \u00e9 \\ud83d\\ude80 \"\/",
  "dir": "/\\\ud83d\ude80"
}`)
	require.NoError(t, err)
	assert.Equal(t, sample{Name: at(2, `🚀 😀 é \ud83d\ude80 "/`), Dir: at(3, `/\🚀`)}, got)

	_, err = read(t, `{"name": "\ud83d"}`)
	assert.ErrorContains(t, err, "line 1: ", "one half is no character")
	got, err = read(t, "name: '\\ud83d\\ude80'\n")
	require.NoError(t, err)
	assert.Equal(t, `\ud83d\ude80`, got.Name.V, "a text of YAML in single quotes has no escapes")
}

func TestObject_LineOf(t *testing.T) {
	t.Parallel()
	require.NoError(t, Read([]byte("name: x\nitems: []\n"), func(o *Object) {
		assert.Equal(t, 2, o.LineOf("items"))
		assert.Zero(t, o.LineOf("child"))
		assert.Empty(t, o.Objects("items"))
		assert.Zero(t, o.LineOf("items"), "somebody took it")
		Take[string](o, "name")
	}))
}

// A person can state common keys once with an anchor. The reader of a key does not see the difference.
func TestRead_FollowsAnchorsAndMergeKeys(t *testing.T) {
	t.Parallel()
	got, err := read(t, `child: &common
  name: x
  dir: /a
items:
  - <<: *common
    dir: /b
  - *common
`)
	require.NoError(t, err)
	assert.Equal(t, []sample{{Name: at(2, "x"), Dir: at(6, "/b")}, {Name: at(2, "x"), Dir: at(3, "/a")}}, got.Items)
}

func TestRead_ANullObjectOrListIsAbsent(t *testing.T) {
	t.Parallel()
	got, err := read(t, "child: null\nitems:\ntexts: ~\n")
	require.NoError(t, err)
	assert.Equal(t, sample{}, got)
}

func TestRead_SaysTheLineAndTheKeyOfAFault(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ data, want string }{
		"an unknown key":                {"name: x\nnmae: y\n", `line 2: the file has no key "nmae"`},
		"an unknown key below":          {"child:\n  name: x\n  nmae: y\n", `line 3: child has no key "nmae"`},
		"an unknown key in a list":      {"items:\n  - {}\n  - nmae: y\n", `line 3: items[1] has no key "nmae"`},
		"the first of two unknown keys": {"b: 1\na: 1\nchild: {c: 1}\n", `line 1: the file has no key "b"`},
		"an unknown key that is null":   {"nmae:\n", `line 1: the file has no key "nmae"`},
		"a key twice":                   {"name: x\nname: y\n", `line 2: mapping key "name" already defined at line 1`},
		"a second document":             {"name: x\n---\nname: y\n", "line 2: the file has a second document. Put everything into one document"},
		"an empty second document":      {"name: x\n---\n", "line 2: the file has a second document. Put everything into one document"},
		"a text that is null":           {"name:\n", "line 1: name must be a text"},
		"a text that is a list":         {"name: [x]\n", "line 1: name must be a text"},
		"a path that is a number":       {"dir: 42\n", "line 1: dir must be a path. Put a path such as ~ or 42 in quotes"},
		"a path that is null":           {"dir: ~\n", "line 1: dir must be a path. Put a path such as ~ or 42 in quotes"},
		"a path in a list":              {"dirs:\n  - /a\n  - 3\n", "line 3: dirs[1] must be a path. Put a path such as ~ or 42 in quotes"},
		"paths that are no list":        {"dirs: /a\n", "line 1: dirs must be a list"},
		"paths that are null":           {"dirs: null\n", "line 1: dirs must be a list"},
		"a boolean in quotes":           {"on: 'true'\n", "line 1: on must be true or false"},
		"a number below 0":              {"count: -1\n", "line 1: count must be a whole number that is not below 0"},
		"a number with a fraction":      {"number: 1.5\n", "line 1: number must be a whole number"},
		"a number that is a text":       {"ratio: x\n", "line 1: ratio must be a number"},
		"numbers that are a number":     {"ratios: 1\n", "line 1: ratios must be a list of numbers"},
		"an object that is a text":      {"child: x\n", "line 1: child must be an object with keys"},
		"an item that is null":          {"items: [null]\n", "line 1: items[0] must be an object with keys"},
		"items that are an object":      {"items: {name: x}\n", "line 1: items must be a list"},
		"a free key with a list":        {"texts:\n  sandbox: [x]\n", "line 2: texts.sandbox must be a text"},
		"a text as the file":            {"hello\n", "line 1: the file must be an object with keys"},
		"nothing as the file":           {"null\n", "line 1: the file must be an object with keys"},
		"a variable that nobody filled": {"dir: /a\nname: {{name}}\n", "line 2: a key must be a text. Put a text with { or [ at its start in quotes"},
		"a key that is null":            {"~: x\n", "line 1: a key must be a text. Put a text with { or [ at its start in quotes"},
		// YAML reads these texts as something else, and a person who writes a command or a schedule does not know that.
		"a text with a star":     {"dir: /a\nname: */5 * * * *\n", "line 2: a text that starts with * or & needs quotes, such as '*/5 * * * *'"},
		"a text with an at sign": {"name: @here\n", "line 1: a text that starts with @, %, or ` needs quotes, and only spaces can stand before a key"},
		"a tab before a key":     {"child:\n\tname: x\n", "line 2: a text that starts with @, %, or ` needs quotes, and only spaces can stand before a key"},
		"a negated command":      {"dir: /a\nname: ! pgrep nginx\n", "line 2: a text that starts with ! needs quotes"},
		"a tag":                  {"items:\n  - !include x\n", "line 2: a text that starts with ! needs quotes"},
		"a key with a tag":       {"!x name: x\n", "line 1: a text that starts with ! needs quotes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := read(t, tc.data)
			fault, ok := errors.AsType[*Error](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.want, fault.Error())
		})
	}
}

// A type of Go in a message helps nobody who writes a file. The texts of the library reach the user only for a fault of
// the syntax.
func TestRead_AFaultOfTheSyntaxHasItsLine(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"in the first document":  "name: x\ndirs: [\n",
		"in the second document": "name: x\n---\na: b: c\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := read(t, data)
			fault, ok := errors.AsType[*Error](err)
			require.True(t, ok, "%v", err)
			assert.Positive(t, fault.Line)
			assert.NotContains(t, fault.Error(), "interface")
		})
	}
}

func TestRead_RefusesAFileWithoutADocument(t *testing.T) {
	t.Parallel()
	for _, data := range []string{"", " \n", "# only a comment\n"} {
		_, err := read(t, data)
		assert.ErrorIs(t, err, ErrEmpty, "%q", data)
	}
}

// Without a check, the reader of nested objects follows such a file without an end.
func TestRead_EndsForAnAnchorThatContainsItself(t *testing.T) {
	t.Parallel()
	for _, data := range []string{"child: &x\n  child: *x\n", "items: &x\n  - items: *x\n"} {
		_, err := read(t, data)
		assert.ErrorContains(t, err, "contains itself", "%q", data)
	}
}

func TestRead_RefusesAFileThatAnchorsMakeHuge(t *testing.T) {
	t.Parallel()
	var file strings.Builder
	file.WriteString("texts: &a0 {x: y}\n")
	previous := "*a0"
	for i := 1; i <= 9; i++ {
		name := "a" + string(rune('0'+i))
		file.WriteString(name + ": &" + name + " [" + strings.Repeat(previous+", ", 9) + previous + "]\n")
		previous = "*" + name
	}
	_, err := read(t, file.String())
	assert.ErrorContains(t, err, "alias")
}

// The reader reports what it finds itself with the same type, and the first fault wins.
func TestObject_Fail(t *testing.T) {
	t.Parallel()
	err := Read([]byte("name: x\nnmae: y\n"), func(o *Object) {
		o.Fail(Errorf(o.Line, "first %d", 1))
		o.Fail(Errorf(2, "second"))
	})
	assert.EqualError(t, err, "line 1: first 1")
}

func TestObject_IsNamesTheObjectOfAnUnknownKey(t *testing.T) {
	t.Parallel()
	err := Read([]byte("nmae: y\n"), func(o *Object) { o.Is("an agent tab") })
	assert.EqualError(t, err, `line 1: an agent tab has no key "nmae"`)
}

func TestError(t *testing.T) {
	t.Parallel()
	cause := errors.New("there is no role")
	assert.Equal(t, "line 3: there is no role", (&Error{Line: 3, Err: cause}).Error())
	assert.ErrorIs(t, &Error{Line: 3, Err: cause}, cause)
	assert.Equal(t, "--base is empty", Errorf(0, "%s is empty", "--base").Error(), "a flag has no line")
}

// A Value writes only what somebody wrote, also when that is false or empty.
func TestValue_Writes(t *testing.T) {
	t.Parallel()
	type file struct {
		A Value[string]            `json:"a,omitzero" yaml:"a,omitempty"`
		B Value[bool]              `json:"b,omitzero" yaml:"b,omitempty"`
		C Value[string]            `json:"c,omitzero" yaml:"c,omitempty"`
		D []Value[string]          `json:"d,omitempty" yaml:"d,omitempty"`
		E map[string]Value[string] `json:"e,omitempty" yaml:"e,omitempty"`
	}
	value := file{A: Of(""), B: Of(false), D: []Value[string]{Of("true")}, E: map[string]Value[string]{"k": at(4, "5")}}

	asYAML, err := yaml.Marshal(value)
	require.NoError(t, err)
	assert.Equal(t, "a: \"\"\nb: false\nd:\n    - \"true\"\ne:\n    k: \"5\"\n", string(asYAML))
	asJSON, err := json.Marshal(value)
	require.NoError(t, err)
	assert.Equal(t, `{"a":"","b":false,"d":["true"],"e":{"k":"5"}}`, string(asJSON))
}

func TestReadListAndTakeStrings(t *testing.T) {
	t.Parallel()
	type item struct {
		Name Value[string]
		Tags []Value[string]
	}
	readItems := func(data string) ([]item, error) {
		var out []item
		err := ReadList([]byte(data), func(objs []*Object) {
			for _, o := range objs {
				out = append(out, item{
					Name: Take[string](o, "name"),
					Tags: TakeStrings(o, "tags"),
				})
			}
		})
		return out, err
	}

	got, err := readItems("- name: first\n  tags:\n    - a\n    - b\n- name: second\n")
	require.NoError(t, err)
	assert.Equal(t, []item{
		{Name: at(1, "first"), Tags: []Value[string]{at(3, "a"), at(4, "b")}},
		{Name: at(5, "second")},
	}, got)

	empty, err := readItems("[]\n")
	require.NoError(t, err)
	assert.Empty(t, empty)

	_, err = readItems("")
	assert.ErrorIs(t, err, ErrEmpty)
	_, err = readItems("name: not-a-list\n")
	assert.EqualError(t, err, "line 1: the file must be a list")
	_, err = readItems("- name: x\n  tags: scalar\n")
	assert.EqualError(t, err, "line 2: tags must be a list")
	_, err = readItems("- name: x\n  tags: [null]\n")
	assert.EqualError(t, err, "line 2: tags[0] must be a text")
	_, err = readItems("- unknown: 1\n")
	assert.EqualError(t, err, `line 1: item[0] has no key "unknown"`)
}
