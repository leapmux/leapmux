package frontend

import (
	"net/http"

	"github.com/leapmux/leapmux/spautil"
)

// Handler returns an http.Handler that serves the embedded frontend assets.
// It supports pre-compressed .br and .gz variants and SPA fallback routing.
func Handler() http.Handler {
	publicFS, _ := embeddedPublicFS()
	return spautil.NewHandler(publicFS)
}
