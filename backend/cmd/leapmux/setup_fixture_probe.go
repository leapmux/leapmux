//go:build setup_e2e

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/leapmux/leapmux/developertools"
)

// Only the acceptance build has this early, read-only entry point. The launcher
// checks all roots before starting a Worker or sending an installation request.
func init() {
	if len(os.Args) != 2 || os.Args[1] != "__setup-fixture-roots" {
		return
	}
	roots, err := developertools.FixtureRoots(context.Background())
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(roots)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
