//go:build !unix

package gitutil

import "os"

// Git for Windows returns zero for st_dev. On other non-Unix platforms,
// continue the conservative marker search through the volume root.
func crossesGitDiscoveryFilesystem(os.FileInfo, string) (bool, error) {
	return false, nil
}
