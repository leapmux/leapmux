package cmd

import (
	"bytes"
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// The machine of a Computer tab can be off for a long time. The Hub closes the tab, and
// the Worker ends the session when it connects again.
func TestAComputerTabClosesWhileItsWorkerIsOffline(t *testing.T) {
	computerTabID, parentID := fullTestID("offline-computer"), fullTestID("offline-parent")
	for name, args := range map[string][]string{
		"computer close":         {"computer", "close", "--tab", computerTabID},
		"computer close --force": {"computer", "close", "--tab", computerTabID, "--force"},
		"tab close":              {"tab", "close", computerTabID},
		"the close of a parent":  {"tab", "close", parentID, "--worktree", "keep", "--allow-busy"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			f.publish(t, parentID, workerID, "", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			f.publish(t, computerTabID, workerID, parentID, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
			hub, _ := f.engineHub(t, workerID)
			hub.refuseChannelOpen = connect.NewError(connect.CodeUnavailable, "worker is offline")
			harness := startHubChannelHarness(t, hub, newFakeComputerWorker())

			out := runControl(t, append(args, "--hub", harness.url)...)

			require.Equal(t, cli.ExitOK, out.Code, out.Stdout+out.Stderr)
			assert.Contains(t, out.Stdout, `"worker_teardown":"pending"`)
			for _, tab := range f.snapshot(t).GetTabs() {
				assert.NotEqual(t, computerTabID, tab.GetTab().GetTabId())
			}
		})
	}
}

// The end of `leapmux shell` closes the tabs that the shell opened. It must not end what
// somebody does in a Computer tab. A Browser tab closes also while the user controls it,
// because the user can open it again.
func TestShellCloseAsksOnlyAboutAComputerTab(t *testing.T) {
	shell, childTabID := fullTestID("shell-of-a-tab"), fullTestID("child-of-the-shell")
	refuseBrowser := func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, userControlsBrowserMessage)
	}
	refuseComputer := func([]byte) (proto.Message, error) {
		return &leapmuxv1.CheckComputerCloseResponse{ActiveTabIds: []string{childTabID}, RefusalReason: "active control"}, nil
	}
	const browser, computer = leapmuxv1.TabType_TAB_TYPE_BROWSER, leapmuxv1.TabType_TAB_TYPE_COMPUTER
	for name, tc := range map[string]struct {
		child leapmuxv1.TabType
		// used lets the Worker refuse the close of the child.
		used, closes bool
	}{
		"somebody uses the desktop":     {computer, true, false},
		"nobody uses the desktop":       {computer, false, true},
		"the user controls the browser": {browser, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			f.publish(t, shell, workerID, "", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			f.publish(t, childTabID, workerID, shell, tc.child)
			hub, submitted := f.engineHub(t, workerID)
			worker := newFakeComputerWorker()
			if tc.used {
				worker.setAnswer(leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, refuseBrowser)
				worker.setAnswer(leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, refuseComputer)
			}
			startSpawnIPC(t, hub, worker, func(r *controlipc.Router) { r.WorkerID = workerID })
			peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
			require.NoError(t, err)

			var errOut bytes.Buffer
			closed := false
			closeShellTabBestEffort(peer, f.workspaceID, shell, func(_ context.Context, method string, _, _ proto.Message) error {
				closed = closed || method == leapmuxv1connect.WorkerTabServiceCloseTabProcedure
				return nil
			}, &errOut)

			assert.Equal(t, tc.closes, closed)
			if !tc.closes {
				assert.Empty(t, *submitted)
				assert.Contains(t, errOut.String(), "active control")
				return
			}
			assert.Len(t, *submitted, 1)
			assert.Empty(t, errOut.String())
		})
	}
}
