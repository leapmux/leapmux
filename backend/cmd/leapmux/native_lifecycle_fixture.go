//go:build native_lifecycle_fixture

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

func waitForNativeLifecycleFixture(ctx context.Context, dir, operation string) error {
	if operation == "" {
		return nil
	}
	gate := filepath.Join(dir, "native-lifecycle-readiness")
	match, err := os.ReadFile(gate)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(match) != operation {
		return nil
	}
	observation := fmt.Appendf(nil, "%d", os.Getpid())
	if err := os.WriteFile(gate+".entered", observation, 0o600); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}
