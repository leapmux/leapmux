// Package yamlfile reads and writes a YAML file that a person writes for LeapMux, and it reads JSON also. The reader keeps
// the line of each value, it accepts no key that its caller does not know, and it says what is wrong without a type of Go.
//
// The reader uses the Node of the YAML library and not its decoder for structs. That decoder gives no line to the code
// after it, and its messages have the names of the Go types.
package yamlfile

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// ErrEmpty says that a file has no document.
var ErrEmpty = errors.New("the file is empty")

// Error is one fault of a value that somebody wrote.
type Error struct {
	// Line is the line in the file. It is 0 for a value from another place, such as a flag.
	Line int
	// Message says what is wrong. It is empty with Err.
	Message string
	// Hint says how to repair it, or it is empty.
	Hint string
	// Err is the error of somebody else for this value, such as of a search for a name.
	Err error
}

func (e *Error) Error() string {
	text := e.Message
	if e.Err != nil {
		text = e.Err.Error()
	}
	if e.Line == 0 {
		return text
	}
	return fmt.Sprintf("line %d: %s", e.Line, text)
}

func (e *Error) Unwrap() error { return e.Err }

// Errorf returns the fault of a value at a line.
func Errorf(line int, format string, args ...any) *Error {
	return &Error{Line: line, Message: fmt.Sprintf(format, args...)}
}

// Value is one value that somebody wrote. The zero Value says that nobody wrote it.
type Value[T any] struct {
	V   T
	Set bool
	// Line is the line in the file. It is 0 for a value from another place, such as a flag.
	Line int
	// isBlock writes a text on the lines below its key.
	isBlock bool
}

// Of returns a value that has no line.
func Of[T any](v T) Value[T] { return Value[T]{V: v, Set: true} }

// BlockOf is Of for a text that Write puts on the lines below its key, behind "|", also when it has only one line. In one
// line, a person who edits a command loses a "!" at its start and everything after " #".
func BlockOf(text string) Value[string] { return Value[string]{V: text, Set: true, isBlock: true} }

// IsZero lets `omitempty` of YAML and `omitzero` of JSON leave out a value that nobody wrote.
func (v Value[T]) IsZero() bool { return !v.Set }

func (v Value[T]) MarshalYAML() (any, error) {
	if text, isText := any(v.V).(string); isText && v.isBlock {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: text, Style: yaml.LiteralStyle}, nil
	}
	return v.V, nil
}

func (v Value[T]) MarshalJSON() ([]byte, error) { return json.Marshal(v.V) }

// file is the state of one Read.
type file struct {
	objects []*Object
	fault   *Error
}

// Object is one mapping of a file. A reader takes each key that it knows. Read then refuses the keys that nobody took.
type Object struct {
	// Line is the line of the object.
	Line int
	file *file
	// what says what the object is, for the message about an unknown key.
	what string
	// prefix stands before each key in a message.
	prefix string
	values map[string]yaml.Node
}

// Read reads the one document of a file. The function read takes the keys from its top level. Read returns ErrEmpty, or
// an *Error with the first fault.
func Read(data []byte, read func(*Object)) error {
	document, err := oneDocument(data)
	if err != nil {
		return err
	}
	f := &file{}
	if top := f.object(document, "the file"); top != nil {
		read(top)
	}
	if f.fault == nil {
		f.fault = f.unknownKey()
	}
	if f.fault != nil {
		return f.fault
	}
	return nil
}

// ReadList reads a file whose single document is a list of objects. It returns ErrEmpty, or an *Error with the first fault.
func ReadList(data []byte, read func([]*Object)) error {
	document, err := oneDocument(data)
	if err != nil {
		return err
	}
	f := &file{}
	list := resolved(document)
	if list.Kind != yaml.SequenceNode {
		return Errorf(document.Line, "the file must be a list")
	}
	var items []*Object
	for i, item := range list.Content {
		if child := f.object(item, fmt.Sprintf("item[%d]", i)); child != nil {
			items = append(items, child)
		}
	}
	if f.fault == nil {
		read(items)
	}
	if f.fault == nil {
		f.fault = f.unknownKey()
	}
	if f.fault != nil {
		return f.fault
	}
	return nil
}

func oneDocument(data []byte) (*yaml.Node, error) {
	loader, err := yaml.NewLoader(bytes.NewReader(joinSurrogates(data)), yaml.WithV3Defaults())
	if err != nil {
		return nil, err
	}
	var first, second yaml.Node
	switch err := loader.Load(&first); {
	case errors.Is(err, io.EOF):
		return nil, ErrEmpty
	case err != nil:
		return nil, faultOf(err)
	}
	switch err := loader.Load(&second); {
	case err == nil:
		return nil, Errorf(second.Line, "the file has a second document. Put everything into one document")
	case !errors.Is(err, io.EOF):
		return nil, faultOf(err)
	}
	if err := checkNodes(&first); err != nil {
		return nil, err
	}
	// Only this call checks for an anchor that contains itself, and for a small file that anchors turn into a huge one. The
	// functions below follow each anchor, so they need the check first.
	var everything any
	if err := first.Load(&everything, yaml.WithV3Defaults()); err != nil {
		return nil, faultOf(err)
	}
	return first.Content[0], nil
}

// jsonEscape finds each escape of a JSON text, and a pair of surrogates as one.
var jsonEscape = regexp.MustCompile(`\\u[dD][89abAB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}|\\.`)

// joinSurrogates writes each character that JSON has as two escapes, such as \ud83d\ude00, as itself. Many programs write an
// emoji so, and YAML knows no such pair. Another file stays as it is.
func joinSurrogates(data []byte) []byte {
	if !json.Valid(data) {
		return data
	}
	return jsonEscape.ReplaceAllFunc(data, func(escape []byte) []byte {
		if len(escape) == 2 {
			return escape
		}
		var char string
		if json.Unmarshal(slices.Concat([]byte{'"'}, escape, []byte{'"'}), &char) != nil {
			return escape
		}
		return []byte(char)
	})
}

// checkNodes refuses two things that the library accepts, and that nobody means:
//
//   - A list, an object, or nothing as a key, such as from `title: {{name}}`. The library ignores a key that is nothing,
//     and its message about the others has a type of Go.
//   - A text that starts with "!" and has no quotes, such as `check: ! pgrep nginx`. YAML takes the "!" for a tag, so the
//     command would mean the opposite.
func checkNodes(node *yaml.Node) error {
	for i, child := range node.Content {
		if key := resolved(child); node.Kind == yaml.MappingNode && i%2 == 0 && (key.Kind != yaml.ScalarNode || isNull(key)) {
			return Errorf(child.Line, "a key must be a text. Put a text with { or [ at its start in quotes")
		}
		if strings.HasPrefix(child.Tag, "!") && !strings.HasPrefix(child.Tag, "!!") {
			return Errorf(child.Line, "a text that starts with ! needs quotes")
		}
		if err := checkNodes(child); err != nil {
			return err
		}
	}
	return nil
}

// resolved returns the node that an alias stands for, or node.
func resolved(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func isNull(node *yaml.Node) bool { return node.ShortTag() == "!!null" }

// plainer has a text for each message of the library that does not say what to do. The first one is common: a schedule of
// cron starts with "*" often.
var plainer = map[string]string{
	"did not find expected alphabetic or numeric character": "a text that starts with * or & needs quotes, such as '*/5 * * * *'",
	"found character that cannot start any token":           "a text that starts with @, %, or ` needs quotes, and only spaces can stand before a key",
}

// faultOf returns the first fault that the library found.
func faultOf(err error) error {
	one, ok := errors.AsType[*yaml.LoadError](err)
	if all, several := errors.AsType[*yaml.LoadErrors](err); several && len(all.Errors) > 0 {
		one, ok = all.Errors[0], true
	}
	if !ok {
		return err
	}
	return Errorf(one.Mark.Line, "%s", cmp.Or(plainer[one.Message], one.Message))
}

func (f *file) fail(fault *Error) {
	if f.fault == nil {
		f.fault = fault
	}
}

// object returns node as an object, or nil when it is none.
func (f *file) object(node *yaml.Node, what string) *Object {
	o := &Object{Line: node.Line, file: f, what: what, values: map[string]yaml.Node{}}
	// The library applies the merge keys here.
	if target := resolved(node); target.Kind != yaml.MappingNode || target.Load(&o.values, yaml.WithV3Defaults()) != nil {
		f.fail(Errorf(node.Line, "%s must be an object with keys", what))
		return nil
	}
	f.objects = append(f.objects, o)
	return o
}

// unknownKey returns the first key that nobody took.
func (f *file) unknownKey() *Error {
	var first *Error
	for _, o := range f.objects {
		for _, key := range slices.Sorted(maps.Keys(o.values)) {
			if line := o.values[key].Line; first == nil || line < first.Line {
				first = Errorf(line, "%s has no key %q", o.what, o.prefix+key)
			}
		}
	}
	return first
}

// Is says what the object is, for the message about an unknown key: "an agent tab has no key ...".
func (o *Object) Is(what string) { o.what = what }

// Fail reports a fault that the reader found. The first one wins.
func (o *Object) Fail(fault *Error) { o.file.fail(fault) }

// LineOf returns the line of the value of a key that nobody took yet, or 0 when nobody wrote the key.
func (o *Object) LineOf(key string) int { return o.values[key].Line }

func (o *Object) take(key string) (*yaml.Node, bool) {
	node, ok := o.values[key]
	delete(o.values, key)
	return &node, ok
}

// Scalar is the type of a value that Take reads.
type Scalar interface {
	string | bool | int | uint32 | float64 | []float64
}

func wanted[T Scalar]() string {
	var zero T
	switch any(zero).(type) {
	case string:
		return "a text"
	case bool:
		return "true or false"
	case uint32:
		return "a whole number that is not below 0"
	case int:
		return "a whole number"
	case float64:
		return "a number"
	default:
		return "a list of numbers"
	}
}

// Take returns the value of a key. A number or a word such as true also counts as a text, because a person writes many
// texts so.
func Take[T Scalar](o *Object, key string) Value[T] {
	node, ok := o.take(key)
	if !ok {
		return Value[T]{}
	}
	value := Value[T]{Set: true, Line: node.Line}
	if isNull(node) || node.Load(&value.V, yaml.WithV3Defaults()) != nil {
		o.Fail(Errorf(node.Line, "%s must be %s", o.prefix+key, wanted[T]()))
	}
	return value
}

// TakePath is Take for a path. It refuses a number and a ~ without quotes, which YAML reads as nothing. So no agent gets
// another folder than the one that the person meant.
func TakePath(o *Object, key string) Value[string] {
	node, ok := o.take(key)
	if !ok {
		return Value[string]{}
	}
	return o.path(node, o.prefix+key)
}

func (o *Object) path(node *yaml.Node, name string) Value[string] {
	value := Value[string]{Set: true, Line: node.Line}
	if node.ShortTag() != "!!str" || node.Load(&value.V, yaml.WithV3Defaults()) != nil {
		o.Fail(Errorf(node.Line, "%s must be a path. Put a path such as ~ or 42 in quotes", name))
	}
	return value
}

// TakePaths returns a list of paths, each one with its own line.
func TakePaths(o *Object, key string) []Value[string] {
	node, ok := o.take(key)
	if !ok {
		return nil
	}
	var paths []Value[string]
	for i, item := range o.items(node, key) {
		paths = append(paths, o.path(item, fmt.Sprintf("%s%s[%d]", o.prefix, key, i)))
	}
	return paths
}

// TakeStrings returns a list of texts, each one with its own line.
func TakeStrings(o *Object, key string) []Value[string] {
	node, ok := o.take(key)
	if !ok {
		return nil
	}
	var values []Value[string]
	for i, item := range o.items(node, key) {
		v := Value[string]{Set: true, Line: item.Line}
		if isNull(item) || item.Load(&v.V, yaml.WithV3Defaults()) != nil {
			o.Fail(Errorf(item.Line, "%s%s[%d] must be a text", o.prefix, key, i))
			continue
		}
		values = append(values, v)
	}
	return values
}

// TakeTexts returns an object whose keys the reader does not know, such as the options of an agent.
func TakeTexts(o *Object, key string) map[string]Value[string] {
	child := o.Object(key)
	if child == nil || len(child.values) == 0 {
		return nil
	}
	child.prefix = o.prefix + key + "."
	texts := make(map[string]Value[string], len(child.values))
	for _, name := range slices.Sorted(maps.Keys(child.values)) {
		texts[name] = Take[string](child, name)
	}
	return texts
}

// Object returns the object of a key, or nil when nobody wrote one.
func (o *Object) Object(key string) *Object {
	node, ok := o.take(key)
	if !ok || isNull(node) {
		return nil
	}
	return o.file.object(node, o.prefix+key)
}

// Objects returns the objects of a list. It leaves out an item that is no object, after it reported the fault.
func (o *Object) Objects(key string) []*Object {
	node, ok := o.take(key)
	if !ok || isNull(node) {
		return nil
	}
	var objects []*Object
	for i, item := range o.items(node, key) {
		if child := o.file.object(item, fmt.Sprintf("%s%s[%d]", o.prefix, key, i)); child != nil {
			objects = append(objects, child)
		}
	}
	return objects
}

func (o *Object) items(node *yaml.Node, key string) []*yaml.Node {
	list := resolved(node)
	if list.Kind != yaml.SequenceNode {
		o.Fail(Errorf(node.Line, "%s must be a list", o.prefix+key))
		return nil
	}
	return list.Content
}
