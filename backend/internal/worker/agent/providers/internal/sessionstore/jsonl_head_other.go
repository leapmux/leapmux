//go:build !unix

package sessionstore

import "os"

func openJSONLHead(path string) (*os.File, error) {
	return os.Open(path)
}
