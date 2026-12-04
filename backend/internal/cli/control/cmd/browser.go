package cmd

import (
	"cmp"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// The `browser` group drives the browser tabs of a Worker through its
// WorkerBrowserService. A browser tab is a session: one Chromium browser
// context that the Worker runs, with one or more pages ("p1", "p2", ...).
//
// A leaf without --tab addresses the caller's default browser tab: the Worker
// that hosts it receives an empty tab id and selects the newest browser tab
// that the calling tab owns or is bound to. That Worker is the one that runs
// this LeapMux tab, or --worker, which every leaf takes: a call to another
// Worker relays through this tab's socket, which states the calling tab.
// Outside a LeapMux tab no calling tab exists, so a leaf needs --tab.
//
// The files of the group:
//   - browser.go: the group, the shared flags and calls, the deadlines of the
//     calls, the leaves that open, list and close browser tabs and their
//     pages, `devservers`, `cdp`, and `profile`, which lists and deletes the
//     named profiles
//   - browser_read.go: the leaves that read a page; `picks`, which reads the
//     elements that the user picked; and `log` and `downloads`, which read
//     what the browser tab kept
//   - browser_act.go: the leaves that act on a page, the locators, `handoff`,
//     and `record`
//   - browser_wait.go: `wait`
//   - browser_run.go: `run`, which runs one leaf per line of its input
//   - browser_render.go: the results and their text forms

// newBrowserCommand builds `leapmux browser` (alias `br`). Every leaf of the
// group, the nested ones included, is built with browserLeaf. Every leaf acts
// on one Worker, so an ambient SSH target ($LEAPMUX_SSH, context.json) selects
// it, as it does for `tunnel` and `file`; no leaf runs over a temporary SSH
// bridge, because a browser tab outlives the command.
func newBrowserCommand() *cobra.Command {
	return withSshPolicy(newBrowserGroup(), commandSshPolicy{ambientWorker: true})
}

// newBrowserGroup builds the browser group and its leaves.
func newBrowserGroup() *cobra.Command {
	return cli.SetAliases(cli.Group("browser", "Open, read, and act on web pages in browser tabs that a Worker runs",
		newBrowserOpenLeaf(),
		newBrowserListLeaf(),
		newBrowserCloseLeaf(),
		newBrowserPageCommand(),
		newBrowserDevServersLeaf(),
		newBrowserProfileCommand(),
		newBrowserGotoLeaf(),
		newBrowserHistoryLeaf("back", leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK),
		newBrowserHistoryLeaf("forward", leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD),
		newBrowserHistoryLeaf("reload", leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD),
		newBrowserSnapshotLeaf(),
		newBrowserFindLeaf(),
		newBrowserGetCommand(),
		newBrowserIsCommand(),
		newBrowserScreenshotLeaf(),
		newBrowserConsoleLeaf(),
		newBrowserNetworkCommand(),
		newBrowserPicksLeaf(),
		newBrowserLogLeaf(),
		newBrowserDownloadsLeaf(),
		newBrowserPointerLeaf(browserClick),
		newBrowserPointerLeaf(browserDoubleClick),
		newBrowserPointerLeaf(browserHover),
		newBrowserFillLeaf(),
		newBrowserTypeLeaf(),
		newBrowserPressLeaf(),
		newBrowserSelectLeaf(),
		newBrowserCheckLeaf(true),
		newBrowserCheckLeaf(false),
		newBrowserScrollLeaf(),
		newBrowserDragLeaf(),
		newBrowserUploadLeaf(),
		newBrowserDialogCommand(),
		newBrowserEvalLeaf(),
		newBrowserViewportLeaf(),
		newBrowserHandoffLeaf(),
		newBrowserRecordCommand(),
		newBrowserWindowCommand(),
		newBrowserWaitLeaf(),
		newBrowserRunLeaf(),
		newBrowserCDPLeaf(),
	), "br")
}

// The flags that address a browser tab and its page, the flags of a new
// browser tab, and the flag that limits the wait of an action for the user's
// approval.
const (
	browserTabFlag             = "tab"
	browserPageFlag            = "page"
	browserExpectURLFlag       = "expect-url"
	browserApprovalTimeoutFlag = "approval-timeout"
	browserNetworkFlag         = "network"
	browserProfileFlag         = "profile"
	// browserTargetGroup is the help section of the flags that address a tab
	// and its page, --worker included.
	browserTargetGroup = "Target"
	// browserApprovalGroup is the help section of --approval-timeout.
	browserApprovalGroup = "Approval"
	// browserNewTabGroup is the help section of the flags that only a new
	// browser tab takes.
	browserNewTabGroup = "New browser tab"
)

// addBrowserWorkerFlag registers --worker, the Worker that hosts the browser
// tab. browserLeaf adds it to every leaf.
func addBrowserWorkerFlag(fs *pflag.FlagSet) {
	addWorkerFlag(fs)
	cli.SetFlagGroup(fs, workerFlag, browserTargetGroup)
}

// addBrowserTabFlag registers --tab, the browser tab that a leaf addresses.
func addBrowserTabFlag(fs *pflag.FlagSet) {
	fs.String(browserTabFlag, "", `browser tab: an id, a unique id prefix, "id:<id>", or "title:<title>" (default: the newest browser tab that this tab owns or is bound to)`)
	cli.SetFlagGroup(fs, browserTabFlag, browserTargetGroup)
}

// addBrowserTargetFlags registers --tab and --page, for a leaf that addresses
// one page of a browser tab.
func addBrowserTargetFlags(fs *pflag.FlagSet) {
	addBrowserTabFlag(fs)
	fs.String(browserPageFlag, "", `page of the browser tab, such as "p2" (default: its active page)`)
	cli.SetFlagGroup(fs, browserPageFlag, browserTargetGroup)
}

// addBrowserActionFlags registers the flags of a leaf that acts on a page:
// --tab, --page, --expect-url, and --approval-timeout.
func addBrowserActionFlags(fs *pflag.FlagSet) {
	addBrowserTargetFlags(fs)
	fs.String(browserExpectURLFlag, "", "refuse the action unless the URL of the page starts with this prefix")
	cli.SetFlagGroup(fs, browserExpectURLFlag, browserTargetGroup)
	addBrowserApprovalFlag(fs)
}

// addBrowserTabActionFlags registers the flags of an action leaf that takes no
// --page: --tab and --approval-timeout.
func addBrowserTabActionFlags(fs *pflag.FlagSet) {
	addBrowserTabFlag(fs)
	addBrowserApprovalFlag(fs)
}

// addBrowserApprovalFlag registers --approval-timeout, which every leaf that
// addresses a browser tab with a call that can wait for the user's approval
// declares: under the agent policy ASK, an agent's first call waits for the
// user to admit it, and an action can then wait for a site approval.
func addBrowserApprovalFlag(fs *pflag.FlagSet) {
	fs.Duration(browserApprovalTimeoutFlag, browserDefaultApprovalTimeout, "how long the command waits for the user to approve it, such as 2m; at most 10m")
	cli.SetFlagGroup(fs, browserApprovalTimeoutFlag, browserApprovalGroup)
}

// addBrowserReadFlags registers the flags of a leaf that reads one page of a
// browser tab: --tab, --page, and --approval-timeout.
func addBrowserReadFlags(fs *pflag.FlagSet) {
	addBrowserTargetFlags(fs)
	addBrowserApprovalFlag(fs)
}

// addBrowserTabReadFlags registers the flags of a leaf that reads a browser
// tab and takes no --page: --tab and --approval-timeout.
func addBrowserTabReadFlags(fs *pflag.FlagSet) {
	addBrowserTabFlag(fs)
	addBrowserApprovalFlag(fs)
}

// browserApprovalTimeout reads --approval-timeout, from 1 ms to
// browserMaxApprovalTimeout (see browserDurationFlag). A leaf that does not
// declare the flag gets browserDefaultApprovalTimeout.
func browserApprovalTimeout(inv *cli.Invocation) (time.Duration, error) {
	if inv.Command.Flags().Lookup(browserApprovalTimeoutFlag) == nil {
		return browserDefaultApprovalTimeout, nil
	}
	return browserDurationFlag(inv, browserApprovalTimeoutFlag, browserMaxApprovalTimeout)
}

// browserDurationFlag reads the duration flag name for a request field that
// states milliseconds, and refuses a value outside 1 ms to maximum. A value
// under one millisecond is refused because the field would carry it as 0,
// which selects the Worker's default instead.
func browserDurationFlag(inv *cli.Invocation, name string, maximum time.Duration) (time.Duration, error) {
	d, err := inv.Command.Flags().GetDuration(name)
	if err != nil {
		return 0, cli.Wrap(cli.CodeUsage, err, "read --"+name)
	}
	if d < time.Millisecond || d > maximum {
		return 0, cli.Usagef("--%s must be from 1ms to %s; got %s", name, maximum, d)
	}
	return d, nil
}

// browserTabInput returns the --tab value of a leaf that declares it, and ""
// for a leaf without the flag. rejectBlankTargets already refuses an explicit
// blank value.
func browserTabInput(inv *cli.Invocation) string {
	if inv.Command.Flags().Lookup(browserTabFlag) == nil {
		return ""
	}
	return strings.TrimSpace(stringFlag(inv, browserTabFlag))
}

// browserPageID returns the --page value of a leaf that declares it, and ""
// for a leaf without the flag. An explicit blank value fails, as a blank
// target does everywhere else.
func browserPageID(inv *cli.Invocation) (string, error) {
	if inv.Command.Flags().Lookup(browserPageFlag) == nil || !inv.Changed(browserPageFlag) {
		return "", nil
	}
	page := strings.TrimSpace(stringFlag(inv, browserPageFlag))
	if page == "" {
		return "", cli.Usagef("--%s is empty", browserPageFlag)
	}
	return page, nil
}

// browserLeaf builds a leaf of the browser group. Every leaf takes --worker,
// the Worker that hosts the browser tab. Its Run first refuses an explicit
// --hub inside a LeapMux tab, so no leaf can skip the check.
func browserLeaf(l cli.Leaf) *cobra.Command {
	flags := l.Flags
	l.Flags = func(fs *pflag.FlagSet) {
		if flags != nil {
			flags(fs)
		}
		addBrowserWorkerFlag(fs)
	}
	run := l.Run
	l.Run = func(inv *cli.Invocation) (any, error) {
		if err := refuseBrowserHubInTab(inv); err != nil {
			return nil, err
		}
		return run(inv)
	}
	return cli.NewLeaf(l)
}

// refuseBrowserHubInTab refuses an explicit --hub when the command runs inside
// a LeapMux tab. The flag would send the call with the stored credential of
// the user, so the Worker would take an agent's call for the user's: the
// user may take control, answer approvals, and use every browser tab. Inside a
// tab, the call goes through the tab's socket, which carries the agent's
// identity. requireAdminClient refuses the admin commands inside a tab for
// the same reason.
func refuseBrowserHubInTab(inv *cli.Invocation) error {
	if os.Getenv(controlenv.SocketVariable) == "" || explicitHub(inv.Command) == "" {
		return nil
	}
	return cli.Usagef("browser commands do not take --hub inside a LeapMux tab").
		WithHint("--hub sends the command with your stored credential, which acts as the user; leave it out to act through this tab")
}

// The times that the deadlines of the browser calls add up from (browserBudget).
const (
	// browserActionTimeout is the work of an action. A navigation alone can
	// take 30 s, so an action gets twice the default deadline.
	browserActionTimeout = 60 * time.Second
	// browserWaitMargin is added to the timeout of a wait, so the Worker's
	// answer that the condition did not hold arrives before the deadline of
	// the call ends it.
	browserWaitMargin = 5 * time.Second
	// browserDefaultApprovalTimeout is the approval timeout without
	// --approval-timeout. It is also the Worker's default of each request's
	// approval_timeout_ms, which a call whose request states none gets.
	browserDefaultApprovalTimeout = 60 * time.Second
	// browserMaxApprovalTimeout is the maximum of approval_timeout_ms.
	browserMaxApprovalTimeout = 10 * time.Minute
	// browserApprovalMargin is added to the deadline of a call that can wait
	// for an approval, so the Worker's answer that nobody answered the
	// approval arrives before the deadline of the call ends it.
	browserApprovalMargin = 5 * time.Second
)

// browserBudget is how long one call to WorkerBrowserService may take before
// the CLI gives up on it. Under the agent policy ASK, an agent's call can first
// wait for the user's OPEN approval; an action can then wait for an
// ORIGIN_WRITE approval too, so an action can wait for two approvals in turn.
// The deadline adds the call's own work, each approval at its full timeout,
// and browserApprovalMargin. The Worker's refusal of an approval that nobody
// answered ("no answer within <n> s", exit code 5) then always arrives before
// the CLI's deadline (exit code 7). A user's call never waits for an
// approval, so its deadline is only longer than it needs to be: the Worker,
// not the CLI, tells an agent's call from a user's.
type browserBudget struct {
	// work is the call's own time: the default deadline of a call, the
	// action timeout, or a wait's timeout with its margin.
	work time.Duration
	// approvals is how many approvals the call can wait for in turn.
	approvals int
	// approvalTimeout is how long the Worker waits for each approval.
	approvalTimeout time.Duration
}

// deadline returns how long the call may take.
func (b browserBudget) deadline() time.Duration {
	return b.work + time.Duration(b.approvals)*b.approvalTimeout + browserApprovalMargin
}

// browserReadBudget is the budget of a call that reads a browser tab, such as
// InspectBrowser, ReadBrowserDownload, and OpenBrowserCdpEndpoint, whose
// request states approvalTimeout: it can wait for an OPEN approval.
func browserReadBudget(approvalTimeout time.Duration) browserBudget {
	return browserBudget{work: defaultInnerRPCTimeout, approvals: 1, approvalTimeout: approvalTimeout}
}

// browserActionBudget is the budget of an ActOnBrowser call whose request
// states approvalTimeout: it can wait for an OPEN approval, then for an
// ORIGIN_WRITE approval.
func browserActionBudget(approvalTimeout time.Duration) browserBudget {
	return browserBudget{work: browserActionTimeout, approvals: 2, approvalTimeout: approvalTimeout}
}

// browserWaitBudget is the budget of a WaitForBrowser call whose condition
// waits up to timeout, and whose request states approvalTimeout: it can wait
// for an OPEN approval before its condition.
func browserWaitBudget(timeout, approvalTimeout time.Duration) browserBudget {
	return browserBudget{work: timeout + browserWaitMargin, approvals: 1, approvalTimeout: approvalTimeout}
}

// browserLimit returns the session limit of a leaf whose calls run in turn
// under budgets: the sum of their deadlines.
func browserLimit(budgets ...browserBudget) func(context.Context) (context.Context, context.CancelFunc) {
	var total time.Duration
	for _, b := range budgets {
		total += b.deadline()
	}
	return func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, total)
	}
}

// browserCall is one browser command's connection: the session, the Worker
// that hosts the addressed browser tab, and the target that each request
// states.
type browserCall struct {
	s        *session
	workerID string
	// target is the tab and the page that the request states. An empty tab id
	// lets the Worker select the caller's default browser tab.
	target *leapmuxv1.BrowserTarget
	// approvalTimeout is the leaf's --approval-timeout, which each request
	// that can wait for the user's admission states (approvalTimeoutMs).
	approvalTimeout time.Duration
}

// openBrowserCall opens the session of a leaf, with the deadline that limit
// sets, and resolves the tab and the page that the leaf addresses.
func openBrowserCall(inv *cli.Invocation, limit func(context.Context) (context.Context, context.CancelFunc)) (*browserCall, error) {
	pageID, err := browserPageID(inv)
	if err != nil {
		return nil, err
	}
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	s, err := openSessionWith(inv, limit)
	if err != nil {
		return nil, err
	}
	b, err := s.browserCallFor(browserTabInput(inv), pageID)
	if err != nil {
		s.Close()
		return nil, err
	}
	b.approvalTimeout = approvalTimeout
	return b, nil
}

// approvalTimeoutMs is the approval_timeout_ms that a request of b states:
// the leaf's --approval-timeout, or the default for a call that has none.
func (b *browserCall) approvalTimeoutMs() int32 {
	return int32(cmp.Or(b.approvalTimeout, browserDefaultApprovalTimeout).Milliseconds())
}

// browserCallFor resolves the Worker and the target of a call to tabInput, a
// --tab value, and pageID.
//
// With a tab, the tab must be a browser tab, and the call goes to the Worker
// that hosts it. Without one, the call goes to the Worker that --worker
// selects, by default the Worker of this LeapMux tab, with an empty tab id,
// and that Worker selects the caller's default browser tab.
func (s *session) browserCallFor(tabInput, pageID string) (*browserCall, error) {
	if tabInput != "" {
		t, err := s.resolveBrowserTab(tabInput, resolve.Need{WorkerID: true})
		if err != nil {
			return nil, err
		}
		return &browserCall{s: s, workerID: t.WorkerID, target: &leapmuxv1.BrowserTarget{TabId: t.ID, PageId: pageID}}, nil
	}
	if err := s.requireCallingTab(); err != nil {
		return nil, err
	}
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	return &browserCall{s: s, workerID: workerID, target: &leapmuxv1.BrowserTarget{PageId: pageID}}, nil
}

// hasCallingTab reports whether the command reaches its Worker through the
// socket of a LeapMux tab, the one transport that states a calling tab. The
// Worker selects the default browser tab by the calling tab.
func (s *session) hasCallingTab() bool {
	_, ok := s.c.(*control.WorkerIPCClient)
	return ok
}

// requireCallingTab refuses a call that relies on the default browser tab when
// no calling tab exists, so outside a LeapMux tab.
func (s *session) requireCallingTab() error {
	if s.hasCallingTab() {
		return nil
	}
	return cli.Usagef("give the browser tab with --%s", browserTabFlag).
		WithHint(`outside a LeapMux tab no browser tab is the default; list them with "leapmux browser list"`)
}

// resolveBrowserTab resolves input, any tab target form, to a browser tab,
// with what need asks for. The tab decides the Worker of the call, so an
// explicit --worker that names another Worker fails.
func (s *session) resolveBrowserTab(input string, need resolve.Need) (tabTarget, error) {
	need.Want.TabType = true
	explicitWorker := s.hasExplicitWorker()
	if explicitWorker {
		need.WorkerID = true
	}
	t, err := s.resolveTab(resolve.KindTab, input, need)
	if err != nil {
		return tabTarget{}, err
	}
	if t.Type != leapmuxv1.TabType_TAB_TYPE_BROWSER {
		message := "tab " + cli.ShortID(t.ID) + " is not a browser tab"
		if kind := resolve.TabTypeWireName(t.Type); kind != "" {
			message += "; its type is " + kind
		}
		return tabTarget{}, cli.Newf(cli.CodeNotFound, "%s", message).
			WithHint(`list your browser tabs with "leapmux browser list"`)
	}
	if explicitWorker {
		workerID, err := s.workerScope()
		if err != nil {
			return tabTarget{}, err
		}
		if workerID != t.WorkerID {
			return tabTarget{}, cli.Usagef("browser tab %s runs on Worker %s, not on Worker %s", cli.ShortID(t.ID), cli.ShortID(t.WorkerID), cli.ShortID(workerID)).
				WithHint("leave out --worker: --tab selects the Worker that hosts the tab")
		}
	}
	return t, nil
}

// hasExplicitWorker reports whether the command states its Worker itself,
// with --worker or --ssh, instead of taking the Worker of this LeapMux tab.
func (s *session) hasExplicitWorker() bool {
	intent, err := s.effectiveTargetIntent()
	return err == nil && intent.isExplicit()
}

// invoke calls method on the Worker of b under the deadline of the session,
// and converts the Worker's refusal (see invokeIn).
func (b *browserCall) invoke(method string, in, out proto.Message) error {
	return b.invokeIn(b.s.ctx, method, in, out)
}

// invokeIn calls method on the Worker of b under ctx, and converts the
// Worker's refusal (see browserWorkerError). Every call of b can wait for the
// user's approval (browserBudget), and an approval can outlast the 60-second
// limit of the tab socket's timed lane, so every call goes through the untimed
// lane, and the deadline on ctx limits it instead.
func (b *browserCall) invokeIn(ctx context.Context, method string, in, out proto.Message) error {
	return browserWorkerError(callInnerRPC(ctx, b.s.c, b.workerID, method, in, out, untimedIPCLane))
}

// act sends req, with the target of b, to ActOnBrowser.
func (b *browserCall) act(req *leapmuxv1.ActOnBrowserRequest) (*leapmuxv1.ActOnBrowserResponse, error) {
	req.Target = b.target
	var resp leapmuxv1.ActOnBrowserResponse
	if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// inspect sends req, with the target of b, to InspectBrowser.
func (b *browserCall) inspect(req *leapmuxv1.InspectBrowserRequest) (*leapmuxv1.InspectBrowserResponse, error) {
	req.Target = b.target
	req.ApprovalTimeoutMs = b.approvalTimeoutMs()
	var resp leapmuxv1.InspectBrowserResponse
	if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// close releases the session of b.
func (b *browserCall) close() { b.s.Close() }

// browserWorkerError converts a Worker's FailedPrecondition to
// cli.CodeBrowserRefused, which exits with 5. The Worker answers a browser
// refusal with FailedPrecondition: the user controls the tab, the tab belongs
// to another agent, a dialog is open, a limit or the policy refuses, or an
// approval was denied or timed out. The shared conversion maps
// FailedPrecondition to CodeConflict for every other command, and it stays so;
// only the browser leaves call this. Every other error, a refusal of the hub
// included, returns unchanged.
func browserWorkerError(err error) error {
	var coded *codedRPCError
	if !errors.As(err, &coded) || coded.Code != stageRPCError {
		return err
	}
	var refusal *connect.Error
	if !errors.As(err, &refusal) || refusal.Code() != connect.CodeFailedPrecondition {
		return err
	}
	message := refusal.Message()
	if strings.TrimSpace(message) == "" {
		message = "the Worker refused the browser command"
	}
	return cli.Newf(cli.CodeBrowserRefused, "%s", message).WithCause(err)
}

// errNoDefaultBrowser is the Worker's explicit result for an unguarded
// navigation when the caller has no default browser tab.
var errNoDefaultBrowser = errors.New("no default browser tab")

// listBrowserTabs reads ListBrowserTabs from workerID. An agent's list holds
// only the tabs that it owns or is bound to.
func (s *session) listBrowserTabs(workerID string) ([]*leapmuxv1.BrowserTabSummary, error) {
	var resp leapmuxv1.ListBrowserTabsResponse
	err := browserWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, &leapmuxv1.ListBrowserTabsRequest{}, &resp))
	if err != nil {
		return nil, err
	}
	return resp.GetTabs(), nil
}

// defaultBrowserTabID reads the caller's default Browser tab for close.
// ListBrowserTabs orders the calling agent's accessible tabs by the same
// created_at and rowid rule as a browser call with no explicit tab.
func (s *session) defaultBrowserTabID() (string, error) {
	if err := s.requireCallingTab(); err != nil {
		return "", err
	}
	workerID, err := s.workerScope()
	if err != nil {
		return "", err
	}
	tabs, err := s.listBrowserTabs(workerID)
	if err != nil {
		return "", err
	}
	if len(tabs) == 0 {
		return "", cli.Newf(cli.CodeNotFound, "this tab owns no browser tab and is bound to none").
			WithHint(`open one with "leapmux browser open <url>"`)
	}
	return tabs[0].GetTabId(), nil
}

func newBrowserOpenLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "open [url]",
		Short: "Open a web page in your browser tab, or in a new browser tab",
		Long: `Open a web page in your browser tab, or in a new browser tab.

Inside a LeapMux tab, open with a URL uses the newest browser tab that this
tab owns or is bound to. If there is none, it creates one. Use --tab to
target an existing browser tab explicitly. The --new, --after, --tile,
--network, and --profile flags create a new tab.

By default, the new tab follows the calling tab. Use --after to place it
after another tab or --tile to place it in a specific tile, including a tile
in a floating window. Outside a LeapMux tab, give --tab to navigate an
existing tab, or --after or --tile to create one. Open prints the new tab's
id. It opens in the background unless you pass --focus. It runs on this
tab's Worker or on --worker, and reaches that Worker's network unless you
pass --network.

A browser on another Worker uses that Worker's IP address and reaches its
machine's servers at localhost: run it on the Desktop's local Worker to browse
with your own IP address. Pass --tab to route later commands to the tab's
Worker, or use --worker to select where the CLI looks for the default tab.
With --network, the browser runs on its Worker and every
connection of its pages leaves from the --network Worker, so a page at
localhost is a server on that Worker's machine.

With --profile, the new tab runs in a named profile of its Worker, which
keeps its sign-ins across restarts, as "leapmux browser profile list" lists
them; a new name creates the profile. A profile holds the user's sign-ins, so
only the user opens a tab with one: inside an agent's or a terminal's tab,
the Worker refuses it. One tab at a time uses a profile.`,
		Mutates: true,
		Args: map[string]string{
			"url": `An http or https URL, or "about:blank". Omit it with a creation flag such as --new or --tile to open a blank page.`,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser open http://localhost:5173"},
			{Comment: "Open a second browser tab beside the first one.", Command: "leapmux browser open --new http://localhost:5173/admin"},
			{Comment: "Split the calling tile to the right and open the page in the new tile.", Command: "right_tile=$(leapmux tile split self -q)\nleapmux browser open --tile \"$right_tile\" http://localhost:5173"},
			{Comment: "Run the browser on this tab's Worker, and reach the app on the Worker build-box.", Command: "leapmux browser open --network name:build-box http://localhost:5173"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("new", false, "open a new browser tab even when you have one")
			fs.Bool("focus", false, "reveal and focus the browser tab in open LeapMux windows")
			fs.String("after", "", "when open creates a browser tab, put it right after this tab (default: the tab that runs this command)")
			addTabTileFlag(fs)
			for _, name := range []string{"new", "focus", "after"} {
				cli.SetFlagGroup(fs, name, "Placement")
			}
			fs.String(browserNetworkFlag, "", `open a new browser tab whose connections leave from this Worker: an id, a unique id prefix, "name:<name>", or "self" (implies --new; default: the Worker that runs the browser)`)
			fs.String(browserProfileFlag, "", "open a new browser tab in this named profile, which keeps its sign-ins; only the user may (implies --new)")
			for _, name := range []string{browserNetworkFlag, browserProfileFlag} {
				cli.SetFlagGroup(fs, name, browserNewTabGroup)
			}
			addBrowserActionFlags(fs)
		},
		FlagComplete: map[string]cobra.CompletionFunc{"after": completeTabPositionFlag},
		Run:          runBrowserOpen,
	})
}

// newBrowserTabFlags are the flags of open that only a new browser tab takes:
// each one makes open create a tab, as --new does.
var newBrowserTabFlags = []string{"after", "tile", browserNetworkFlag, browserProfileFlag}

// runBrowserOpen navigates the addressed browser tab, or creates one.
func runBrowserOpen(inv *cli.Invocation) (any, error) {
	url := strings.TrimSpace(inv.Arg("url"))
	newTab := boolFlag(inv, "new")
	newTabFlag := ""
	if newTab {
		newTabFlag = "new"
	}
	for _, name := range newBrowserTabFlags {
		if !inv.Changed(name) {
			continue
		}
		if strings.TrimSpace(stringFlag(inv, name)) == "" {
			return nil, cli.Usagef("--%s is empty", name)
		}
		newTab = true
		if newTabFlag == "" {
			newTabFlag = name
		}
	}
	pageID, err := browserPageID(inv)
	if err != nil {
		return nil, err
	}
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	tabInput := browserTabInput(inv)
	expectURL := stringFlag(inv, browserExpectURLFlag)
	if inv.Changed(browserExpectURLFlag) && expectURL == "" {
		return nil, cli.Usagef("--%s is empty", browserExpectURLFlag)
	}
	switch {
	case url == "" && !newTab:
		return nil, cli.Usagef("give the URL to open").
			WithHint("pass --new without a URL to open a blank browser tab")
	case newTab && (tabInput != "" || pageID != ""):
		return nil, cli.Usagef("--%s opens a new browser tab, so it excludes --%s and --%s", newTabFlag, browserTabFlag, browserPageFlag)
	case newTab && expectURL != "":
		return nil, cli.Usagef("--%s opens a new browser tab, so it excludes --%s", newTabFlag, browserExpectURLFlag)
	}
	focus := boolFlag(inv, "focus")
	s, err := openSessionWith(inv, browserLimit(browserActionBudget(approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if !newTab && (tabInput != "" || pageID != "" || expectURL != "" || s.hasCallingTab()) {
		result, err := navigateBrowserTab(s, tabInput, pageID, url, expectURL, focus, approvalTimeout)
		if err == nil {
			return result, nil
		}
		if !errors.Is(err, errNoDefaultBrowser) {
			return nil, err
		}
	}
	return createBrowserTab(inv, s, url, focus)
}

// navigateBrowserTab navigates the browser tab that tabInput addresses, or the
// default one, to url. The navigation waits up to approvalTimeout for each
// approval that it needs.
func navigateBrowserTab(s *session, tabInput, pageID, url, expectURL string, focus bool, approvalTimeout time.Duration) (any, error) {
	b, err := s.browserCallFor(tabInput, pageID)
	if err != nil {
		return nil, err
	}
	reportMissingDefault := tabInput == "" && pageID == "" && expectURL == ""
	resp, err := b.act(&leapmuxv1.ActOnBrowserRequest{
		Action:               &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url},
		ApprovalTimeoutMs:    int32(approvalTimeout.Milliseconds()),
		ExpectUrlPrefix:      expectURL,
		ReportMissingDefault: reportMissingDefault,
	})
	if err != nil {
		return nil, err
	}
	if resp.GetMissingDefault() {
		if reportMissingDefault {
			return nil, errNoDefaultBrowser
		}
		return nil, cli.Newf(cli.CodeNotFound, "the browser tab does not exist")
	}
	if focus {
		// A reveal is a hint to the open windows; the navigation succeeded
		// whether or not one shows the tab.
		_ = callInnerRPC(s.ctx, s.c, b.workerID, leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure, &leapmuxv1.RevealTabRequest{TabId: resp.GetTarget().GetTabId()}, nil)
	}
	action := browserActionResultOf(resp)
	return browserOpenResult{Target: action.Target, Effects: &action.Effects}, nil
}

// createBrowserTab creates a browser tab at the specified destination, or
// after the calling tab. The tab runs on the Worker that workerScope
// selects: --worker, or inside a LeapMux tab the Worker of the calling tab, so
// the browser reaches the caller's servers at localhost. It reaches the
// network of --network, and runs in the profile --profile, when given. The
// Worker sets the owner from the calling tab, so the request states none.
func createBrowserTab(inv *cli.Invocation, s *session, url string, focus bool) (any, error) {
	var dest placement
	if inv.Changed("tile") {
		var err error
		dest, err = s.placement()
		if err != nil {
			return nil, err
		}
	} else {
		after := stringFlag(inv, "after")
		if after == "" && !s.hasCallingTab() {
			return nil, cli.Usagef("choose a destination with --tile or --after").
				WithHint("outside a LeapMux tab, there is no calling tab to put the browser tab after")
		}
		ref, err := s.resolveTab(resolve.KindTab, after, resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true}})
		if err != nil {
			return nil, err
		}
		dest = placement{WorkspaceID: ref.WorkspaceID, TileID: ref.TileID, Position: positionSpec{kind: positionAfter, refID: ref.ID}}
	}
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	networkWorkerID, err := s.browserNetworkWorker(inv, workerID)
	if err != nil {
		return nil, err
	}
	creation, err := resolveTabCreation(s.ctx, s.c, id.Generate(), dest.WorkspaceID, dest.TileID, dest.Position)
	if err != nil {
		return nil, err
	}
	payload := &leapmuxv1.TabPayload{
		WorkingDir: s.tabWorkingDir(workerID),
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{
			Url:             url,
			NetworkWorkerId: networkWorkerID,
			// The Worker checks the name, and refuses a profile to an agent.
			Profile: strings.TrimSpace(stringFlag(inv, browserProfileFlag)),
		}},
	}
	var resp *leapmuxv1.RegisterTabPayloadResponse
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var regErr error
		resp, regErr = registerTabPayload(s.ctx, w, leapmuxv1.TabType_TAB_TYPE_BROWSER, creation, payload, focus)
		return regErr
	})
	if err != nil {
		return nil, browserWorkerError(err)
	}
	if url == "" {
		// The Worker opens a browser tab without a URL at about:blank.
		url = "about:blank"
	}
	return browserOpenResult{
		Created:     true,
		Target:      browserTargetView{TabID: creation.GetTabId(), URL: url},
		WorkspaceID: dest.WorkspaceID,
		TileID:      resp.GetPublication().GetTileId(),
		Position:    resp.GetPublication().GetPosition(),
	}, nil
}

// browserNetworkWorker resolves --network to the Worker whose network a new
// browser tab on hostWorkerID reaches. It returns "" without the flag, and for
// the host Worker itself, whose own network a tab reaches with no route.
func (s *session) browserNetworkWorker(inv *cli.Invocation, hostWorkerID string) (string, error) {
	if !inv.Changed(browserNetworkFlag) {
		return "", nil
	}
	target, err := s.resolveOne(resolve.KindWorker, strings.TrimSpace(stringFlag(inv, browserNetworkFlag)))
	if err != nil {
		return "", err
	}
	if target.ID == hostWorkerID {
		return "", nil
	}
	return target.ID, nil
}

func newBrowserListLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the browser tabs that you may use on a Worker",
		Long: `List the browser tabs that you may use on a Worker.

Inside a LeapMux tab, the list holds the browser tabs of this tab's Worker that
this tab owns or is bound to. Outside a tab, it holds every browser tab of the
selected Worker.`,
		Examples: []cli.Example{
			{Command: "leapmux browser list"},
		},
		Run: runBrowserList,
	})
}

func runBrowserList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	tabs, err := s.listBrowserTabs(workerID)
	if err != nil {
		return nil, err
	}
	return browserTabListOf(tabs), nil
}

func newBrowserCloseLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:     "close",
		Aliases: []string{"rm"},
		Short:   "Close a browser tab and its browser session",
		Long: `Close a browser tab and its browser session.

The close runs as "leapmux tab close" does: the Worker checks the close first,
then the hub removes the tab, then the Worker closes the session and deletes
its files. Without --tab, close selects the newest browser tab that your tab
owns or is bound to. An agent may close only a browser tab that it opened.`,
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux browser close"},
			{Comment: "Close one browser tab of several.", Command: "leapmux browser close --tab 4cbb3f34"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addBrowserTabFlag(fs)
			fs.String("worktree", "", "what happens to the git worktree when this is its last tab; required in that case")
			cli.SetEnum(fs, "worktree", "keep", "push", "discard")
			cli.SetFlagGroup(fs, "worktree", "Worktree")
		},
		Run: runBrowserClose,
	})
}

// runBrowserClose closes one browser tab through the flow of `tab close`.
func runBrowserClose(inv *cli.Invocation) (any, error) {
	wt, err := parseTabCloseWorktree(stringFlag(inv, "worktree"))
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tabInput := browserTabInput(inv)
	if tabInput == "" {
		tabID, err := s.defaultBrowserTabID()
		if err != nil {
			return nil, err
		}
		tabInput = "id:" + tabID
	}
	got, err := s.resolveBrowserTab(tabInput, resolve.Need{WorkspaceID: true, TileID: true, WorkerID: true})
	if err != nil {
		return nil, err
	}
	result, err := closeTabs(inv, s, []tabTarget{got}, tabCloseOptions{worktree: wt})
	return result, browserWorkerError(err)
}

func newBrowserPageCommand() *cobra.Command {
	return cli.Group("page", "Open, list, select, and close the pages of a browser tab",
		browserLeaf(cli.Leaf{
			Use:   "new [url]",
			Short: "Open a new page in a browser tab",
			Long: `Open a new page in a browser tab.
--expect-url checks the existing page given by --page, or the active page by default.`,
			Mutates: true,
			Args: map[string]string{
				"url": `An http or https URL, or "about:blank" (default: "about:blank").`,
			},
			Examples: []cli.Example{
				{Command: "leapmux browser page new http://localhost:5173/settings"},
			},
			Flags: addBrowserActionFlags,
			Run: func(inv *cli.Invocation) (any, error) {
				result, err := runBrowserAction(inv, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
					return browserPageAction(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, "", strings.TrimSpace(inv.Arg("url"))), nil
				})
				if err != nil {
					return nil, err
				}
				return browserPageNewResult{browserActionResult: result}, nil
			},
		}),
		browserLeaf(cli.Leaf{
			Use:   "list",
			Short: "List the pages of a browser tab, with the active page marked",
			Examples: []cli.Example{
				{Command: "leapmux browser page list"},
			},
			Flags: addBrowserTabReadFlags,
			Run:   runBrowserPageList,
		}),
		newBrowserPageOperationLeaf("select", "Make a page the active page of its browser tab", leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT),
		newBrowserPageOperationLeaf("close", "Close a page of a browser tab", leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE),
	)
}

// newBrowserPageOperationLeaf builds `page select` or `page close`, which act
// on one page that their argument gives.
func newBrowserPageOperationLeaf(verb, short string, op leapmuxv1.BrowserPageOperation) *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   verb + " <page>",
		Short: short,
		Long: short + `.
--expect-url checks the positional page. If you give --page, its id must match
the positional page.`,
		Mutates:     true,
		Destructive: op == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE,
		Args: map[string]string{
			"page": `A page id of the browser tab, such as "p2".`,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser page " + verb + " p2"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addBrowserActionFlags(fs)
			fs.Lookup(browserPageFlag).Usage = "page id matching the positional argument"
		},
		Run: func(inv *cli.Invocation) (any, error) {
			result, err := runBrowserAction(inv, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
				page := strings.TrimSpace(inv.Arg("page"))
				if page == "" {
					return nil, cli.Usagef("the page is empty")
				}
				flagPage, err := browserPageID(inv)
				if err != nil {
					return nil, err
				}
				if flagPage != "" && flagPage != page {
					return nil, cli.Usagef("--page must match the positional page")
				}
				req := browserPageAction(op, page, "")
				if stringFlag(inv, browserExpectURLFlag) != "" {
					req.Target = &leapmuxv1.BrowserTarget{PageId: page}
				}
				return req, nil
			})
			if err != nil {
				return nil, err
			}
			return result, nil
		},
	})
}

// browserPageAction builds the ActOnBrowser request of a page operation.
func browserPageAction(op leapmuxv1.BrowserPageOperation, pageID, url string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: op, PageId: pageID, Url: url},
	}}
}

func runBrowserPageList(inv *cli.Invocation) (any, error) {
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserReadBudget(approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer b.close()
	var resp leapmuxv1.ListBrowserTabsResponse
	if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, &leapmuxv1.ListBrowserTabsRequest{
		TabId:             proto.String(b.target.GetTabId()),
		ApprovalTimeoutMs: b.approvalTimeoutMs(),
	}, &resp); err != nil {
		return nil, err
	}
	tabs := resp.GetTabs()
	if len(tabs) != 1 || tabs[0].GetTabId() == "" || (b.target.GetTabId() != "" && tabs[0].GetTabId() != b.target.GetTabId()) {
		return nil, cli.Newf(cli.CodeInternal, "the Worker did not return the requested browser tab")
	}
	return browserPageListOf(tabs[0]), nil
}

func newBrowserDevServersLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "devservers",
		Short: "List the local servers on a Worker, with the agent or terminal tab that runs each one",
		Long: `List the local servers on a Worker: the TCP ports from 1024 up that listen on
a loopback or wildcard address, each with its URL and the agent or terminal
tab whose processes listen on it. The list leaves out the servers of the
Worker itself and of its browsers.

Inside a LeapMux tab, the list holds the servers of this tab's Worker; a
browser tab on that Worker reaches each one at its URL. Outside a tab, the list
holds the servers of the selected Worker. The owner comes from the process tree
of each tab, so it is a hint: a server whose process left that tree, as a
daemon does, shows no owner.`,
		Examples: []cli.Example{
			{Command: "leapmux browser devservers"},
		},
		Run: runBrowserDevServers,
	})
}

func runBrowserDevServers(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	var resp leapmuxv1.ListBrowserDevServersResponse
	err = browserWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, &leapmuxv1.ListBrowserDevServersRequest{}, &resp))
	if err != nil {
		return nil, err
	}
	return browserDevServerListOf(resp.GetServers()), nil
}

func newBrowserCDPLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "cdp",
		Short: "Print a WebSocket URL through which a CDP client, such as Playwright, drives your browser tab",
		Long: `Print a WebSocket URL of a CDP endpoint that exposes only your browser tab: its
browser context and its pages. A CDP client attaches through it to the page that
the user watches, such as Playwright with chromium.connectOverCDP(url).

The user must first turn on Allow raw CDP in the browser tab's ⋯ menu, because a
CDP client bypasses LeapMux's rules for agents' actions. The URL admits a new
client for one hour. The endpoint closes, and its clients disconnect, when the
user takes control of the browser tab or turns raw CDP off; run cdp again after
the user hands the tab back. The token in the URL is its only credential, so
keep the URL out of logs and files.`,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux browser cdp"},
			{Comment: "Keep only the URL, for a test runner.", Command: "url=$(leapmux browser cdp -q)"},
		},
		Flags: addBrowserTabReadFlags,
		Run:   runBrowserCDP,
	})
}

// runBrowserCDP asks the Worker for a URL of the addressed browser tab's CDP
// endpoint.
func runBrowserCDP(inv *cli.Invocation) (any, error) {
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserReadBudget(approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer b.close()
	var resp leapmuxv1.OpenBrowserCdpEndpointResponse
	if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: b.target.GetTabId(), ApprovalTimeoutMs: b.approvalTimeoutMs()}, &resp); err != nil {
		return nil, err
	}
	return browserCDPResultOf(&resp), nil
}

func newBrowserProfileCommand() *cobra.Command {
	return cli.Group("profile", "List and delete the named browser profiles of a Worker",
		browserLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List the named browser profiles of a Worker",
			Long: `List the named browser profiles of a Worker. A profile keeps the sign-ins of
the browser tab that runs in it across restarts; "leapmux browser open
--profile <name>" opens a tab in one.`,
			Examples: []cli.Example{
				{Command: "leapmux browser profile list"},
			},
			Run: runBrowserProfileList,
		}),
		browserLeaf(cli.Leaf{
			Use:     "delete <name>",
			Aliases: []string{"rm"},
			Short:   "Delete a named browser profile and its sign-ins",
			Long: `Delete a named browser profile of a Worker and its sign-ins. The Worker
refuses a profile that a browser tab uses (exit code 5); close the tab
first. Only the user may delete a profile.`,
			Mutates:     true,
			Destructive: true,
			Args: map[string]string{
				"name": "The name of the profile, as \"leapmux browser profile list\" prints it.",
			},
			Examples: []cli.Example{
				{Command: "leapmux browser profile delete work"},
			},
			Run: runBrowserProfileDelete,
		}),
	)
}

func runBrowserProfileList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	var resp leapmuxv1.ListBrowserProfilesResponse
	err = browserWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, &leapmuxv1.ListBrowserProfilesRequest{}, &resp))
	if err != nil {
		return nil, err
	}
	return browserProfileListOf(resp.GetProfiles()), nil
}

func runBrowserProfileDelete(inv *cli.Invocation) (any, error) {
	name, err := requireNonEmptyArg(inv, "name")
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	err = browserWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, &leapmuxv1.DeleteBrowserProfileRequest{Profile: name}, &leapmuxv1.DeleteBrowserProfileResponse{}))
	if err != nil {
		return nil, err
	}
	return browserProfileDeleted{Profile: name, Deleted: true}, nil
}
