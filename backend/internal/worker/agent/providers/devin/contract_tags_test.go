package devin

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
)

// A JSON tag cannot use a generated constant. Pin the tag of each supplement field to its contract.
func TestDevinSupplementTagsMatchTheContract(t *testing.T) {
	t.Parallel()
	for _, group := range []struct {
		typeOf reflect.Type
		fields map[string]string
	}{
		{reflect.TypeFor[devinOutputFilePath](), map[string]string{
			"SessionID": contracts.DevinOutputFilePathFieldSessionID, "ToolCallID": contracts.DevinOutputFilePathFieldToolCallID, "Path": contracts.DevinOutputFilePathFieldPath,
		}},
		{reflect.TypeFor[devinStoredResult](), map[string]string{
			"Content": contracts.DevinStoredResultFieldContent, "Images": contracts.DevinStoredResultFieldImages,
		}},
		{reflect.TypeFor[devinStoredImage](), map[string]string{
			"Data": contracts.DevinStoredImageFieldData, "MimeType": contracts.DevinStoredImageFieldMimeType,
		}},
		{reflect.TypeFor[devinTerminalExit](), map[string]string{
			"ExitCode": contracts.DevinTerminalExitFieldExitCode, "Signal": contracts.DevinTerminalExitFieldSignal,
		}},
	} {
		assert.Equal(t, len(group.fields), group.typeOf.NumField(), "%s: every field needs a contract", group.typeOf)
		for field, tag := range group.fields {
			member, exists := group.typeOf.FieldByName(field)
			require.True(t, exists, field)
			native, _, _ := strings.Cut(member.Tag.Get("json"), ",")
			assert.Equal(t, tag, native, field)
		}
	}
}
