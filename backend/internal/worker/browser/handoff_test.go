package browser

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func handoffRequest(message string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: message}}}
}

// handoffFixture is an agent's session that records each hand-off that it
// announces, with whether the agent's call was still live then.
type handoffFixture struct {
	*sessionFixture
	s         *Session
	announced chan announcedHandoff
}

type announcedHandoff struct {
	tabID   string
	id      string
	handoff *leapmuxv1.BrowserHandoff
	ctxErr  error
}

func newHandoffFixture(t *testing.T) *handoffFixture {
	t.Helper()
	announced := make(chan announcedHandoff, 4)
	f := &handoffFixture{announced: announced}
	f.sessionFixture = newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoff = func(ctx context.Context, tabID, handoffID string, handoff *leapmuxv1.BrowserHandoff) {
			announced <- announcedHandoff{tabID: tabID, id: handoffID, handoff: handoff, ctxErr: ctx.Err()}
		}
	})
	f.s = f.session("tab-handoff", "agent-tab")
	return f
}

func TestHandoffGivesControlToTheUser(t *testing.T) {
	t.Parallel()
	f := newHandoffFixture(t)
	agent := Actor{AgentTabID: "agent-tab"}
	req := handoffRequest("  Sign in to the staging dashboard, then hand back.  ")
	// The Worker sets the agent; a request cannot speak for another one.
	req.GetHandoff().AgentId = "someone-else"
	resp, err := f.s.Act(t.Context(), agent, req, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "tab-handoff", resp.GetTarget().GetTabId())

	state := f.s.State()
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, state.GetController())
	assert.Equal(t, "Sign in to the staging dashboard, then hand back.", state.GetHandoff().GetMessage())
	assert.Equal(t, "agent-tab", state.GetHandoff().GetAgentId())
	got := testutil.Receive(t, f.announced, "the hand-off to be announced")
	assert.Equal(t, "tab-handoff", got.tabID)
	assert.Equal(t, "agent-tab", got.handoff.GetAgentId())
	assert.Equal(t, "Sign in to the staging dashboard, then hand back.", got.handoff.GetMessage())
	require.NoError(t, got.ctxErr, "giving control away does not cancel the hand-off's own call")
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "a hand-off needs no open browser")

	// Agents wait while the user controls.
	_, err = f.s.Act(t.Context(), agent, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)
	_, err = f.s.Act(t.Context(), agent, handoffRequest("again"), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)

	// Taking control again keeps the request. Handing back clears it.
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.NotNil(t, f.s.State().GetHandoff())
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Nil(t, f.s.State().GetHandoff())
}

func TestHandoffRefusals(t *testing.T) {
	t.Parallel()
	f := newHandoffFixture(t)
	agent := Actor{AgentTabID: "agent-tab"}
	for _, message := range []string{"", " \n\t", strings.Repeat("x", maxHandoffMessageBytes+1), "bad \xff byte"} {
		_, err := f.s.Act(t.Context(), agent, handoffRequest(message), ActionOptions{})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "message %q", message)
	}
	_, err := f.s.Act(t.Context(), agent, handoffRequest(strings.Repeat("x", maxHandoffMessageBytes)), ActionOptions{})
	require.NoError(t, err, "a message of the limit is taken")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)

	_, err = f.s.Act(t.Context(), Actor{AgentTabID: "other-agent"}, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err, "another agent can hand off an explicitly targeted tab")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	_, err = f.s.Act(t.Context(), Actor{User: true}, handoffRequest("Sign in"), ActionOptions{})
	requireActionRefused(t, err, msgTakeControl)
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = f.s.Act(t.Context(), Actor{User: true}, handoffRequest("Sign in"), ActionOptions{})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr, "a user takes control; a user hands nothing off")
	assert.Nil(t, f.s.State().GetHandoff())
}

func TestPasswordRuleInGo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		node  string
		attrs []string
		want  bool
	}{
		{"INPUT", []string{"type", "password"}, true},
		{"INPUT", []string{"id", "pw", "TYPE", "PassWord"}, true},
		{"input", []string{"type", "password"}, true},
		{"INPUT", []string{"type", "password "}, false},
		{"INPUT", []string{"type", "text"}, false},
		{"INPUT", nil, false},
		{"TEXTAREA", []string{"type", "password"}, false},
		{"INPUT", []string{"type", "text", "autocomplete", "new-password"}, true},
		{"INPUT", []string{"autocomplete", "section-login  Current-Password"}, true},
		{"INPUT", []string{"autocomplete", "section-login\u00a0current-password"}, false},
		{"TEXTAREA", []string{"autocomplete", "new-password"}, true},
		{"INPUT", []string{"autocomplete", "username"}, false},
		{"INPUT", []string{"autocomplete", "new-password-hint"}, false},
		{"INPUT", []string{"value", "password", "name", "type"}, false},
	} {
		assert.Equal(t, tc.want, isPasswordAttributes(tc.node, tc.attrs), "%s %v", tc.node, tc.attrs)
	}
}

// Each hand-off that OnHandoff announced ends once, when the user hands back
// or the tab closes, so the service clears the user's notification of it.
// Taking control again, while the user already controls, ends nothing.
func TestHandoffEveryEndIsReportedOnce(t *testing.T) {
	t.Parallel()
	ended := make(chan string, 8)
	f := &handoffFixture{announced: make(chan announcedHandoff, 4)}
	f.sessionFixture = newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoff = func(ctx context.Context, tabID, handoffID string, handoff *leapmuxv1.BrowserHandoff) {
			f.announced <- announcedHandoff{tabID: tabID, id: handoffID, handoff: handoff, ctxErr: ctx.Err()}
		}
		cfg.OnHandoffEnded = func(userID userid.UserID, tabID, handoffID string) {
			assert.Equal(t, "user-1", userID.String())
			assert.Equal(t, "tab-handoff", tabID)
			ended <- handoffID
		}
	})
	f.s = f.session("tab-handoff", "agent-tab")
	agent := Actor{AgentTabID: "agent-tab"}
	nextEnd := func(how string) string {
		t.Helper()
		return testutil.Receive(t, ended, "hand-off end for "+how)
	}

	_, err := f.s.Act(t.Context(), agent, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err)
	first := <-f.announced
	require.NotEmpty(t, first.id)
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.Empty(t, ended, "the user still has the hand-off")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Equal(t, first.id, nextEnd("the hand-back"))
	// A take-over and a hand-back with no hand-off end nothing.
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Empty(t, ended)

	_, err = f.s.Act(t.Context(), agent, handoffRequest("Sign in again"), ActionOptions{})
	require.NoError(t, err)
	second := <-f.announced
	assert.NotEqual(t, first.id, second.id)
	f.m.CloseSession(f.s.key.UserID, "tab-handoff")
	assert.Equal(t, second.id, nextEnd("the tab's close"))
	assert.Empty(t, ended, "each hand-off ends once")
}

// A hand-back that lands while OnHandoff still announces the hand-off reports
// its end once, after the announcement, so the service clears a notification
// that it already published.
func TestHandoffAnEndBeforeItsAnnouncementIsReportedAfterIt(t *testing.T) {
	t.Parallel()
	var order []string
	f := &handoffFixture{announced: make(chan announcedHandoff, 4)}
	f.sessionFixture = newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoff = func(context.Context, string, string, *leapmuxv1.BrowserHandoff) {
			// The user hands back before the announcement returns.
			f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
			order = append(order, "announced")
		}
		cfg.OnHandoffEnded = func(userid.UserID, string, string) {
			order = append(order, "ended")
		}
	})
	f.s = f.session("tab-handoff", "agent-tab")
	_, err := f.s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"announced", "ended"}, order)
	assert.Nil(t, f.s.State().GetHandoff())
}

// The limit applies to the message that the user reads, without the padding
// around it.
func TestHandoffMeasuresTheMessageWithoutItsPadding(t *testing.T) {
	t.Parallel()
	f := newHandoffFixture(t)
	message := strings.Repeat("x", maxHandoffMessageBytes)
	_, err := f.s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, handoffRequest("\n \t"+message+" \n"), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, message, f.s.State().GetHandoff().GetMessage())
}

// On an open session, the hand-off's response states the active page.
func TestHandoffOfAnOpenSessionTargetsItsActivePage(t *testing.T) {
	t.Parallel()
	f := newHandoffFixture(t)
	f.open(f.s)
	resp, err := f.s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "tab-handoff", resp.GetTarget().GetTabId())
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())
	assert.Equal(t, AboutBlank, resp.GetTarget().GetUrl())
}

// Without OnHandoff, no hand-off is announced, so neither the hand-back nor
// the tab's close reports an end.
func TestHandoffThatWasNeverAnnouncedReportsNoEnd(t *testing.T) {
	t.Parallel()
	ended := make(chan string, 4)
	f := newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoffEnded = func(_ userid.UserID, _ string, handoffID string) { ended <- handoffID }
	})
	s := f.session("tab-quiet", "agent-tab")
	agent := Actor{AgentTabID: "agent-tab"}
	_, err := s.Act(t.Context(), agent, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err)
	require.NotNil(t, s.State().GetHandoff())
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Nil(t, s.State().GetHandoff(), "the hand-back clears the hand-off")

	_, err = s.Act(t.Context(), agent, handoffRequest("Sign in again"), ActionOptions{})
	require.NoError(t, err)
	f.m.CloseSession(userid.MustNew("user-1"), "tab-quiet")
	assert.Empty(t, ended)
}

func TestHandoffAndSetControllerIgnoreClosedSession(t *testing.T) {
	t.Parallel()
	announced := make(chan string, 2)
	f := newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoff = func(_ context.Context, _ string, handoffID string, _ *leapmuxv1.BrowserHandoff) {
			announced <- handoffID
		}
	})
	s := f.session("tab-closed-handoff", "agent-tab")
	f.m.CloseSession(s.UserID(), "tab-closed-handoff")

	_, err := s.handOff(t.Context(), Actor{AgentTabID: "agent-tab"}, &leapmuxv1.BrowserHandoff{Message: "Sign in"})
	require.ErrorIs(t, err, errSessionClosed)
	assert.Empty(t, announced, "a closed session must not announce a handoff")
	assert.Nil(t, s.State().GetHandoff())

	before := s.Controller()
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.Equal(t, before, s.Controller(), "SetController on a closed session must be a no-op")
}

func TestSuspendEndsActiveHandoffAndNotifies(t *testing.T) {
	t.Parallel()
	announced := make(chan string, 2)
	ended := make(chan string, 2)
	f := newSessionFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnHandoff = func(_ context.Context, _ string, handoffID string, _ *leapmuxv1.BrowserHandoff) {
			announced <- handoffID
		}
		cfg.OnHandoffEnded = func(_ userid.UserID, _ string, handoffID string) {
			ended <- handoffID
		}
	})
	s := f.session("tab-suspend-handoff", "agent-tab")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, handoffRequest("Sign in"), ActionOptions{})
	require.NoError(t, err)
	handoffID := <-announced
	require.NotNil(t, s.State().GetHandoff())

	s.suspend("workspace archived")
	assert.Nil(t, s.State().GetHandoff(), "suspension must clear active handoff")
	select {
	case got := <-ended:
		assert.Equal(t, handoffID, got)
	default:
		t.Fatal("suspension did not notify OnHandoffEnded")
	}
}
