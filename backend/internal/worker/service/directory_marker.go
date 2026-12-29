package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

var errInvalidMarker = errors.New("invalid directory marker")

// Keep operations relative to the opened directory. Its path is the
// expected location for verification, never a substitute for its handle.
type markerDirectory struct {
	handle  *gitutil.DirectoryHandle
	parents []*markerDirectory
	path    string
	hooks   *markerHooks
}

type markerHooks struct {
	before func(operation, path string) error
	Move   func(from, to string) error
}

func (d *markerDirectory) before(operation, name string) error {
	if d.hooks == nil || d.hooks.before == nil {
		return nil
	}
	return d.hooks.before(operation, filepath.Join(d.path, name))
}

func markerComponent(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\x00") && (runtime.GOOS != "windows" || !strings.ContainsAny(name, "\\:"))
}

func openMarkerDirectory(path string) (*markerDirectory, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("invalid marker directory path")
	}
	file, err := openMarkerRoot(path)
	if err != nil {
		return nil, err
	}
	return checkedMarkerDirectory(file, path, nil)
}

func checkedMarkerDirectory(file *os.File, path string, hooks *markerHooks) (*markerDirectory, error) {
	handle, err := gitutil.TrackDirectory(file)
	if err != nil {
		return nil, err
	}
	d := &markerDirectory{handle: handle, path: path, hooks: hooks}
	if err := d.verify(); err != nil {
		d.close()
		return nil, err
	}
	return d, nil
}

func (d *markerDirectory) verify() error {
	current, err := d.handle.CurrentPath()
	if err != nil {
		return err
	}
	if current != d.path {
		return errors.New("the marker directory moved")
	}
	return nil
}

func (d *markerDirectory) close() {
	_ = d.handle.Close()
	for _, parent := range d.parents {
		parent.close()
	}
}

func (d *markerDirectory) openChild(name string) (*markerDirectory, error) {
	if !markerComponent(name) {
		return nil, errInvalidMarker
	}
	if err := d.before("open child", name); err != nil {
		return nil, err
	}
	f, err := d.openEntry(name, true)
	if err != nil {
		return nil, err
	}
	return checkedMarkerDirectory(f, filepath.Join(d.path, name), d.hooks)
}

func (d *markerDirectory) mkdir(name string) (*markerDirectory, error) {
	if !markerComponent(name) {
		return nil, errInvalidMarker
	}
	if err := d.before("mkdir", name); err != nil {
		return nil, err
	}
	if err := d.verify(); err != nil {
		return nil, err
	}
	return d.createChild(name)
}

func (d *markerDirectory) openMarker(name string) (*os.File, error) {
	if !markerComponent(name) {
		return nil, errInvalidMarker
	}
	if err := d.before("open marker", name); err != nil {
		return nil, err
	}
	file, err := d.openEntry(name, false)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		return nil, errInvalidMarker
	}
	return file, nil
}

func (d *markerDirectory) readEntryNames() ([]string, error) {
	return readDirectoryNames(d.handle.File())
}

func (d *markerDirectory) sync() error {
	if err := d.before("sync directory", ""); err != nil {
		return err
	}
	return syncMarkerDirectory(d.handle.File())
}

func (d *markerDirectory) removeEmptyChild(name string) error {
	if !markerComponent(name) {
		return errInvalidMarker
	}
	if err := d.before("remove directory", name); err != nil {
		return err
	}
	return d.unlinkDirectory(name)
}

func (d *markerDirectory) removeMarker(name, token string) error {
	if !markerComponent(name) || !id.IsGenerated(token) {
		return errInvalidMarker
	}
	if err := d.before("remove marker", name); err != nil {
		return err
	}
	return d.unlinkMarker(name, token)
}

func readDirectoryMarker(d *markerDirectory, name string) (string, error) {
	file, err := d.openMarker(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	token, err := readMarkerToken(file)
	if err != nil {
		return "", err
	}
	if err := d.verify(); err != nil {
		return "", err
	}
	return token, nil
}

func readMarkerToken(file *os.File) (string, error) {
	data, err := regularfile.ReadAll(file, id.GeneratedLength)
	if errors.Is(err, regularfile.ErrTooLarge) || err == nil && !id.IsGenerated(string(data)) {
		return "", errInvalidMarker
	}
	return string(data), err
}

type markerPublication uint8

const (
	stagedMarker markerPublication = iota
	singleWriterMarker
)

func createDirectoryMarker(d *markerDirectory, name, token string) error {
	return d.createMarker(name, token, stagedMarker)
}

func (d *markerDirectory) createMarker(name, token string, mode markerPublication) error {
	if !markerComponent(name) || !id.IsGenerated(token) {
		return errInvalidMarker
	}
	if err := d.before("create marker", name); err != nil {
		return err
	}
	if err := d.verify(); err != nil {
		return err
	}
	if err := d.publish(name, token, mode); err != nil {
		return fmt.Errorf("publish directory marker: %w", err)
	}
	if err := d.sync(); err != nil {
		return err
	}
	return d.verify()
}
