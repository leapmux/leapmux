//go:build !unix

package ohmypi

import "os"

const askPictureReadFlags = os.O_RDONLY
