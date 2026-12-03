//go:build !darwin && !windows && !linux

package oskeyring

import "context"

func platformGet(ctx context.Context, key Key) ([]byte, bool, error) {
	return unsupportedGet(ctx, key)
}

func platformSet(ctx context.Context, key Key, secret []byte) error {
	return unsupportedSet(ctx, key, secret)
}

func platformDelete(ctx context.Context, key Key) error {
	return unsupportedDelete(ctx, key)
}

func platformProbeAccess(Key) AccessState {
	return AccessSilent
}

func platformCheckAvailability(ctx context.Context) Status {
	return unsupportedCheckAvailability(ctx)
}
