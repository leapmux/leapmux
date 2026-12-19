package transfer

import (
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/atomicfile"
)

// An open Windows root holds the directory against rename and deletion.
func publishNew(parent *os.Root, from, to string) error {
	return atomicfile.RenameNoReplace(filepath.Join(parent.Name(), from), filepath.Join(parent.Name(), to))
}
