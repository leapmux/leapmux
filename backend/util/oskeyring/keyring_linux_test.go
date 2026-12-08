//go:build linux

package oskeyring

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// fakeSecretService answers SearchItems with fixed paths and records the
// attributes of each search.
type fakeSecretService struct {
	unlocked, locked []dbus.ObjectPath

	mu       sync.Mutex
	searched []map[string]string
}

// searches returns a copy of the attributes of each search so far.
func (f *fakeSecretService) searches() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.searched...)
}

func (f *fakeSecretService) SearchItems(attrs map[string]string) ([]dbus.ObjectPath, []dbus.ObjectPath, *dbus.Error) {
	f.mu.Lock()
	f.searched = append(f.searched, attrs)
	f.mu.Unlock()
	return f.unlocked, f.locked, nil
}

// startPrivateSessionBus starts a dbus-daemon that only this test uses, and
// returns its address once the daemon prints it.
func startPrivateSessionBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon is unavailable")
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "session.conf")
	require.NoError(t, os.WriteFile(config, []byte(fmt.Sprintf(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*"/>
    <allow receive_sender="*"/>
    <allow own="*"/>
  </policy>
</busconfig>
`, filepath.Join(dir, "bus"))), 0o600))

	cmd := exec.Command(daemon, "--config-file="+config, "--nofork", "--print-address=1")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err, "dbus-daemon printed no address")
	return strings.TrimSpace(line)
}

func TestSearchSecretServiceAt(t *testing.T) {
	t.Parallel()
	addr := startPrivateSessionBus(t)
	// A guard against a bus that never answers, not a timing assumption.
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	t.Cleanup(cancel)

	t.Run("returns the unlocked and the locked matches", func(t *testing.T) {
		fake := &fakeSecretService{
			unlocked: []dbus.ObjectPath{"/org/freedesktop/secrets/collection/login/1"},
			locked:   []dbus.ObjectPath{"/org/freedesktop/secrets/collection/backup/7"},
		}
		owner, err := dbus.Connect(addr, dbus.WithContext(ctx))
		require.NoError(t, err)
		t.Cleanup(func() { _ = owner.Close() })
		require.NoError(t, owner.Export(fake, "/org/freedesktop/secrets", "org.freedesktop.Secret.Service"))
		reply, err := owner.RequestName("org.freedesktop.secrets", dbus.NameFlagDoNotQueue)
		require.NoError(t, err)
		require.Equal(t, dbus.RequestNameReplyPrimaryOwner, reply)
		t.Cleanup(func() { _, _ = owner.ReleaseName("org.freedesktop.secrets") })

		attrs := map[string]string{"service": "zcode", "username": "user"}
		unlocked, locked, err := searchSecretServiceAt(ctx, addr, attrs)
		require.NoError(t, err)
		assert.Equal(t, []string{"/org/freedesktop/secrets/collection/login/1"}, unlocked)
		assert.Equal(t, []string{"/org/freedesktop/secrets/collection/backup/7"}, locked)

		assert.Equal(t, []map[string]string{attrs}, fake.searches())

		assert.Equal(t, AccessSilent, linuxProbeAccessWith(ctx, Key{Service: "zcode", Account: "user"}, func(ctx context.Context, attrs map[string]string) ([]string, []string, error) {
			return searchSecretServiceAt(ctx, addr, attrs)
		}))
	})

	t.Run("fails when no Secret Service owns the name", func(t *testing.T) {
		// Runs after the subtest above released the name. This bus has no
		// service directory, so D-Bus cannot activate a Secret Service.
		_, _, err := searchSecretServiceAt(ctx, addr, map[string]string{"service": "zcode"})
		require.Error(t, err)
		assert.Equal(t, AccessMayPrompt, linuxProbeAccessWith(ctx, Key{Service: "zcode", Account: "user"}, func(ctx context.Context, attrs map[string]string) ([]string, []string, error) {
			return searchSecretServiceAt(ctx, addr, attrs)
		}))
	})

	t.Run("fails when the bus address is unreachable", func(t *testing.T) {
		_, _, err := searchSecretServiceAt(ctx, "unix:path="+filepath.Join(t.TempDir(), "missing"), nil)
		require.Error(t, err)
	})
}
