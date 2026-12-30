package control

import (
	"context"
	"path/filepath"
	"sort"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/tofupins"
)

// PinEntry mirrors tofupins.Entry — re-declared as a package-public
// alias so existing callers (`leapmux worker pins …` output)
// don't take a direct dependency on the util package.
type PinEntry = tofupins.Entry

// PinStore is the CLI's TOFU keystore. Pins live under
// <StateDir>/<hub-host>/pins.json with mode 0644 (pins aren't
// secrets — losing them only forces a TOFU re-pin on the next call).
type PinStore struct {
	inner *tofupins.Store
}

// NewPinStore opens (or initializes) the pin file for hubURL.
func NewPinStore(hubURL string) (*PinStore, error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	host, err := HubHost(hubURL)
	if err != nil {
		return nil, err
	}
	inner, err := tofupins.Open(tofupins.Options{
		Path:             filepath.Join(dir, host, "pins.json"),
		DirMode:          0o755,
		FileMode:         0o644,
		MismatchHintTmpl: "a Worker keeps its keys while it stays registered. Compare the presented fingerprint with the one the Worker logs at startup before clearing the pin with `leapmux worker pins remove %s`",
	})
	if err != nil {
		return nil, err
	}
	return &PinStore{inner: inner}, nil
}

// Resolve implements tunnel.KeyPinStore.
func (s *PinStore) Resolve(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (func(context.Context) error, error) {
	return s.inner.Resolve(ctx, workerID, keys)
}

func (s *PinStore) RequireMatchingPin(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) error {
	return s.inner.RequireMatchingPin(ctx, workerID, keys)
}

func (c *HubClient) RequireMatchingWebhookPin(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) error {
	pins, err := c.pinStore()
	if err != nil {
		return err
	}
	return pins.RequireMatchingPin(ctx, workerID, keys)
}

// Remove clears a pin so the next OpenChannel records a new TOFU pin.
// Idempotent.
func (s *PinStore) Remove(ctx context.Context, workerID string) error {
	return s.inner.Remove(ctx, workerID)
}

// RemovalCandidates returns structurally readable ids for the explicit repair
// command. List remains strict and exposes no semantically invalid pin.
func (s *PinStore) RemovalCandidates(ctx context.Context) ([]string, error) {
	return s.inner.RemovalCandidates(ctx)
}

// PinListEntry is one row of the sorted List result.
type PinListEntry struct {
	WorkerID string
	Entry    PinEntry
}

// List returns a snapshot of pins, sorted by worker_id for stable
// JSON output.
func (s *PinStore) List(ctx context.Context) ([]PinListEntry, error) {
	snap, err := s.inner.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(snap))
	for id := range snap {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]PinListEntry, len(ids))
	for i, id := range ids {
		out[i] = PinListEntry{WorkerID: id, Entry: snap[id]}
	}
	return out, nil
}
