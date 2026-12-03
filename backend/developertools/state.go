package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func readAccountState(account Account) (*leapmuxv1.SetupAccountState, error) {
	if !checkAccount(account) {
		return nil, errors.New("developer tools setup could not establish the local account and installation")
	}
	root := account.stateRoot()
	state := &leapmuxv1.SetupAccountState{Suggestions: leapmuxv1.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE}
	err := readPrivateRecord(filepath.Join(root, "state.pb"), state)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read developer tools settings: %w", err)
	}
	return state, nil
}
