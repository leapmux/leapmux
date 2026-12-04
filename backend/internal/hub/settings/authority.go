package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/hub/store"
)

// The Hub assigns this internal key once. The public settings registry has
// no editable descriptor for it.
const hubAuthorityKey = "internal.worker_setup_authority"

// EnsureHubAuthority returns the authority shared by processes using this Hub
// database. A concurrent provisioner can win, so read back the stored value.
func EnsureHubAuthority(ctx context.Context, settings store.SettingsStore) (string, error) {
	row, err := settings.Get(ctx, hubAuthorityKey)
	if errors.Is(err, store.ErrNotFound) {
		value := strconv.Quote(uuid.NewString())
		if _, err := settings.InsertIfAbsent(ctx, store.UpsertSettingParams{Key: hubAuthorityKey, Value: &value}); err != nil {
			return "", fmt.Errorf("record Hub authority: %w", err)
		}
		row, err = settings.Get(ctx, hubAuthorityKey)
	}
	if err != nil {
		return "", fmt.Errorf("read Hub authority: %w", err)
	}
	if row.ValueDecryptErr != nil {
		return "", row.ValueDecryptErr
	}
	if row.Value == nil {
		return "", errors.New("the stored Hub authority is missing")
	}
	var authority string
	if err := json.Unmarshal([]byte(*row.Value), &authority); err != nil {
		return "", fmt.Errorf("parse Hub authority: %w", err)
	}
	id, err := uuid.Parse(authority)
	if err != nil || id == uuid.Nil || id.String() != authority {
		return "", errors.New("the stored Hub authority is invalid")
	}
	return authority, nil
}
