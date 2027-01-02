package servicelaunch

import (
	"bufio"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNativeHelperMessage(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		line  string
		valid bool
	}{
		{"{\"commit\":true}\n", true},
		{"{\"commit\":false}\n", true},
		{"{\"commit\":false,\"commit\":true}\n", false},
		{"{\"COMMIT\":true}\n", false},
		{"{\"commit\":null}\n", false},
		{"{}\n", false},
		{"{\"commit\":true}\n{}\n", false},
		{"{\"commit\":true}", false},
		{"{\"commit\":true,\"install\":true}\n", false},
	} {
		var decision struct {
			Commit bool `json:"commit"`
		}
		err := readNativeMessage(bufio.NewReader(strings.NewReader(tt.line)), &decision)
		require.Equal(t, tt.valid, err == nil, tt.line)
	}
}

func TestNativeFailureMessage(t *testing.T) {
	t.Parallel()
	private := errors.New("private credential or account details")
	for _, cause := range []error{errStopTaskBeforeRemove, errStopServiceBeforeRemove, errStopTaskBeforeChange, errStopServiceBeforeChange, errRestartForPrivileges} {
		message := nativeFailureMessage("operation", errors.Join(cause, private))
		require.Contains(t, message, cause.Error())
		require.NotContains(t, message, private.Error())
	}
	require.Equal(t, "Windows could not complete install-service", nativeFailureMessage("install-service", private))
}
