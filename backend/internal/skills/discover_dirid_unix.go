//go:build unix

package skills

import (
	"io/fs"
	"syscall"
)

type dirIdentity struct {
	dev uint64
	ino uint64
}

type visitedDirs struct {
	seen map[dirIdentity]struct{}
}

func newVisitedDirs() *visitedDirs {
	return &visitedDirs{seen: make(map[dirIdentity]struct{})}
}

func (v *visitedDirs) mark(info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	key := dirIdentity{dev: uint64(st.Dev), ino: uint64(st.Ino)}
	if _, exists := v.seen[key]; exists {
		return false
	}
	v.seen[key] = struct{}{}
	return true
}
