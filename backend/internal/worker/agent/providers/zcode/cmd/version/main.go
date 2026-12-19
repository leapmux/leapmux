// Command version supplies the installed desktop version to the provider checks.
package main

import (
	"fmt"
	"os"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/zcode"
)

func main() {
	version, err := zcode.InstalledVersion()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(version)
}
