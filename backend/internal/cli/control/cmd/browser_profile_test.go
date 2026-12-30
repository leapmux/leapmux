package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestBrowserProfileSelectsExactIDBeforeName(t *testing.T) {
	t.Parallel()
	work := &v1.BrowserProfile{Id: "profile-work", Name: "Work"}
	profiles := []*v1.BrowserProfile{work, {Id: "profile-other", Name: "profile-work"}}
	for _, ref := range []string{"profile-work", "Work"} {
		profile, err := selectBrowserProfile(profiles, ref)
		require.NoError(t, err)
		require.Same(t, work, profile)
	}
	for _, ref := range []string{"", "profile-", "missing"} {
		_, err := selectBrowserProfile(profiles, ref)
		require.Error(t, err)
	}
}
