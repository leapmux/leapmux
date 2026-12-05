package testutil

import (
	"errors"
	"os"
)

// StatByHandle records the object's identity before its path changes. On
// Windows, os.SameFile can reopen the path later when it receives os.Stat
// results. File.Stat obtains the volume and file reference from the open file.
func StatByHandle(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	return info, errors.Join(err, f.Close())
}
