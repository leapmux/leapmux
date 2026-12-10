//go:build !no_embed_frontend

package frontend

import (
	"io/fs"

	genfrontend "github.com/leapmux/leapmux/internal/hub/generated/frontend"
)

func embeddedPublicFS() (fs.FS, error) {
	return fs.Sub(genfrontend.PublicFS, "public")
}
