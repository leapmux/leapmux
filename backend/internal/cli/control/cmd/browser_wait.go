package cmd

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// browserWaitConditionFlags lists the flags of `wait` that each state one
// condition. A wait takes exactly one.
var browserWaitConditionFlags = []string{"text", "text-gone", "url", "selector", "load", "agent-control", "delay-ms"}

// browserLoadStates maps --load to its proto value.
var browserLoadStates = map[string]leapmuxv1.BrowserLoadState{
	"dom":  leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_DOM_CONTENT_LOADED,
	"load": leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_LOAD,
	"idle": leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_NETWORK_IDLE,
}

const (
	// browserDefaultWaitTimeout is the timeout of `wait` without --timeout.
	browserDefaultWaitTimeout = 30 * time.Second
	// browserMaxWaitTimeout is the maximum of WaitForBrowserRequest.timeout_ms
	// that the protocol states.
	browserMaxWaitTimeout = 2 * time.Minute
)

func newBrowserWaitLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "wait",
		Short: "Wait until a condition holds on the page, or until the timeout passes",
		Long: `Wait until a condition holds on the page, or until the timeout passes.

Give exactly one condition. When the timeout passes first, wait exits with
code 6. --agent-control waits until the user hands the browser tab back to
the agents.`,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: `leapmux browser wait --text "Saved"`},
			{Comment: "Wait until the page loads and no request runs for 500 ms.", Command: "leapmux browser wait --load idle --timeout 60s"},
			{Comment: "Wait until the user hands the tab back.", Command: "leapmux browser wait --agent-control --timeout 2m"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("text", "", "wait until the page shows this text")
			fs.String("text-gone", "", "wait until the page no longer shows this text")
			fs.String("url", "", "wait until the URL of the page holds this text")
			fs.String("selector", "", "wait until a visible element matches this CSS selector")
			fs.String("load", "", "wait until the page reaches this load state: dom is DOMContentLoaded, and idle is no request for 500 ms")
			cli.SetEnum(fs, "load", "dom", "load", "idle")
			fs.Bool("agent-control", false, "wait until the agents control the browser tab")
			fs.Int32("delay-ms", 0, "wait this many milliseconds")
			fs.Duration("timeout", browserDefaultWaitTimeout, "stop waiting after this long, such as 90s; the Worker allows at most 2m")
			for _, name := range browserWaitConditionFlags {
				cli.SetFlagGroup(fs, name, "Condition")
			}
			cli.SetFlagGroup(fs, "timeout", "Condition")
			addBrowserReadFlags(fs)
		},
		Run: runBrowserWait,
	})
}

func runBrowserWait(inv *cli.Invocation) (any, error) {
	req, timeout, err := browserWaitRequest(inv)
	if err != nil {
		return nil, err
	}
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserWaitBudget(timeout, approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer b.close()
	resp, err := b.wait(req)
	if err != nil {
		return nil, err
	}
	if !resp.GetMet() {
		e := cli.Newf(cli.CodeTimeout, "the condition did not hold within %s", timeout)
		if req.GetAgentControl() {
			e = e.WithHint("the user still controls the browser tab; wait again, or ask the user to hand it back")
		}
		return nil, e
	}
	return browserWaitResult{Target: browserTargetViewOf(resp.GetTarget()), Met: true, ElapsedMS: resp.GetElapsedMs()}, nil
}

// wait sends req, with the target of b, to WaitForBrowser. A wait can outlast
// the 60-second limit of the tab socket's timed lane, so it goes through the
// untimed lane, as every call of b does (invokeIn).
func (b *browserCall) wait(req *leapmuxv1.WaitForBrowserRequest) (*leapmuxv1.WaitForBrowserResponse, error) {
	req.Target = b.target
	req.ApprovalTimeoutMs = b.approvalTimeoutMs()
	var resp leapmuxv1.WaitForBrowserResponse
	if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// browserWaitRequest builds the request of `wait` from its flags, and returns
// its timeout.
func browserWaitRequest(inv *cli.Invocation) (*leapmuxv1.WaitForBrowserRequest, time.Duration, error) {
	var given []string
	for _, name := range browserWaitConditionFlags {
		if inv.Changed(name) {
			given = append(given, "--"+name)
		}
	}
	switch len(given) {
	case 0:
		return nil, 0, cli.Usagef("give the condition to wait for").
			WithHint("pass one of --%s", strings.Join(browserWaitConditionFlags, ", --"))
	case 1:
	default:
		return nil, 0, cli.Usagef("%s exclude each other; give one condition", strings.Join(given, " and "))
	}
	// Below 1 ms, timeout_ms would read 0, which selects the Worker's default;
	// above the protocol's limit, the Worker would refuse the call only after
	// it was sent.
	timeout, err := browserDurationFlag(inv, "timeout", browserMaxWaitTimeout)
	if err != nil {
		return nil, 0, err
	}
	req := &leapmuxv1.WaitForBrowserRequest{TimeoutMs: int32(timeout.Milliseconds())}
	textFlag := func(name string) (string, error) {
		value := stringFlag(inv, name)
		if strings.TrimSpace(value) == "" {
			return "", cli.Usagef("--%s is empty", name)
		}
		return value, nil
	}
	switch given[0] {
	case "--text":
		text, err := textFlag("text")
		if err != nil {
			return nil, 0, err
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_Text{Text: text}
	case "--text-gone":
		text, err := textFlag("text-gone")
		if err != nil {
			return nil, 0, err
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_TextGone{TextGone: text}
	case "--url":
		text, err := textFlag("url")
		if err != nil {
			return nil, 0, err
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: text}
	case "--selector":
		text, err := textFlag("selector")
		if err != nil {
			return nil, 0, err
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_Selector{Selector: text}
	case "--load":
		state, ok := browserLoadStates[stringFlag(inv, "load")]
		if !ok {
			return nil, 0, cli.Usagef("--load must be one of dom, load, idle; got %q", stringFlag(inv, "load"))
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_Load{Load: state}
	case "--agent-control":
		if !boolFlag(inv, "agent-control") {
			return nil, 0, cli.Usagef("--agent-control=false states no condition; leave the flag out or give another condition")
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true}
	case "--delay-ms":
		delay, err := nonNegativeIntFlag(inv, "delay-ms")
		if err != nil {
			return nil, 0, err
		}
		req.Condition = &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: delay}
	}
	return req, timeout, nil
}
