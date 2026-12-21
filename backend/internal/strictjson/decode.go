// Package strictjson decodes closed records on private control transports.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

var errInvalid = errors.New("invalid private control message")

// Decode requires each JSON field once, with exact spelling. Only pointers,
// maps and slices can be null. Untagged fields keep their Go spelling.
func Decode(data []byte, target any) error {
	if !utf8.Valid(data) {
		return errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := read(d, reflect.ValueOf(target).Elem()); err != nil || d.Decode(new(any)) != io.EOF {
		return errInvalid
	}
	return nil
}

func read(d *json.Decoder, v reflect.Value) error {
	if v.Kind() != reflect.Struct {
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return errInvalid
		}
		defer clear(raw)
		if bytes.Equal(raw, []byte("null")) {
			if v.Kind() != reflect.Pointer && v.Kind() != reflect.Map && v.Kind() != reflect.Slice {
				return errInvalid
			}
			v.SetZero()
			return nil
		}
		if v.Kind() == reflect.Pointer {
			v.Set(reflect.New(v.Type().Elem()))
			return Decode(raw, v.Interface())
		}
		return json.Unmarshal(raw, v.Addr().Interface())
	}
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return errInvalid
	}
	fields := make(map[string]int, v.NumField())
	for i := 0; i < v.NumField(); i++ {
		key, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if key == "" {
			key = v.Type().Field(i).Name
		}
		fields[key] = i
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return errInvalid
		}
		name, ok := key.(string)
		idx, found := fields[name]
		if !ok || !found {
			return errInvalid
		}
		delete(fields, name)
		if err := read(d, v.Field(idx)); err != nil {
			return errInvalid
		}
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') || len(fields) != 0 {
		return errInvalid
	}
	return nil
}
