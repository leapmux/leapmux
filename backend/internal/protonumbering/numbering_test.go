package protonumbering_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	// Imported for their registration in protoregistry.GlobalFiles.
	_ "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	_ "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	_ "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// payloadOneofStart is the number a payload oneof starts at when a header
// precedes it, as frame.proto, worker_private.proto, and worker.proto do on purpose.
const payloadOneofStart = 10

// TestProtoNumberingFollowsProjectRules checks every message and enum in
// the leapmux packages against the numbering rule of CONTRIBUTING.md.
//
//   - No `reserved` range or name.
//   - AgentProvider keeps its assigned numbers. Other enums start at 0 and have no gaps.
//   - Message fields run contiguously from 1, oneof fields included, or as a
//     contiguous header from 1 followed by ONE payload oneof that runs
//     contiguously from 10.
func TestProtoNumberingFollowsProjectRules(t *testing.T) {
	var checked int
	protoregistry.GlobalFiles.RangeFilesByPackage("leapmux.v1", func(file protoreflect.FileDescriptor) bool {
		checked += checkFile(t, file)
		return true
	})
	protoregistry.GlobalFiles.RangeFilesByPackage("leapmux.desktop.v1", func(file protoreflect.FileDescriptor) bool {
		checked += checkFile(t, file)
		return true
	})
	protoregistry.GlobalFiles.RangeFilesByPackage("leapmux.computer_ipc.v1", func(file protoreflect.FileDescriptor) bool {
		checked += checkFile(t, file)
		return true
	})
	require.Positive(t, checked, "the walk found no leapmux message or enum")
}

// checkFile checks each message and enum that file declares, nested ones
// included, and returns how many it checked.
func checkFile(t *testing.T, file protoreflect.FileDescriptor) int {
	t.Helper()
	checked := 0
	for i := range file.Enums().Len() {
		checkEnum(t, file.Enums().Get(i))
		checked++
	}
	for i := range file.Messages().Len() {
		checked += checkMessage(t, file.Messages().Get(i))
	}
	return checked
}

func checkMessage(t *testing.T, message protoreflect.MessageDescriptor) int {
	t.Helper()
	checked := 1
	name := string(message.FullName())
	assert.Zerof(t, message.ReservedRanges().Len(), "%s reserves a field number; renumber the later fields instead", name)
	assert.Zerof(t, message.ReservedNames().Len(), "%s reserves a field name; delete it instead", name)
	problem := messageNumberingProblem(message)
	assert.Emptyf(t, problem, "%s: %s", name, problem)
	for i := range message.Enums().Len() {
		checkEnum(t, message.Enums().Get(i))
		checked++
	}
	for i := range message.Messages().Len() {
		nested := message.Messages().Get(i)
		if nested.IsMapEntry() {
			continue
		}
		checked += checkMessage(t, nested)
	}
	return checked
}

func checkEnum(t *testing.T, enum protoreflect.EnumDescriptor) {
	t.Helper()
	name := string(enum.FullName())
	assert.Zerof(t, enum.ReservedRanges().Len(), "%s reserves a value number; renumber the later values instead", name)
	assert.Zerof(t, enum.ReservedNames().Len(), "%s reserves a value name; delete it instead", name)
	if enum.FullName() == "leapmux.v1.AgentProvider" {
		// The Worker stores these numbers. Changing a number can silently
		// assign an existing agent to a different provider.
		got := make(map[string]int32, enum.Values().Len())
		for i := range enum.Values().Len() {
			value := enum.Values().Get(i)
			got[string(value.Name())] = int32(value.Number())
		}
		assert.Equal(t, map[string]int32{
			"AGENT_PROVIDER_UNSPECIFIED":      0,
			"AGENT_PROVIDER_CLAUDE_CODE":      1,
			"AGENT_PROVIDER_CODEX":            2,
			"AGENT_PROVIDER_GITHUB_COPILOT":   4,
			"AGENT_PROVIDER_OPENCODE":         6,
			"AGENT_PROVIDER_PI":               8,
			"AGENT_PROVIDER_ZCODE":            10,
			"AGENT_PROVIDER_DEVIN":            13,
			"AGENT_PROVIDER_HERMES":           14,
			"AGENT_PROVIDER_OH_MY_PI":         15,
			"AGENT_PROVIDER_GROK_BUILD":       16,
			"AGENT_PROVIDER_QODER":            24,
			"AGENT_PROVIDER_COMMAND_CODE":     27,
			"AGENT_PROVIDER_DEEPSEEK_HARNESS": 28,
			"AGENT_PROVIDER_MUSE_CODE":        30,
			"AGENT_PROVIDER_ANTIGRAVITY_CLI":  31,
		}, got)
		return
	}
	numbers := make([]int, 0, enum.Values().Len())
	for i := range enum.Values().Len() {
		numbers = append(numbers, int(enum.Values().Get(i).Number()))
	}
	slices.Sort(numbers)
	assert.Truef(t, isRun(numbers, 0), "%s numbers its values %v; they must run from 0 with no hole", name, numbers)
}

// messageNumberingProblem returns why message breaks the field numbering rule,
// or "" when it follows it.
func messageNumberingProblem(message protoreflect.MessageDescriptor) string {
	fields := message.Fields()
	if fields.Len() == 0 {
		return ""
	}
	all := make([]int, 0, fields.Len())
	// The payload oneof is a real oneof that holds a field numbered 10 or
	// more. A proto3 `optional` field is a synthetic oneof of one field, so it
	// counts as a header field, not as a payload oneof.
	var payloadOneof protoreflect.OneofDescriptor
	payloadOneofs := 0
	for i := range fields.Len() {
		field := fields.Get(i)
		all = append(all, int(field.Number()))
		oneof := field.ContainingOneof()
		if field.Number() < payloadOneofStart || oneof == nil || oneof.IsSynthetic() || oneof == payloadOneof {
			continue
		}
		payloadOneof = oneof
		payloadOneofs++
	}
	// A run from 1 has no hole, whichever fields its oneofs hold. Only a
	// message that is not one needs the header-and-payload exemption.
	slices.Sort(all)
	if isRun(all, 1) {
		return ""
	}
	if payloadOneof == nil {
		return "fields " + numbersText(all) + " must run from 1 with no hole"
	}
	if payloadOneofs > 1 {
		return "two oneofs number fields from 10; one payload oneof may start there"
	}
	// Every member of the payload oneof is a payload field, a member below 10
	// included, so that the payload check refuses it. Every other field is a
	// header field.
	var header, payload []int
	for i := range fields.Len() {
		field := fields.Get(i)
		if field.ContainingOneof() == payloadOneof {
			payload = append(payload, int(field.Number()))
		} else {
			header = append(header, int(field.Number()))
		}
	}
	slices.Sort(header)
	slices.Sort(payload)
	if !isRun(payload, payloadOneofStart) {
		return "oneof " + string(payloadOneof.Name()) + " numbers " + numbersText(payload) + "; a payload oneof must run from 10 with no hole"
	}
	if len(header) == 0 {
		return "oneof " + string(payloadOneof.Name()) + " starts at 10 with no header; a payload oneof from 10 must follow header fields from 1"
	}
	if !isRun(header, 1) {
		return "header fields " + numbersText(header) + " must run from 1 with no hole"
	}
	// No header field can sit among the payload numbers here. The payload is a
	// run from 10, so it holds 10. A header that runs from 1 and reaches 10
	// would hold 10 too, and a message cannot number two fields alike. A
	// header field past 10 breaks the header run, which the check above
	// refuses.
	return ""
}

// isRun reports whether sorted numbers run start, start+1, ... with no hole.
func isRun(sorted []int, start int) bool {
	for i, number := range sorted {
		if number != start+i {
			return false
		}
	}
	return true
}

func numbersText(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = strconv.Itoa(number)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// TestMessageNumberingProblem checks the rule itself on probe messages, so a
// mistake in it cannot let the whole-registry walk pass every message.
func TestMessageNumberingProblem(t *testing.T) {
	cases := []struct {
		name   string
		plain  []int32
		oneofs [][]int32
		// optional lists proto3 `optional` fields. Each is a synthetic oneof
		// of one field, which the rule counts as a header field.
		optional []int32
		ok       bool
	}{
		{name: "fields from 1", plain: []int32{1, 2, 3}, ok: true},
		{name: "one oneof from 1", oneofs: [][]int32{{1, 2}}, ok: true},
		{name: "a header and a payload oneof from 10", plain: []int32{1, 2}, oneofs: [][]int32{{10, 11, 12}}, ok: true},
		// CONTRIBUTING.md exempts a payload oneof from 10 only after a header from 1.
		{name: "a payload oneof from 10 alone", oneofs: [][]int32{{10, 11}}},
		{name: "plain fields past 9 from 1", plain: []int32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}, ok: true},
		// A run from 1 has no hole, whichever fields a oneof holds.
		{name: "a oneof inside a run from 1", plain: []int32{1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 13}, oneofs: [][]int32{{10, 11}}, ok: true},
		{name: "two oneofs inside a run from 1", plain: []int32{1, 2, 3, 4, 5, 6, 7, 8, 9}, oneofs: [][]int32{{10, 11}, {12, 13}}, ok: true},
		{name: "a hole in the fields", plain: []int32{1, 3}},
		{name: "fields not from 1", plain: []int32{2, 3}},
		{name: "a hole in the header", plain: []int32{1, 3}, oneofs: [][]int32{{10}}},
		{name: "a hole in the payload oneof", plain: []int32{1}, oneofs: [][]int32{{10, 12}}},
		{name: "a payload oneof not from 10", plain: []int32{1}, oneofs: [][]int32{{11, 12}}},
		{name: "a plain field at 10 after a hole", plain: []int32{1, 2, 10}},
		{name: "two oneofs from 10", oneofs: [][]int32{{10}, {11}}},
		{name: "a field before 10 inside a payload oneof", plain: []int32{1}, oneofs: [][]int32{{9, 10, 11}}},
		// A payload oneof member below 10 is not a header field. WatchUserEvent
		// numbers one oneof from 1 to 11, so deleting its field 9 leaves a hole
		// that the header-and-payload exemption must not cover.
		{name: "a hole inside one oneof that reaches 10", oneofs: [][]int32{{1, 2, 3, 4, 5, 6, 7, 8, 10, 11}}},
		{name: "a payload oneof that starts below 10 after a header", plain: []int32{1, 2}, oneofs: [][]int32{{3, 4, 10, 11}}},
		// A oneof below 10 is part of the header, and only the oneof that
		// reaches 10 is the payload.
		{name: "a oneof in the header before a payload oneof", plain: []int32{1}, oneofs: [][]int32{{2, 3}, {10, 11}}, ok: true},
		// A synthetic oneof is not a second payload oneof: the optional field
		// at 10 runs on from the header, and the real oneof follows it.
		{name: "an optional field at 10 before a oneof", plain: []int32{1, 2, 3, 4, 5, 6, 7, 8, 9}, optional: []int32{10}, oneofs: [][]int32{{11, 12}}, ok: true},
		{name: "optional fields from 1", optional: []int32{1, 2}, ok: true},
		{name: "a hole before an optional field", plain: []int32{1}, optional: []int32{3}},
		{name: "an optional field past a payload oneof", plain: []int32{1}, oneofs: [][]int32{{10, 11}}, optional: []int32{13}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			message := probeMessage(t, fmt.Sprintf("Probe%d", i), tc.plain, tc.oneofs, tc.optional)
			problem := messageNumberingProblem(message)
			if tc.ok {
				assert.Empty(t, problem)
			} else {
				assert.NotEmpty(t, problem, "the rule must refuse this numbering")
			}
		})
	}
}

// probeMessage builds a message with plain string fields at plain, one oneof
// of string fields for each entry of oneofs, and a proto3 `optional` string
// field at each number of optional.
func probeMessage(t *testing.T, name string, plain []int32, oneofs [][]int32, optional []int32) protoreflect.MessageDescriptor {
	t.Helper()
	message := &descriptorpb.DescriptorProto{Name: new(name)}
	addField := func(number int32, oneof *int32, proto3Optional bool) {
		field := &descriptorpb.FieldDescriptorProto{
			Name:       new("f" + strconv.Itoa(int(number))),
			Number:     new(number),
			Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			OneofIndex: oneof,
		}
		if proto3Optional {
			field.Proto3Optional = new(true)
		}
		message.Field = append(message.Field, field)
	}
	for _, number := range plain {
		addField(number, nil, false)
	}
	for i, numbers := range oneofs {
		message.OneofDecl = append(message.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: new("o" + strconv.Itoa(i))})
		for _, number := range numbers {
			addField(number, new(int32(i)), false)
		}
	}
	// protodesc requires every synthetic oneof to follow the real ones.
	for _, number := range optional {
		index := int32(len(message.OneofDecl))
		message.OneofDecl = append(message.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: new("_f" + strconv.Itoa(int(number)))})
		addField(number, new(index), true)
	}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:        new(strings.ToLower(name) + ".proto"),
		Package:     new("protonumbering.probe"),
		Syntax:      new("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{message},
	}, nil)
	require.NoError(t, err)
	return file.Messages().Get(0)
}
