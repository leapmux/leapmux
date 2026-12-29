package providerkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

// OrderedObject is a JSON object that keeps its members in the order in
// which they were first set. A prompt builds a call's arguments with it, so
// the arguments read in the order of the request's own fields, and the order
// that the reader adds its own fields in.
//
// The zero value is an empty object, ready to use.
type OrderedObject struct {
	keys   []string
	values map[string]json.RawMessage
}

// ReadOrderedObject reads raw as a JSON object, in its own order. A member
// that raw states twice keeps its first place and its last value, as
// JSON.parse reads it. A value that is no JSON object reads as an empty
// object.
func ReadOrderedObject(raw json.RawMessage) *OrderedObject {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return &OrderedObject{}
	}
	object := &OrderedObject{}
	for decoder.More() {
		token, err := decoder.Token()
		key, isKey := token.(string)
		if err != nil || !isKey {
			return &OrderedObject{}
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return &OrderedObject{}
		}
		object.Set(key, value)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return &OrderedObject{}
	}
	if _, err := decoder.Token(); err != io.EOF {
		return &OrderedObject{}
	}
	return object
}

// Set gives key the value. A key that the object holds keeps its place and
// takes the new value, as a key of a JavaScript object spread does.
func (o *OrderedObject) Set(key string, value json.RawMessage) {
	if o.values == nil {
		o.values = make(map[string]json.RawMessage)
	}
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Get returns the value of key, or nil for a key that the object does not
// hold.
func (o *OrderedObject) Get(key string) json.RawMessage {
	if o == nil {
		return nil
	}
	return o.values[key]
}

// Keys returns the keys of the object in its order.
func (o *OrderedObject) Keys() []string {
	if o == nil {
		return nil
	}
	return slices.Clone(o.keys)
}

// Delete removes keys. It does nothing for a key that the object does not hold. A reader that deletes each member that
// it shows keeps the members that it does not know.
func (o *OrderedObject) Delete(keys ...string) {
	for _, key := range keys {
		if _, held := o.values[key]; held {
			delete(o.values, key)
			o.keys = slices.DeleteFunc(o.keys, func(other string) bool { return other == key })
		}
	}
}

// TakeString removes the member key and returns it, when it is a string. Any other value stays. So a reader that takes
// the members that it shows, and deletes the ones that say nothing, keeps every other member.
func (o *OrderedObject) TakeString(key string) (string, bool) {
	text, isText := RawString(o.Get(key))
	if isText {
		o.Delete(key)
	}
	return text, isText
}

// TakeObject is TakeString for a member that is an object. For any other value it returns an empty object. KeepRest puts
// the members back that the reader does not take.
func (o *OrderedObject) TakeObject(key string) (*OrderedObject, bool) {
	if _, isObject := RawObject(o.Get(key)); !isObject {
		return &OrderedObject{}, false
	}
	object := ReadOrderedObject(o.Get(key))
	o.Delete(key)
	return object, true
}

// KeepRest sets rest beside the other members (SetBeside) when a member of rest says something.
func (o *OrderedObject) KeepRest(key string, rest *OrderedObject) {
	rest.DeleteEmpty()
	if len(rest.keys) > 0 {
		o.SetBeside(key, rest.Encode())
	}
}

// DeleteEmpty removes each member that says nothing: a null, and an empty string, list, or object. A false value stays,
// because it can turn a protection off.
func (o *OrderedObject) DeleteEmpty() {
	for _, key := range o.Keys() {
		if value := o.values[key]; !StatesValue(value) && string(bytes.TrimSpace(value)) != "false" {
			o.Delete(key)
		}
	}
}

// SetBeside sets the value below key, and never replaces another value. When the object holds another value there, the
// new one gets the key with a number, so both of them stay visible.
func (o *OrderedObject) SetBeside(key string, value json.RawMessage) {
	free := key
	for number := 2; ; number++ {
		held, isHeld := o.values[free]
		if !isHeld {
			o.Set(free, value)
			return
		}
		if isSameJSON(held, value) {
			return
		}
		free = fmt.Sprintf("%s (%d)", key, number)
	}
}

// MergeBeside adds each member of other, in its order, and never replaces a value (SetBeside).
func (o *OrderedObject) MergeBeside(other *OrderedObject) {
	for _, key := range other.keys {
		o.SetBeside(key, other.values[key])
	}
}

// HasValue reports whether a member has the value.
func (o *OrderedObject) HasValue(value json.RawMessage) bool {
	return slices.ContainsFunc(o.keys, func(key string) bool { return isSameJSON(o.values[key], value) })
}

// AddArguments adds the arguments of a call to the members that its permission states. The user approves the
// permission, so its members win. An argument with the same name and another value stands in the member "arguments".
//
// Unlike PermissionInput (permission_input.go), which nests the whole arguments object whenever any key collides with
// subject, other, or filePathArguments, AddArguments merges non-colliding arguments flat and nests only differing keys.
func (o *OrderedObject) AddArguments(arguments json.RawMessage) {
	if !StatesValue(arguments) || o.HasValue(arguments) {
		return
	}
	if _, isObject := RawObject(arguments); !isObject {
		o.SetBeside("arguments", json.RawMessage(ArgumentsJSON(arguments)))
		return
	}
	stated, differing := ReadOrderedObject(arguments), &OrderedObject{}
	for _, key := range stated.keys {
		held, isHeld := o.values[key]
		if !isHeld {
			o.Set(key, stated.values[key])
		} else if !isSameJSON(held, stated.values[key]) {
			differing.Set(key, stated.values[key])
		}
	}
	o.KeepRest("arguments", differing)
}

// isSameJSON reports whether two values have the same JSON text, apart from the space around their parts.
func isSameJSON(one, other json.RawMessage) bool {
	var left, right bytes.Buffer
	return json.Compact(&left, one) == nil && json.Compact(&right, other) == nil && bytes.Equal(left.Bytes(), right.Bytes())
}

// DeletePairs removes each member whose name and value are both in pairs, and reports whether it removed one.
func (o *OrderedObject) DeletePairs(pairs map[string]string) bool {
	deleted := false
	for _, key := range o.Keys() {
		if value, listed := pairs[key]; listed && value == string(o.values[key]) {
			o.Delete(key)
			deleted = true
		}
	}
	return deleted
}

// Merge sets each member of other, in its order, as JavaScript's
// Object.assign does.
func (o *OrderedObject) Merge(other *OrderedObject) {
	if other == nil {
		return
	}
	for _, key := range other.keys {
		o.Set(key, other.values[key])
	}
}

// Text returns the object as JSON text, or "" when it has no member.
func (o *OrderedObject) Text() string {
	if len(o.keys) == 0 {
		return ""
	}
	return string(o.Encode())
}

// Encode returns the object as compact JSON text, with the keys written as
// JSONStringify writes them.
func (o *OrderedObject) Encode() json.RawMessage {
	var text bytes.Buffer
	text.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			text.WriteByte(',')
		}
		text.Write(JSONText(key))
		text.WriteByte(':')
		if err := json.Compact(&text, o.values[key]); err != nil {
			// A value is a member that ReadOrderedObject decoded, or a value that
			// a caller set. Only a caller that sets text that is not JSON makes
			// the object invalid, which is a programming error.
			panic(fmt.Sprintf("providerkit: encode an ordered JSON object: %v", err))
		}
	}
	text.WriteByte('}')
	return text.Bytes()
}
