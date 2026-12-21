package servicelaunch

import (
	"bufio"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/internal/strictjson"
)

func readNativeMessage(reader *bufio.Reader, target any) error {
	data, err := reader.ReadSlice('\n')
	defer clear(data)
	if err != nil || reader.Buffered() != 0 {
		return errors.New("invalid or extra native helper message")
	}
	return strictjson.Decode(data, target)
}

var (
	errStopTaskBeforeRemove    = errors.New("stop the scheduled task before removing its startup definition")
	errStopTaskBeforeChange    = errors.New("stop the scheduled task before changing its configuration")
	errStopServiceBeforeRemove = errors.New("stop the service before removing its startup definition")
	errStopServiceBeforeChange = errors.New("stop the service before changing its configuration")
)

func nativeFailureMessage(operation string, cause error) string {
	// Forward only known guidance. A wrapped error may include private input.
	for _, guidance := range []error{errStopTaskBeforeRemove, errStopServiceBeforeRemove, errStopTaskBeforeChange, errStopServiceBeforeChange} {
		if errors.Is(cause, guidance) {
			return guidance.Error()
		}
	}
	return fmt.Sprintf("Windows could not complete %s", operation)
}
