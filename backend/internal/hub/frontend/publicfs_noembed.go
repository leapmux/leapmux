//go:build no_embed_frontend

package frontend

import "io/fs"

type emptyPublicFS struct{}

func (emptyPublicFS) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func embeddedPublicFS() (fs.FS, error) {
	return emptyPublicFS{}, nil
}
