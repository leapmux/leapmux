package solo

import (
	"io"

	"github.com/leapmux/leapmux/internal/logging"
)

// SetupLogging installs the process logger that Start installs again, and
// copies each record to mirror, beside standard error. Start keeps the copy, so
// the mirror also receives the records of the Hub and of the Worker. A nil
// mirror gives no copy.
//
// It serves a launcher whose standard error nobody reads, such as LeapMux
// Desktop when the user opens it from the Dock or from the Start menu.
func SetupLogging(mirror io.Writer) {
	logging.SetMirror(mirror)
	logging.Setup()
}
