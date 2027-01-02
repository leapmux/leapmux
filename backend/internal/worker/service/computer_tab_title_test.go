package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/computer"
)

// computerTitle returns the title that a client reads for a tab.
func computerTitle(t *testing.T, td *testServiceDispatcher, tabID string) string {
	t.Helper()
	w := callComputer(td, computerDirectCaller(), leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: tabID})
	return decodeComputerResponse(t, w, &leapmuxv1.GetTabPayloadResponse{}).GetComputerDetails().GetTitle()
}

func requireComputerTitle(t *testing.T, td *testServiceDispatcher, tabID, title string) {
	t.Helper()
	require.Eventually(t, func() bool { return computerTitle(t, td, tabID) == title }, 5*time.Second, time.Millisecond, "want %q, have %q", title, computerTitle(t, td, tabID))
}

func openComputerTab(t *testing.T, td *testServiceDispatcher, tabID string, mode leapmuxv1.ComputerSessionMode) {
	t.Helper()
	require.Empty(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest(tabID, &leapmuxv1.ComputerTabPayload{
		Mode: mode, Place: "a place that a client made up",
	})).rejections())
}

func TestComputerTabTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ workerName, place, want string }{
		{"imac", "Display 1", "imac · Display 1"},
		{"imac", "", "imac · Computer"},
		{"", "Display 1", "Display 1"},
		{"", "", "Computer"},
	} {
		assert.Equal(t, tc.want, computerTabTitle(tc.workerName, tc.place))
	}
}

func TestTheTitleOfAPhysicalDesktopFollowsItsDisplay(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	svc.setDisplayName("imac")
	openComputerTab(t, td, "comp", physicalMode)
	assert.Equal(t, "imac · Computer", computerTitle(t, td, "comp"), "no display shows before the first session")
	events := recordPayloadEvents(t, svc)

	require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp", "windows")).rejections())
	requireComputerTitle(t, td, "comp", "imac · Fake Display")
	svc.computerDisplayShown(computer.ShownDisplay{TabID: "comp", UserID: userid.MustNew("user-1"), Label: "Display 2"})
	svc.computerDisplayShown(computer.ShownDisplay{TabID: "comp", UserID: userid.MustNew("user-1"), Label: "Display 2"})
	events.flush(t)
	var titles []string
	for _, event := range events.forTab("comp") {
		titles = append(titles, event.GetComputerDetails().GetTitle())
	}
	assert.Equal(t, []string{"imac · Fake Display", "imac · Display 2"}, titles, "each change is published once")

	require.NoError(t, svc.Computer.SuspendSession(t.Context(), "comp"))
	assert.Equal(t, "imac · Display 2", computerTitle(t, td, "comp"), "the title stays when the session ends")
}

func TestEachVirtualDesktopHasATitleOfItsOwn(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	svc.setDisplayName("imac")
	for _, tabID := range []string{"comp-1", "comp-2", "comp-3"} {
		openComputerTab(t, td, tabID, virtualMode)
	}
	openComputerTab(t, td, "comp-physical", physicalMode)
	assert.Equal(t, "imac · Virtual", computerTitle(t, td, "comp-1"))
	assert.Equal(t, "imac · Virtual 2", computerTitle(t, td, "comp-2"))
	assert.Equal(t, "imac · Virtual 3", computerTitle(t, td, "comp-3"))

	// A tab keeps its number, and a new one takes the lowest free number.
	_, err := svc.DB.ExecContext(t.Context(), "DELETE FROM worker_tab_payloads WHERE tab_id = 'comp-2'")
	require.NoError(t, err)
	openComputerTab(t, td, "comp-4", virtualMode)
	assert.Equal(t, "imac · Virtual 3", computerTitle(t, td, "comp-3"))
	assert.Equal(t, "imac · Virtual 2", computerTitle(t, td, "comp-4"))

	// A session of a virtual desktop says nothing about its display.
	require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-1", "windows")).rejections())
	require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-physical", "windows")).rejections())
	requireComputerTitle(t, td, "comp-physical", "imac · Fake Display")
	assert.Equal(t, "imac · Virtual", computerTitle(t, td, "comp-1"))
}

func TestANewNameOfTheWorkerChangesTheTitleOfEachComputerTab(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	openComputerTab(t, td, "comp-1", virtualMode)
	openComputerTab(t, td, "comp-2", physicalMode)
	events := recordPayloadEvents(t, svc)
	_, err := svc.RenameDisplayName(t.Context(), "studio")
	require.NoError(t, err)
	for tabID, title := range map[string]string{"comp-1": "studio · Virtual", "comp-2": "studio · Computer"} {
		require.Eventually(t, func() bool { return len(events.forTab(tabID)) == 1 }, 5*time.Second, time.Millisecond, tabID)
		assert.Equal(t, title, events.forTab(tabID)[0].GetComputerDetails().GetTitle())
		assert.Equal(t, title, computerTitle(t, td, tabID))
	}
}

func TestADisplayOfAClosedComputerTabChangesNothing(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTwoDesktops(t)
	events := recordPayloadEvents(t, svc)
	svc.computerDisplayShown(computer.ShownDisplay{TabID: "gone", UserID: userid.MustNew("user-1"), Label: "Display 1"})
	events.flush(t)
	assert.Empty(t, events.forTab("gone"))
}
