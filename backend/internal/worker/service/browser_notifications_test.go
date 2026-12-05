package service

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// recordedNotifications are the notifications that the service kept for
// user-1, oldest first.
func recordedNotifications(svc *Service) []*leapmuxv1.UserNotification {
	svc.notifications.mu.Lock()
	defer svc.notifications.mu.Unlock()
	return slices.Clone(svc.notifications.byOwner["user-1"])
}

// setupNotifyingBrowserTab registers b-1, owned by agent-tab, and its
// session, and seeds the rows of agent-tab and term-tab.
func setupNotifyingBrowserTab(t *testing.T) *Service {
	t.Helper()
	svc, d, _ := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")
	seedAgent(t, svc, "agent-tab")
	seedTerminal(t, svc, "term-tab")
	// The tab's session registers on its first use.
	callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-1"))
	return svc
}

func requireBrowserTabDestination(t *testing.T, notice *leapmuxv1.UserNotification, tabID string) {
	t.Helper()
	assert.Equal(t, tabID, notice.GetDestination().GetTab().GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_BROWSER, notice.GetDestination().GetTab().GetTabType())
}

func TestBrowserApprovalRequestedNotifiesTheUser(t *testing.T) {
	t.Parallel()
	svc := setupNotifyingBrowserTab(t)

	svc.BrowserApprovalRequested(t.Context(), "b-1", &leapmuxv1.BrowserApproval{
		ApprovalId: "approval-1",
		Kind:       leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE,
		AgentId:    "agent-tab",
		Origin:     "https://github.com",
		Summary:    `click button "Create pull request"`,
	})
	notices := recordedNotifications(svc)
	require.Len(t, notices, 1)
	notice := notices[0]
	assert.NotEmpty(t, notice.GetId())
	assert.Equal(t, "Claude Code waits for your approval in a browser tab", notice.GetTitle())
	assert.Equal(t, `click button "Create pull request" on https://github.com`, notice.GetBody())
	assert.Equal(t, "agent-tab", notice.GetSourceTabId())
	requireBrowserTabDestination(t, notice, "b-1")

	// A terminal is named as one, and a source that no row describes as an
	// agent. An approval with no origin states its summary alone.
	svc.BrowserApprovalRequested(t.Context(), "b-1", &leapmuxv1.BrowserApproval{ApprovalId: "approval-2", AgentId: "term-tab", Origin: "http://192.168.1.20", Summary: `eval "1"`})
	svc.BrowserApprovalRequested(t.Context(), "b-1", &leapmuxv1.BrowserApproval{ApprovalId: "approval-3", AgentId: "gone-tab", Summary: "snapshot"})
	svc.BrowserApprovalRequested(t.Context(), "b-1", &leapmuxv1.BrowserApproval{ApprovalId: "approval-4", Summary: "snapshot"})
	notices = recordedNotifications(svc)
	require.Len(t, notices, 4)
	assert.Equal(t, "A terminal waits for your approval in a browser tab", notices[1].GetTitle())
	assert.Equal(t, `eval "1" on http://192.168.1.20`, notices[1].GetBody())
	assert.Equal(t, "An agent waits for your approval in a browser tab", notices[2].GetTitle())
	assert.Equal(t, "snapshot", notices[2].GetBody())
	assert.Equal(t, "An agent waits for your approval in a browser tab", notices[3].GetTitle(), "a source with no tab is an agent")
	assert.NotEqual(t, notices[1].GetId(), notices[2].GetId(), "each notification has its own id")
}

func TestBrowserHandoffRequestedNotifiesTheUser(t *testing.T) {
	t.Parallel()
	svc := setupNotifyingBrowserTab(t)

	svc.BrowserHandoffRequested(t.Context(), "b-1", "handoff-1", &leapmuxv1.BrowserHandoff{Message: "Sign in to the staging dashboard, then hand back.", AgentId: "agent-tab"})
	notices := recordedNotifications(svc)
	require.Len(t, notices, 1)
	assert.Equal(t, "Claude Code asks you to take over a browser tab", notices[0].GetTitle())
	assert.Equal(t, "Sign in to the staging dashboard, then hand back.", notices[0].GetBody())
	assert.Equal(t, "agent-tab", notices[0].GetSourceTabId())
	requireBrowserTabDestination(t, notices[0], "b-1")
}

func TestBrowserHandOffsHaveIndependentNotifications(t *testing.T) {
	t.Parallel()
	svc := setupNotifyingBrowserTab(t)
	svc.BrowserHandoffRequested(t.Context(), "b-1", "handoff-1", &leapmuxv1.BrowserHandoff{Message: "Confirm the first operation", AgentId: "agent-tab"})
	svc.BrowserHandoffRequested(t.Context(), "b-1", "handoff-2", &leapmuxv1.BrowserHandoff{Message: "Confirm the second operation", AgentId: "agent-tab"})
	notices := recordedNotifications(svc)
	require.Len(t, notices, 2)
	assert.NotEqual(t, notices[0].GetId(), notices[1].GetId(), "the earlier notification can still be awaiting cleanup")
	svc.BrowserHandoffEnded(userid.MustNew("user-1"), "b-1", "handoff-1")
	notices = recordedNotifications(svc)
	require.Len(t, notices, 1)
	assert.Equal(t, browserHandoffNotificationID("b-1", "handoff-2"), notices[0].GetId())
}

func TestBrowserNotificationsOfATabWithNoSessionNotifyNobody(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	svc.BrowserApprovalRequested(t.Context(), "b-unregistered", &leapmuxv1.BrowserApproval{AgentId: "agent-tab", Summary: "click"})
	svc.BrowserHandoffRequested(t.Context(), "b-unregistered", "handoff-1", &leapmuxv1.BrowserHandoff{AgentId: "agent-tab", Message: "Sign in"})
	assert.Empty(t, recordedNotifications(svc))

	svc.Browsers = nil
	svc.BrowserApprovalRequested(t.Context(), "b-unregistered", &leapmuxv1.BrowserApproval{AgentId: "agent-tab", Summary: "click"})
	assert.Empty(t, recordedNotifications(svc), "a Worker with no browser manager notifies nobody")
}

func TestBrowserApprovalEndedClearsItsNotification(t *testing.T) {
	t.Parallel()
	svc := setupNotifyingBrowserTab(t)
	approval := func(id string) *leapmuxv1.BrowserApproval {
		return &leapmuxv1.BrowserApproval{
			ApprovalId: id,
			Kind:       leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE,
			AgentId:    "agent-tab",
			Origin:     "https://github.com",
			Summary:    `click button "Merge"`,
		}
	}
	svc.BrowserApprovalRequested(t.Context(), "b-1", approval("approval-1"))
	svc.BrowserApprovalRequested(t.Context(), "b-1", approval("approval-2"))
	require.Len(t, recordedNotifications(svc), 2)

	svc.BrowserApprovalEnded(userid.MustNew("user-1"), "b-1", "approval-1")
	notices := recordedNotifications(svc)
	require.Len(t, notices, 1, "only the ended approval's notification goes")
	assert.Equal(t, browserApprovalNotificationID("b-1", "approval-2"), notices[0].GetId())

	// An approval of another tab with the same id is another notification.
	svc.BrowserApprovalEnded(userid.MustNew("user-1"), "b-2", "approval-2")
	assert.Len(t, recordedNotifications(svc), 1)
	// An end that comes twice clears nothing more.
	svc.BrowserApprovalEnded(userid.MustNew("user-1"), "b-1", "approval-1")
	assert.Len(t, recordedNotifications(svc), 1)
}

// BrowserHandoffEnded clears the notification for the matching tab and hand-off.
func TestBrowserHandoffEndedClearsItsNotification(t *testing.T) {
	t.Parallel()
	svc := setupNotifyingBrowserTab(t)
	svc.BrowserHandoffRequested(t.Context(), "b-1", "handoff-1", &leapmuxv1.BrowserHandoff{Message: "Sign in", AgentId: "agent-tab"})
	notices := recordedNotifications(svc)
	require.Len(t, notices, 1)
	assert.Equal(t, browserHandoffNotificationID("b-1", "handoff-1"), notices[0].GetId())

	// Another tab's end clears nothing.
	svc.BrowserHandoffEnded(userid.MustNew("user-1"), "b-2", "handoff-1")
	assert.Len(t, recordedNotifications(svc), 1)
	svc.BrowserHandoffEnded(userid.MustNew("user-1"), "b-1", "handoff-1")
	assert.Empty(t, recordedNotifications(svc))
	// An end that comes twice clears nothing more.
	svc.BrowserHandoffEnded(userid.MustNew("user-1"), "b-1", "handoff-1")
	assert.Empty(t, recordedNotifications(svc))
}
