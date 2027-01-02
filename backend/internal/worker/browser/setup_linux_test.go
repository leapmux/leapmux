package browser

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBrowserProfile(t *testing.T) {
	t.Parallel()
	defaults, err := profileFor("/home/jo/.cache/leapmux/browser/chrome")
	require.NoError(t, err)
	second, err := profileFor("/home/anne/.cache/leapmux/browser/chrome")
	require.NoError(t, err)
	require.Equal(t, defaults, second)
	require.Equal(t, "/etc/apparmor.d/leapmux-browser", defaults.Path)
	require.Contains(t, defaults.Policy, "@{HOME}/.cache/leapmux/browser/chrome/")
	require.Contains(t, defaults.Policy, "{linux64/chrome-linux64,linux-arm64/chrome-linux-arm64}/chrome")
	require.NotContains(t, defaults.Policy, "**")
	require.Contains(t, defaults.Policy, "userns,")
	for _, dir := range []string{"/srv/jo/.cache/leapmux/browser/chrome", "/disk/My cache/leapmux/browser/chrome", "/srv/.custom"} {
		custom, err := profileFor(dir)
		require.NoError(t, err)
		require.Contains(t, custom.Policy, dir+"/")
		require.NotContains(t, custom.Policy, "@{HOME}")
		require.NotEqual(t, defaults.Path, custom.Path)
		same, err := profileFor(dir)
		require.NoError(t, err)
		require.Equal(t, custom, same)
	}
	for _, dir := range []string{"", "/", "relative", "/home/*", "/home/../tmp", "/home/[ab]", "/tmp/test\nuserns,", "/tmp/{a,b}", "/tmp/\"no", "/tmp/\\a"} {
		_, err := profileFor(dir)
		require.Error(t, err, "%q", dir)
	}
}

func TestBrowserExecutableLayout(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"linux64", "linux-arm64"} {
		exe := "/dir/159.1.2.3-" + platform + "/chrome-" + platform + "/chrome"
		require.True(t, managedChromePath(exe))
		require.False(t, managedChromePath(exe+"-wrapper"))
	}
	for _, exe := range []string{"", "/opt/google/chrome/chrome", "/dir/1.2.3.4-linux64/chrome-linux-arm64/chrome", "/dir/z-linux64/chrome-linux64/chrome"} {
		require.False(t, managedChromePath(exe))
	}
}
