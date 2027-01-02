package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
)

var computerBatchExample = cli.Example{
	Comment: "In the Notepad Save As dialog, replace e2 and e3 with the file name and Save refs.",
	Command: `printf '%s\n' 'fill e2 "C:\\Work\\Receipt.txt"' 'click e3' 'wait --window Receipt' | leapmux computer run --expect-app "Notepad"`,
}

func newComputerRunLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "run",
		Short: "Run computer commands from standard input, one per line, until one fails",
		Long: `Run computer commands from standard input, one per line, until one fails.

Each line is a computer command without "leapmux computer", using full command
names such as "click e1". Empty lines and lines starting with "#" are skipped.
Every line is validated before the first line runs. Execution stops at the
first failing line and exits with that line's exit code.`,
		Mutates: true,
		Examples: []cli.Example{
			computerBatchExample,
			{Comment: "Run a sequence of steps and stop immediately on failure.", Command: `printf '%s\n' 'click e1' 'wait --text "Saved"' | leapmux computer run`},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			fs.String(computerExpectAppFlag, "", "apply --expect-app to every action line that does not set its own")
			fs.String(computerExpectWindowFlag, "", "apply --expect-window to every action line that does not set its own")
		},
		Run: runComputerRun,
	})
}

func runComputerRun(inv *cli.Invocation) (any, error) {
	inherited, err := computerRunInheritedFlags(inv)
	if err != nil {
		return nil, err
	}
	data, err := readStdinGuarded(inv.Stdin)
	if err != nil {
		return nil, err
	}
	lines, err := parseBrowserScript(string(data))
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, cli.Usagef("standard input holds no computer command").
			WithHint("give one command per line, such as: click e1")
	}
	steps, err := planComputerSteps(inv, lines, inherited)
	if err != nil {
		return nil, err
	}
	pool := newBrowserRunPool(inv.Context)
	defer pool.Close()
	stepCtx := context.WithValue(inv.Context, browserRunPoolKey{}, pool)
	for _, step := range steps {
		code := cli.Execute(stepCtx, newComputerRunRoot(), step.args, strings.NewReader(""), inv.Printer.Out, inv.Printer.Err)
		if step.invalidatesTabs {
			pool.invalidateLocatedTabs()
		}
		if code != cli.ExitOK {
			_ = inv.Printer.Notice("run stopped at line %d", step.line)
			return nil, &cli.ExitStatus{Code: code}
		}
	}
	return nil, nil
}

func newComputerRunRoot() *cobra.Command {
	root := cli.Group("leapmux", "")
	cli.SetStateClassifier(root, leapmuxStateClassifier)
	compCmd := newComputerCommand()
	root.AddCommand(compCmd)
	attachControlPersistentFlags(root)
	configureTargetArguments(compCmd)
	return root
}

func computerRunInheritedFlags(inv *cli.Invocation) ([]browserInheritedFlag, error) {
	expectApp, err := computerExpectFlag(inv, computerExpectAppFlag)
	if err != nil {
		return nil, err
	}
	expectWindow, err := computerExpectFlag(inv, computerExpectWindowFlag)
	if err != nil {
		return nil, err
	}
	var out []browserInheritedFlag
	if tab := computerTabInput(inv); tab != "" {
		out = append(out, browserInheritedFlag{computerTabFlag, tab})
	}
	if expectApp != "" {
		out = append(out, browserInheritedFlag{computerExpectAppFlag, expectApp})
	}
	if expectWindow != "" {
		out = append(out, browserInheritedFlag{computerExpectWindowFlag, expectWindow})
	}
	if worker, changed := explicitWorkerFlag(inv.Command); changed {
		out = append(out, browserInheritedFlag{workerFlag, worker})
	}
	return out, nil
}

func planComputerSteps(inv *cli.Invocation, lines []browserScriptLine, inherited []browserInheritedFlag) ([]browserStep, error) {
	forwarded := forwardedRootFlags(inv)
	quiet := inv.Printer != nil && inv.Printer.Format == cli.FormatQuiet
	group := newComputerCommand()
	steps := make([]browserStep, 0, len(lines))
	for _, line := range lines {
		args, invalidatesTabs, err := planComputerStep(group, line, inherited, quiet)
		if err != nil {
			return nil, err
		}
		steps = append(steps, browserStep{
			line:            line.number,
			invalidatesTabs: invalidatesTabs,
			args:            slices.Concat(forwarded, []string{"computer"}, args),
		})
	}
	return steps, nil
}

func planComputerStep(group *cobra.Command, line browserScriptLine, inherited []browserInheritedFlag, quiet bool) ([]string, bool, error) {
	fail := func(format string, args ...any) *cli.Error {
		return cli.Usagef("line %d: %s", line.number, fmt.Sprintf(format, args...))
	}
	if len(line.words) == 0 || strings.HasPrefix(line.words[0], "-") {
		return nil, false, fail("start the line with a computer command, such as click")
	}
	leaf, rest, err := group.Find(line.words)
	if err != nil || leaf == group || !leaf.Runnable() {
		// The line can hold secret text, so the error does not repeat it.
		return nil, false, fail("the line does not start with a computer command; give its full name").
			WithHint(`list the computer commands with "leapmux computer --help"`)
	}
	if leaf.Parent() == group && leaf.Name() == "run" {
		return nil, false, fail("run cannot run itself")
	}
	defer resetParsedFlags(leaf.Flags())
	rest = cli.SeparateSignedArgs(leaf, rest)
	if err := leaf.ParseFlags(rest); err != nil {
		return nil, false, fail("%s", cli.FlagErrorMessage(leaf, err)).
			WithHint("put output flags such as --json on run, not on a line").
			WithHint(`a value that starts with "-" goes after "--", as in: type -- -v`)
	}
	if quiet && cli.IsQuietUnsupported(leaf) {
		return nil, false, fail("--quiet does not apply to %s", leaf.CommandPath()).
			WithHint("use --json, or the text form")
	}
	if flag := leaf.Flags().Lookup("stdin"); flag != nil && flag.Changed {
		return nil, false, fail("--stdin does not work inside run, which reads standard input itself")
	}
	if err := leaf.ValidateArgs(leaf.Flags().Args()); err != nil {
		if usage, ok := errors.AsType[*cli.Error](err); ok {
			return nil, false, fail("%s", usage.Message)
		}
		return nil, false, fail("%v", err)
	}
	words := strings.Fields(leaf.CommandPath())[1:]
	invalidatesTabs := leaf.Parent() == group && (leaf.Name() == "open" || leaf.Name() == "close")
	for _, f := range inherited {
		flag := leaf.Flags().Lookup(f.name)
		if flag == nil || flag.Changed {
			continue
		}
		words = append(words, "--"+f.name, f.value)
	}
	return append(words, rest...), invalidatesTabs, nil
}
