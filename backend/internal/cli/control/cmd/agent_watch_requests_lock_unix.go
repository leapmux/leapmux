//go:build !windows

package cmd

import (
	"path/filepath"

	"github.com/leapmux/leapmux/locallisten"
)

func requestWatcherLockDir(socketURL string) (string, error) {
	_, path, err := locallisten.Parse(socketURL)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Dir(path), nil
}
