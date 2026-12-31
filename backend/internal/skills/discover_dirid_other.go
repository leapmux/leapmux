//go:build !unix

package skills

import (
	"io/fs"
	"os"
)

type visitedDirs struct {
	seen []fs.FileInfo
}

func newVisitedDirs() *visitedDirs {
	return &visitedDirs{}
}

func (v *visitedDirs) mark(info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	for _, prev := range v.seen {
		if os.SameFile(prev, info) {
			return false
		}
	}
	v.seen = append(v.seen, info)
	return true
}
