//go:build !unix && !windows

package setupfs

import (
	"errors"
	"os"
)

func OpenEntry(*os.File, string, bool) (*os.File, error) {
	return nil, errors.New("the platform does not support confined file inspection")
}

func openFileNoFollow(string) (*os.File, error) {
	return nil, errors.New("the platform does not support confined file inspection")
}
