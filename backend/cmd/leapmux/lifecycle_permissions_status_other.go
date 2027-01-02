//go:build !darwin && !linux

package main

import (
	"context"

	"github.com/leapmux/leapmux/lifecycle"
)

func addServicePermissions(context.Context, *lifecycle.Status, *lifecycleConfiguration, modeDependencies) {
}
