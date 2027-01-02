package automationfile

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/internal/launchspec"
)

// SortFaults brings the faults of a spec into the order of a written file. A save adds the faults that only the machine
// knows to the ones of Check, and the form shows the first one of all.
func SortFaults(faults []Fault) {
	slices.SortStableFunc(faults, func(a, b Fault) int { return slices.Compare(placeOf(a.Field), placeOf(b.Field)) })
}

// The keys of a file in their order, by the type that holds them. An event is an element of "events".
var (
	documentKeys = keysOf(reflect.TypeFor[document]())
	terminalKeys = keysOf(reflect.TypeFor[Terminal]())
	agentKeys    = keysOf(reflect.TypeFor[launchspec.Spec]())
	eventKeys    = keysOf(reflect.TypeFor[event]())
)

// keysOf returns the keys that the tags of a struct give, in the order of its fields, which is the one of a written file.
func keysOf(t reflect.Type) []string {
	var keys []string
	for _, f := range reflect.VisibleFields(t) {
		if key := keyOf(f); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// keyOf returns the key that the tag of a field gives, or "" for a field that no file has.
func keyOf(field reflect.StructField) string {
	key, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
	if key == "-" {
		return ""
	}
	return key
}

var eventPlace = regexp.MustCompile(`^events\[([0-9]+)\]$`)

// placeOf returns the place of a field, such as [3, 1, 5] for "events[1].shell". A field that no file has comes first.
func placeOf(field string) []int {
	first, rest, _ := strings.Cut(field, ".")
	place := []int{slices.Index(documentKeys, first)}
	keys := agentKeys
	if first == "terminal" {
		keys = terminalKeys
	}
	if match := eventPlace.FindStringSubmatch(first); match != nil {
		number, _ := strconv.Atoi(match[1])
		place, keys = []int{slices.Index(documentKeys, "events"), number}, eventKeys
	}
	if rest != "" {
		place = append(place, slices.Index(keys, rest))
	}
	return place
}
