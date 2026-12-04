package developertools

import (
	"os"

	"github.com/leapmux/leapmux/internal/setupfs"
)

// systemSourceTrusted checks the source and every directory that could replace
// it. Each access check reads from a handle opened without following links.
func systemSourceTrusted(path string) bool {
	parent, err := inspectParentChecked(path, nil, func(file *os.File) error {
		if !trustedSystemHandle(file) {
			return ErrReviewChanged
		}
		return nil
	})
	if err != nil {
		return false
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return false
	}
	file, err := setupfs.OpenEntry(parent.dir, parent.remaining[0], true)
	if err != nil {
		file, err = setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
		if err != nil {
			return false
		}
	}
	defer func() { _ = file.Close() }()
	return trustedSystemHandle(file)
}

func trustedSystemHandle(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && (info.IsDir() || info.Mode().IsRegular()) && systemObjectTrusted(file, info)
}
