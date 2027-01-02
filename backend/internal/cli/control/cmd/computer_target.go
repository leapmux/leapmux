package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

func addComputerNameFlags(fs *pflag.FlagSet, prefix string) {
	fs.String(prefix+"name", "", "select a visible control by label, preferring an exact match")
	fs.String(prefix+"role", "", "restrict the label to this accessibility role, as in find")
}

// Check the target count while planning a batch. The labels themselves can change at each step.
func validateComputerTargets(cmd *cobra.Command, args []string) error {
	fs := cmd.Flags()
	prefixes := []string{""}
	if cmd.Name() == "drag" {
		prefixes = []string{"from-", "to-"}
	}
	remaining := len(prefixes)
	for _, p := range prefixes {
		if fs.Changed(p+"role") && !fs.Changed(p+"name") {
			return cli.Usagef("--%srole needs --%sname", p, p)
		}
		if fs.Changed(p + "name") {
			remaining--
		}
		for _, key := range []string{p + "name", p + "role"} {
			if fs.Changed(key) && strings.TrimSpace(fs.Lookup(key).Value.String()) == "" {
				return cli.Usagef("--%s is empty", key)
			}
		}
	}
	switch cmd.Name() {
	case "scroll":
		if remaining == 0 && fs.Changed("at") {
			return cli.Usagef("give --at or --name only once")
		}
		return nil
	case "fill":
		stdin, _ := fs.GetBool("stdin")
		if !stdin {
			remaining++
		}
	}
	if len(args) != remaining {
		return cli.Usagef("give each target once, by position, ref or name, and give fill its text or --stdin")
	}
	return nil
}

// Resolve both drag endpoints in one session generation. The native action checks their
// live positions and the focus guards immediately before input.
func (c *computerCall) resolveTargets(inv *cli.Invocation, generation uint64) (*cli.Invocation, uint64, error) {
	prefixes := []string{""}
	if inv.Command.Name() == "drag" {
		prefixes = []string{"from-", "to-"}
	}
	resolved := *inv
	resolved.Args = nil
	rest := inv.Args
	for _, p := range prefixes {
		if !inv.Changed(p + "name") {
			resolved.Args = append(resolved.Args, rest[0])
			rest = rest[1:]
			continue
		}
		q := &leapmuxv1.ComputerFindQuery{Text: strings.TrimSpace(stringFlag(inv, p+"name")), Role: strings.TrimSpace(stringFlag(inv, p+"role")), ByName: true, Limit: 100}
		result, err := c.inspect(&leapmuxv1.InspectComputerRequest{ExpectedSessionGeneration: generation, Query: &leapmuxv1.InspectComputerRequest_Find{Find: q}})
		if err != nil {
			return nil, 0, err
		}
		generation = result.GetSessionGeneration()
		if generation == 0 || result.GetFind() == nil {
			return nil, 0, missingComputerResult("the matching elements and their generation")
		}
		match, err := c.chooseTarget(generation, q, result.GetFind())
		if err != nil {
			return nil, 0, err
		}
		resolved.Args = append(resolved.Args, match)
	}
	resolved.Args = append(resolved.Args, rest...)
	return &resolved, generation, nil
}

func (c *computerCall) chooseTarget(gen uint64, q *leapmuxv1.ComputerFindQuery, found *leapmuxv1.ComputerSnapshot) (string, error) {
	matches := found.GetElements()
	var exact []*leapmuxv1.ComputerElement
	for _, el := range matches {
		if strings.EqualFold(el.GetName(), q.GetText()) {
			exact = append(exact, el)
		}
	}
	if len(exact) > 0 {
		matches = exact
	}
	if len(matches) == 1 && !found.GetTruncated() && found.GetNotice() == "" {
		return parseComputerRef(matches[0].GetRefId())
	}
	failure := cli.Newf(cli.CodeAmbiguousTarget, "Several visible controls match. Choose a ref.")
	if found.GetTruncated() || found.GetNotice() != "" {
		failure = cli.Newf(cli.CodeNotFound, "The search is incomplete. Search again or choose a visible ref.")
		if found.GetNotice() != "" {
			failure = failure.WithHint("%s", found.GetNotice())
		}
	} else if len(matches) == 0 {
		failure = cli.Newf(cli.CodeNotFound, "No visible control matches. Try find with part of the label.")
		// Show nearby labels, never the contents of an input.
		words := strings.Fields(strings.ToLower(q.GetText()))
		if len(words) > 0 {
			prefix := []rune(words[0])
			prefix = prefix[:min(3, len(prefix))]
			suggestions, err := c.inspect(&leapmuxv1.InspectComputerRequest{ExpectedSessionGeneration: gen, Query: &leapmuxv1.InspectComputerRequest_Find{Find: &leapmuxv1.ComputerFindQuery{Text: string(prefix), ByName: true, Limit: 5}}})
			if err != nil {
				return "", err
			}
			matches = suggestions.GetFind().GetElements()
		}
	}
	if len(matches) > 0 {
		windows, err := c.inspect(&leapmuxv1.InspectComputerRequest{ExpectedSessionGeneration: gen, Query: &leapmuxv1.InspectComputerRequest_Windows{Windows: &emptypb.Empty{}}})
		if err != nil {
			return "", err
		}
		var title string
		for _, w := range windows.GetWindows().GetWindows() {
			if w.GetFocused() {
				title = w.GetTitle()
				break
			}
		}
		for _, el := range matches {
			b := el.GetBounds()
			failure.Candidates = append(failure.Candidates, cli.Candidate{ID: el.GetRefId(), Kind: el.GetRole(), Title: fmt.Sprintf("%q (%.0f,%.0f %.0fx%.0f) %q %q", el.GetName(), b.GetX(), b.GetY(), b.GetWidth(), b.GetHeight(), el.GetAppName(), title)})
		}
	}
	return "", failure
}
