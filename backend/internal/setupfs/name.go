package setupfs

import (
	"path/filepath"
	"strings"
)

func validName(name string) bool {
	return filepath.IsLocal(name) && name != "." && filepath.Base(name) == name && !strings.ContainsRune(name, 0)
}
