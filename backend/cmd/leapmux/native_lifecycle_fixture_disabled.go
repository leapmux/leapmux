//go:build !native_lifecycle_fixture

package main

import "context"

func waitForNativeLifecycleFixture(context.Context, string, string) error { return nil }
