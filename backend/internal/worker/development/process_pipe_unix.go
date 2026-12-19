//go:build !windows

package development

import (
	"errors"
	"syscall"
)

func processInputPipeClosed(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}
