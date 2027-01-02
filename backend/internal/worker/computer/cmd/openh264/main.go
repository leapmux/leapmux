// Command openh264 installs the pinned Linux OpenH264 library for this processor into a
// directory, and prints the path of the library. The CI gives that path to the tests of the
// companion in LEAPMUX_OPENH264_PATH. The Worker installs the same library for a user who
// permits it.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/leapmux/leapmux/internal/worker/computer"
)

func main() {
	path, err := install(context.Background(), os.Args[1:], runtime.GOARCH)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(path)
}

func install(ctx context.Context, args []string, arch string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("usage: openh264 <directory>")
	}
	pin, ok := computer.LinuxOpenH264Pin(arch)
	if !ok {
		return "", fmt.Errorf("LeapMux pins no OpenH264 library for %s", arch)
	}
	return computer.InstallBinary(ctx, computer.InstallOptions{Dir: args[0], Pin: pin})
}
