//go:build darwin

package computer

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

func TestPeerProcessIDReadsTheOtherEndOfTheSocket(t *testing.T) {
	t.Parallel()
	url := locallistentest.UniqueListenURL(t, "peer-pid")
	listener, err := locallisten.Listen(url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	dial, err := locallisten.Dialer(url)
	require.NoError(t, err)
	client, err := dial(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	accepted, err := listener.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = accepted.Close() })
	assert.Equal(t, os.Getpid(), peerProcessID(accepted))

	pipe, other := net.Pipe()
	t.Cleanup(func() { _, _ = pipe.Close(), other.Close() })
	assert.Zero(t, peerProcessID(pipe))
}

func TestWorkerMacOSTCCWarning(t *testing.T) {
	t.Parallel()
	check := func(granted bool) func() bool {
		return func() bool { return granted }
	}
	assert.False(t, workerMacOSTCCWarning(nil, nil))
	assert.False(t, workerMacOSTCCWarning(check(false), check(false)))
	assert.True(t, workerMacOSTCCWarning(check(true), check(false)))
	assert.True(t, workerMacOSTCCWarning(check(false), check(true)))
}

type attachedProc struct {
	*fakeSupervisedProc
	attached chan int
}

func (p *attachedProc) Attach(pid int) { p.attached <- pid }

func TestManagedProcessGetsTheProcessIDOfTheConnectedCompanion(t *testing.T) {
	t.Parallel()
	for _, connectsDuringLaunch := range []bool{false, true} {
		name := "after the launch"
		if connectsDuringLaunch {
			name = "during the launch"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := locallistentest.UniqueListenURL(t, "attach-pid")
			proc := &attachedProc{fakeSupervisedProc: newFakeSupervisedProc(), attached: make(chan int, 4)}
			var m *Manager
			launched := make(chan struct{})
			m, err := startManager(ManagerConfig{
				SocketURL: url,
				CompanionLauncher: func(context.Context, CompanionLaunchSpec) (CompanionProcess, error) {
					defer close(launched)
					if connectsDuringLaunch {
						connectFakeCompanion(t, m, url)
					}
					return proc, nil
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { shutDown(m) })
			err = setLocalPolicy(t, m, policyControl)
			require.NoError(t, err)
			await(t, launched)
			if !connectsDuringLaunch {
				require.Eventually(t, func() bool {
					m.mu.Lock()
					defer m.mu.Unlock()
					return m.managedProc != nil
				}, testWait, time.Millisecond)
				connectFakeCompanion(t, m, url)
			}
			assert.Equal(t, os.Getpid(), await(t, proc.attached))
		})
	}
}

// Serial because this test replaces the permission loader for the process.
func TestManagerFixturesNeverReadMacOSPermissions(t *testing.T) {
	original := workerPermissionChecks
	t.Cleanup(func() { workerPermissionChecks = original })
	workerPermissionChecks = func() (func() bool, func() bool) {
		t.Error("the Worker tried to read host permissions from a test")
		return nil, nil
	}
	m := newTestManager(t, ManagerConfig{})
	assert.False(t, m.Availability(t.Context()).GetWorkerHasMacosTccWarning())
	connectTestCompanion(t, m)
	assert.True(t, m.Availability(t.Context()).GetCompanionConnected())
}
