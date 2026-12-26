package cmd

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// defaultTabSnooze is also the time of the button **Snooze** in the app.
const defaultTabSnooze = 30 * time.Minute

func newTabSnoozeLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "snooze <tab>",
		Short:   "Hide a tab that needs attention for some time",
		Mutates: true,
		Long: `Hide a tab from the list of tabs that need attention, in the app and in
"leapmux tab list --attention". The tab returns after the time, or earlier when
something new happens in it. The agent or the terminal does not notice the snooze.
An agent cannot snooze its own tab, or the tab of an agent that opened it.`,
		Examples: []cli.Example{
			{Command: "leapmux tab snooze 87a19d5f"},
			{Command: "leapmux tab snooze 87a19d5f --duration 2h"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Duration("duration", defaultTabSnooze, "how long to hide the tab, at most 7 days")
			addTargetWorkspaceFlag(fs)
		},
		Complete: completeTargets,
		Run:      runTabSnooze,
	})
}

func newTabDismissLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "dismiss <tab>...",
		Short:   "Remove tabs from the list of tabs that need attention",
		Mutates: true,
		Long: `Remove tabs from the list of tabs that need attention, as the dismiss button of the
app does. A tab returns to the list when something new happens in it. A tab that
waits for an answer cannot be dismissed. An agent cannot dismiss its own tab, or the
tab of an agent that opened it.`,
		Examples: []cli.Example{
			{Command: "leapmux tab dismiss 87a19d5f 4cbb3f34"},
		},
		Flags:    addTargetWorkspaceFlag,
		Complete: completeTargets,
		Run:      runTabDismiss,
	})
}

// tabWaitsForAnswer reports whether an agent has a request that waits for the user.
func (s *session) tabWaitsForAnswer(w workerCall, tab tabTarget) (bool, error) {
	if tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT {
		return false, nil
	}
	var listed leapmuxv1.ListControlRequestsResponse
	if err := w.Call(s.ctx, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure, &leapmuxv1.ListControlRequestsRequest{AgentId: tab.ID}, &listed); err != nil {
		return false, fmt.Errorf("list the requests of agent %s: %w", tab.ID, err)
	}
	return len(listed.GetRequests()) > 0, nil
}

// currentTabAttention returns the last event of a tab that needs the user, or nil when the tab
// needs nothing. A tab that waits for an answer needs the user also after they saw its event.
func (s *session) currentTabAttention(w workerCall, tab tabTarget, waits bool) (*leapmuxv1.TabAttentionState, error) {
	if tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT && tab.Type != leapmuxv1.TabType_TAB_TYPE_TERMINAL {
		return nil, nil // The Worker records the attention of agents and terminals only.
	}
	var resp leapmuxv1.ListTabAttentionResponse
	if err := w.Call(s.ctx, leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, &leapmuxv1.ListTabAttentionRequest{TabIds: []string{tab.ID}}, &resp); err != nil {
		return nil, err
	}
	for _, state := range resp.GetItems() {
		if state.GetTab().GetTabId() == tab.ID && (state.GetAttentionSeq() > state.GetAckSeq() || waits && state.GetAttentionSeq() > 0) {
			return state, nil
		}
	}
	return nil, nil
}

// tabSnoozeResult is the result of `tab snooze`.
type tabSnoozeResult struct {
	ID string `json:"id"`
	// SnoozedUntil is empty when the tab needed no attention, so there was nothing to hide.
	SnoozedUntil string `json:"snoozed_until,omitempty"`
}

func runTabSnooze(inv *cli.Invocation) (any, error) {
	duration, err := inv.Command.Flags().GetDuration("duration")
	if err != nil {
		return nil, err
	}
	if duration <= 0 {
		return nil, cli.Usagef("--duration must be more than 0")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tab, err := s.resolveTab(resolve.KindTab, inv.Arg("tab"), resolve.Need{WorkerID: true, Want: resolve.Wants{TabType: true}})
	if err != nil {
		return nil, err
	}
	result := tabSnoozeResult{ID: tab.ID}
	err = withWorkerChannel(s.ctx, s.c, tab.WorkerID, func(w workerCall) error {
		waits, err := s.tabWaitsForAnswer(w, tab)
		if err != nil {
			return err
		}
		seen, err := s.currentTabAttention(w, tab, waits)
		if err != nil || seen == nil {
			return err
		}
		var resp leapmuxv1.SnoozeTabAttentionResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, &leapmuxv1.SnoozeTabAttentionRequest{
			Tab: seen.GetTab(), ThroughSeq: seen.GetAttentionSeq(), SnoozedUntilMs: time.Now().Add(duration).UnixMilli(),
		}, &resp); err != nil {
			return err
		}
		if resp.GetState().GetSnoozedUntilMs() == 0 {
			return cli.Newf(cli.CodeConflict, "something new happened in tab %s, so it was not snoozed", tab.ID).
				WithHint("look at the tab, and then run the command again")
		}
		result.SnoozedUntil = formatUnixMillis(resp.GetState().GetSnoozedUntilMs())
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result.SnoozedUntil == "" {
		_ = inv.Printer.Notice("tab %s needs no attention, so there is nothing to snooze", tab.ID)
	}
	return result, nil
}

// tabDismissResult is the result of `tab dismiss`.
type tabDismissResult struct {
	Tabs []dismissedTab `json:"tabs"`
}

func (r tabDismissResult) QuietLines() []string {
	out := make([]string, len(r.Tabs))
	for i, tab := range r.Tabs {
		out[i] = tab.ID
	}
	return out
}

type dismissedTab struct {
	ID string `json:"id" table:"ID,short"`
	// Dismissed is false for a tab that needed no attention.
	Dismissed bool `json:"dismissed" table:"DISMISSED"`
}

func runTabDismiss(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tabs, err := s.resolveVariadicTabs(resolve.KindTab, inv.Variadic("tab"), resolve.Need{WorkerID: true, Want: resolve.Wants{TabType: true}})
	if err != nil {
		return nil, err
	}
	result := tabDismissResult{Tabs: []dismissedTab{}}
	var failures []error
	for _, tab := range tabs {
		row := dismissedTab{ID: tab.ID}
		if row.Dismissed, err = s.dismissTab(tab); err != nil {
			failures = append(failures, err)
			continue
		}
		result.Tabs = append(result.Tabs, row)
	}
	return reportEach(inv.Printer, result, failures, len(tabs))
}

func (s *session) dismissTab(tab tabTarget) (dismissed bool, err error) {
	err = withWorkerChannel(s.ctx, s.c, tab.WorkerID, func(w workerCall) error {
		waits, err := s.tabWaitsForAnswer(w, tab)
		if err != nil {
			return err
		}
		if waits {
			return cli.Newf(cli.CodeConflict, "This tab waits for an answer. Answer it, or use leapmux tab snooze.").
				WithHint("list its requests with \"leapmux agent requests %s\"", tab.ID)
		}
		seen, err := s.currentTabAttention(w, tab, false)
		if err != nil || seen == nil {
			return err
		}
		dismissed = true
		return w.Call(s.ctx, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure,
			&leapmuxv1.AckTabAttentionRequest{Tab: seen.GetTab(), ThroughSeq: seen.GetAttentionSeq()}, &leapmuxv1.AckTabAttentionResponse{})
	})
	return dismissed, err
}
