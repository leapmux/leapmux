package cmd

import (
	"encoding/json"
	"math"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/artifact"
)

func newArtifactReportSchemaCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "report-schema", Short: "Print the JSON Schema for artifact reports", QuietUnsupported: true,
		Examples: []cli.Example{{Command: "leapmux artifact report-schema"}},
		Run: func(inv *cli.Invocation) (any, error) {
			descriptor := (&leapmuxv1.ArtifactReport{}).ProtoReflect().Descriptor()
			encoder := json.NewEncoder(inv.Printer.Out)
			encoder.SetIndent("", "  ")
			return nil, encoder.Encode(artifactReportSchema(descriptor))
		},
	})
}

type reportSchemaObject map[string]any

type reportSchemaBuilder map[protoreflect.FullName]reportSchemaObject

func artifactReportSchema(descriptor protoreflect.MessageDescriptor) reportSchemaObject {
	definitions := reportSchemaBuilder{}
	root := definitions.message(descriptor)
	delete(definitions, descriptor.FullName())
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$defs"] = definitions
	root["title"] = "LeapMux artifact report"
	root["description"] = "Use lower camel case fields. LeapMux also validates cross-references, numeric values, and aggregate limits when it publishes a report."
	fields := root["properties"].(reportSchemaObject)
	fields["version"] = reportSchemaObject{"const": artifact.SchemaVersion}
	fields["title"] = reportSchemaObject{"type": "string", "minLength": 1, "maxLength": contracts.MaxArtifactTitleChars}
	fields["summary"] = reportSchemaObject{"type": "string", "maxLength": contracts.MaxArtifactSummaryChars}
	for _, key := range []string{"blocks", "tables", "filters", "sources"} {
		fields[key].(reportSchemaObject)["maxItems"] = contracts.MaxArtifactBlocks
	}
	fields["blocks"].(reportSchemaObject)["minItems"] = 1
	root["required"] = []string{"version", "title", "blocks"}
	return root
}

func (definitions reportSchemaBuilder) message(descriptor protoreflect.MessageDescriptor) reportSchemaObject {
	if schema, ok := definitions[descriptor.FullName()]; ok {
		return schema
	}
	properties := reportSchemaObject{}
	schema := reportSchemaObject{"type": "object", "properties": properties, "additionalProperties": false}
	definitions[descriptor.FullName()] = schema
	fields := descriptor.Fields()
	for index := 0; index < fields.Len(); index++ {
		field := fields.Get(index)
		value := definitions.value(field)
		if field.IsList() {
			value = reportSchemaObject{"type": "array", "items": value}
		}
		properties[field.JSONName()] = value
	}
	oneofs := descriptor.Oneofs()
	var constraints []reportSchemaObject
	for index := 0; index < oneofs.Len(); index++ {
		oneof := oneofs.Get(index)
		if oneof.IsSynthetic() {
			continue
		}
		choices := make([]reportSchemaObject, 0, oneof.Fields().Len())
		for alternative := 0; alternative < oneof.Fields().Len(); alternative++ {
			choices = append(choices, reportSchemaObject{"required": []string{oneof.Fields().Get(alternative).JSONName()}})
		}
		if oneof.FullName() == "leapmux.v1.ArtifactReportCell.value" {
			choices = append(choices, reportSchemaObject{"not": reportSchemaObject{"anyOf": choices}})
		}
		constraints = append(constraints, reportSchemaObject{"oneOf": choices})
	}
	if len(constraints) > 0 {
		schema["allOf"] = constraints
	}
	return schema
}

func (definitions reportSchemaBuilder) value(field protoreflect.FieldDescriptor) reportSchemaObject {
	switch field.Kind() {
	case protoreflect.MessageKind:
		definitions.message(field.Message())
		return reportSchemaObject{"$ref": "#/$defs/" + string(field.Message().FullName())}
	case protoreflect.StringKind:
		return reportSchemaObject{"type": "string"}
	case protoreflect.BytesKind:
		return reportSchemaObject{"type": "string", "contentEncoding": "base64"}
	case protoreflect.DoubleKind:
		return reportSchemaObject{"type": "number"}
	case protoreflect.Uint32Kind:
		return reportSchemaObject{"type": "integer", "minimum": 0, "maximum": math.MaxUint32}
	case protoreflect.BoolKind:
		return reportSchemaObject{"type": "boolean"}
	case protoreflect.EnumKind:
		enum := field.Enum().Values()
		alternatives := make([]any, 0, 2*enum.Len())
		for index := 0; index < enum.Len(); index++ {
			value := enum.Get(index)
			alternatives = append(alternatives, string(value.Name()), value.Number())
		}
		return reportSchemaObject{"enum": alternatives}
	default:
		panic("unsupported artifact report field kind " + field.Kind().String())
	}
}
