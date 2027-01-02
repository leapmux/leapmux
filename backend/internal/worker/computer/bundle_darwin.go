package computer

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/macbundle"
)

// Screen Recording uses the identity of the outermost app. Run the packaged
// companion from this Worker's data directory so that each Worker runs its own version.
func StageMacOSCompanion(dataDir, binary string) (string, error) {
	source, target := macOSCompanionPaths(dataDir, binary)
	if source == "" {
		return binary, nil
	}
	if dataDir == "" {
		return "", errors.New("LeapMux Computer Use needs a Worker data directory")
	}
	dest := filepath.Join(dataDir, MacOSCompanionBundleName)
	if err := macbundle.Publish(source, dest); err != nil {
		return "", fmt.Errorf("copy LeapMux Computer Use to %s: %w", dest, err)
	}
	return target, nil
}
