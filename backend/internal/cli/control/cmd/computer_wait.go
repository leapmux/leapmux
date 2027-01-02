package cmd

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

var computerWaitConditionFlags = []string{"text", "text-gone", "ocr", "app", "window", "agent-control", "delay-ms"}

const (
	computerDefaultWaitTimeout = 30 * time.Second
	computerMaxWaitTimeout     = 2 * time.Minute
)

func newComputerWaitLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "wait",
		Short: "Wait until a condition holds in the Computer session, or until the timeout passes",
		Long: `Wait until a condition holds in the Computer session, or until the timeout passes.

Give exactly one condition. When the timeout passes first, wait exits with code 6.
--agent-control waits until the agent can act: after a user gave it control, or at once when
nobody controls a virtual desktop. After a handoff, it always waits for the user.`,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: `leapmux computer wait --text "Build succeeded"`},
			{Command: `leapmux computer wait --window "Settings" --timeout 30s`},
			{Command: `leapmux computer wait --agent-control --timeout 2m`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("text", "", "wait until the name or the value of an accessibility element contains this text")
			fs.String("text-gone", "", "wait until no accessibility element contains this text")
			fs.String("ocr", "", "wait until OCR output contains this text")
			fs.Bool("focused", false, "require the matching --app or --window to have keyboard focus")
			fs.String("app", "", "wait until a visible window belongs to this application")
			fs.String("window", "", "wait until a visible window title contains this text")
			fs.Bool("agent-control", false, "wait until the agent can act, for example after a user gave it control")
			fs.Int32("delay-ms", 0, "wait this many milliseconds")
			fs.Duration("timeout", computerDefaultWaitTimeout, "stop waiting after this long (at most 2m)")
			for _, name := range computerWaitConditionFlags {
				cli.SetFlagGroup(fs, name, "Condition")
			}
			cli.SetFlagGroup(fs, "timeout", "Condition")
			addComputerTabFlag(fs)
		},
		Run: runComputerWait,
	})
}

func runComputerWait(inv *cli.Invocation) (any, error) {
	req, condition, timeout, err := computerWaitRequest(inv)
	if err != nil {
		return nil, err
	}
	cc, err := openComputerCall(inv, computerLimit(timeout+computerWaitMargin))
	if err != nil {
		return nil, err
	}
	defer cc.close()

	resp, err := cc.wait(req)
	if err != nil {
		return nil, err
	}
	if !resp.GetMatched() {
		e := cli.Newf(cli.CodeTimeout, "the condition did not hold within %s", timeout)
		if w := resp.GetFocusedWindow(); w != nil {
			e = e.WithHint("The focused application is %q. Its window title is %q.", w.GetAppName(), w.GetTitle())
		}
		if condition == "agent_control" {
			e = e.WithHint("a user must give control to the agent in the Computer tab first; then wait again")
		}
		if resp.GetTruncated() {
			// The text can be on the part that nobody read.
			e = e.WithHint(computerIncompleteText + " Make the window smaller, or wait for an element with `--text`.")
		}
		return nil, e
	}
	return computerWaitResult{
		TabID:             cc.tabID,
		SessionGeneration: resp.GetSessionGeneration(),
		Condition:         condition,
		Window:            computerFocusView(resp.GetFocusedWindow()),
		Matched:           true,
	}, nil
}

// computerWaitRequest returns the request, and the word of its condition in the output.
func computerWaitRequest(inv *cli.Invocation) (*leapmuxv1.WaitForComputerRequest, string, time.Duration, error) {
	var given []string
	for _, name := range computerWaitConditionFlags {
		if inv.Changed(name) {
			given = append(given, name)
		}
	}
	switch len(given) {
	case 0:
		return nil, "", 0, cli.Usagef("give the condition to wait for").
			WithHint("pass one of --%s", strings.Join(computerWaitConditionFlags, ", --"))
	case 1:
	default:
		return nil, "", 0, cli.Usagef("--%s exclude each other; give one condition", strings.Join(given, " and --"))
	}

	timeout, err := browserDurationFlag(inv, "timeout", computerMaxWaitTimeout)
	if err != nil {
		return nil, "", 0, err
	}
	req := &leapmuxv1.WaitForComputerRequest{TimeoutMs: uint32(timeout.Milliseconds())}
	name := given[0]
	req.Focused = boolFlag(inv, "focused")
	if req.Focused && name != "window" && name != "app" {
		return nil, "", 0, cli.Usagef("--focused needs --app or --window")
	}
	switch name {
	case "agent-control":
		if !boolFlag(inv, name) {
			return nil, "", 0, cli.Usagef("--agent-control=false states no condition")
		}
		req.Condition = &leapmuxv1.WaitForComputerRequest_AgentControl{AgentControl: &emptypb.Empty{}}
	case "delay-ms":
		delay, err := nonNegativeIntFlag(inv, name)
		if err != nil {
			return nil, "", 0, err
		}
		if uint32(delay) > req.GetTimeoutMs() {
			return nil, "", 0, cli.Usagef("--delay-ms %d is longer than the --timeout of %s, so the wait cannot succeed", delay, timeout).
				WithHint("give a longer --timeout, at most %s", computerMaxWaitTimeout)
		}
		req.Condition = &leapmuxv1.WaitForComputerRequest_DelayMs{DelayMs: uint32(delay)}
	default:
		value := strings.TrimSpace(stringFlag(inv, name))
		if value == "" {
			return nil, "", 0, cli.Usagef("--%s is empty", name)
		}
		setComputerWaitText(req, name, value)
	}
	return req, strings.ReplaceAll(name, "-", "_"), timeout, nil
}

// setComputerWaitText sets the condition of a flag that takes a text.
func setComputerWaitText(req *leapmuxv1.WaitForComputerRequest, flag, text string) {
	switch flag {
	case "text":
		req.Condition = &leapmuxv1.WaitForComputerRequest_Text{Text: text}
	case "text-gone":
		req.Condition = &leapmuxv1.WaitForComputerRequest_TextGone{TextGone: text}
	case "ocr":
		req.Condition = &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: text}
	case "app":
		req.Condition = &leapmuxv1.WaitForComputerRequest_App{App: text}
	case "window":
		req.Condition = &leapmuxv1.WaitForComputerRequest_Window{Window: text}
	}
}
