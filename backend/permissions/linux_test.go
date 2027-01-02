package permissions

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInputSetup(t *testing.T) {
	t.Parallel()
	guide, args := inputSetup(false, "jo")
	require.Contains(t, guide.Steps[0], "every program")
	require.Contains(t, guide.Steps[2], "Log out")
	require.Equal(t, "sudo usermod -aG input jo", guide.Command)
	require.Equal(t, []string{"usermod", "-aG", "input", "jo"}, args)
	boot, _ := inputSetup(true, "jo")
	require.Contains(t, boot.Steps[2], "Restart the computer")
	for _, invalid := range []string{"", "-admin", "x\ny", "x\r", "\x00"} {
		unavailable, empty := inputSetup(true, invalid)
		require.NotEmpty(t, unavailable.Steps)
		require.Empty(t, unavailable.Command)
		require.Empty(t, empty)
	}
}
