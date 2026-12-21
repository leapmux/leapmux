//go:build !unix

package sshworker

import "os"

// Only POSIX remote hosts can supply the file identity reported by stat.
func promotionIdentity(os.FileInfo) (string, error) { return "", ErrHostChanged }
