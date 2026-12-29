package service

import (
	"errors"
	"io/fs"
)

var errCheckoutBoundary = errors.New("the Worker cannot verify the filesystem boundary")

// A mount coordinate can only rule out a removal or serialize two operations.
// Only a verified native path can identify a checkout for an action.
type checkoutMounts struct {
	checkTree      func(string) error
	checkDirectory func(string, fs.DirEntry) error
	coordinate     func(string) (string, string, error)
}

func (m checkoutMounts) mayContainAlias(top, path string) (bool, error) {
	if m.coordinate == nil {
		return false, nil
	}
	point, root, err := m.coordinate(top)
	if err != nil {
		return false, err
	}
	other, candidate, err := m.coordinate(path)
	if err != nil {
		return false, err
	}
	return point != other && nativePathContains(root, candidate), nil
}
