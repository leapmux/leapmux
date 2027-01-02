package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/tunnel"
)

func newBrowserRunLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "run",
		Short: "Run browser commands from standard input, one per line, until one fails",
		Long: `Run browser commands from standard input, one per line, until one fails.

Each line is a browser command without "leapmux browser", with full command
names, such as: click e5. A line splits into words as a POSIX shell splits a
command, with no expansion: single and double quotes group words, and a
backslash escapes the next character. run skips an empty line and a line that
starts with "#".

run checks every line before it runs the first one. It refuses the whole input
when a line does not split, gives no browser command, or has a flag or an
argument that the command does not take. Then it runs the lines in order,
prints the result of each one, stops at the first line that fails, and exits
with the code of that line.

Output flags such as --json go on run, not on a line. --tab, --page,
and an explicit --worker on run apply to each line that
takes them and does not give its own. A required positional argument overrides
a batch default with the same name.`,
		Mutates: true,
		Examples: []cli.Example{
			{Comment: "Fill a form, submit it, and wait for the result in one call.", Command: `printf '%s\n' 'fill e3 "Ada Lovelace"' 'click e5' 'wait --text Saved' | leapmux browser run`},
		},
		Flags: addBrowserTargetFlags,
		Run:   runBrowserRun,
	})
}

// browserInheritedFlag is a flag of `run` that each line which takes the flag
// and does not give its own receives.
type browserInheritedFlag struct {
	name  string
	value string
}

// browserScriptLine is one command line of the input of `run`.
type browserScriptLine struct {
	// number is the 1-based line number in the input.
	number int
	words  []string
}

// browserStep is one line of `run` that is ready to execute: its line number,
// whether it may create or remove tabs, and the whole command line that
// cli.Execute receives.
type browserStep struct {
	line            int
	invalidatesTabs bool
	args            []string
}

type browserRunPoolKey struct{}

// browserRunPool keeps one Hub/IPC client, one located-tab cache, and one E2EE
// tunnel channel per Worker across all lines of a `browser run` batch.
// Individual steps keep their own RPC deadline contexts while pooled channels
// stay attached to lifeCtx so one step's deadline never tears down the pool.
type browserRunPool struct {
	mu       sync.Mutex
	lifeCtx  context.Context
	cancel   context.CancelFunc
	peer     control.Peer
	located  *locatedTabCache
	cleanups []func()
	channels map[string]*tunnel.Channel
}

func newBrowserRunPool(parent context.Context) *browserRunPool {
	lifeCtx, cancel := context.WithCancel(parent)
	return &browserRunPool{
		lifeCtx:  lifeCtx,
		cancel:   cancel,
		located:  newLocatedTabCache(),
		channels: make(map[string]*tunnel.Channel),
	}
}

func browserRunPoolFromContext(ctx context.Context) *browserRunPool {
	if ctx == nil {
		return nil
	}
	pool, _ := ctx.Value(browserRunPoolKey{}).(*browserRunPool)
	return pool
}

func (p *browserRunPool) Close() {
	p.mu.Lock()
	channels := p.channels
	p.channels = nil
	cleanups := p.cleanups
	p.cleanups = nil
	p.mu.Unlock()
	for _, ch := range channels {
		ch.Close()
	}
	p.cancel()
	for _, cleanup := range slices.Backward(cleanups) {
		cleanup()
	}
}

func (p *browserRunPool) invalidateLocatedTabs() {
	p.located.mu.Lock()
	clear(p.located.byID)
	p.located.allTabsLoaded = false
	p.located.allTabs = nil
	clear(p.located.tabDetails)
	clear(p.located.tabDetailsQueried)
	p.located.mu.Unlock()
}

func (p *browserRunPool) channel(openCtx context.Context, hub *control.HubClient, workerID string) (*tunnel.Channel, error) {
	p.mu.Lock()
	if ch, ok := p.channels[workerID]; ok {
		if !ch.Closed() {
			p.mu.Unlock()
			return ch, nil
		}
		delete(p.channels, workerID)
	}
	p.mu.Unlock()

	ch, err := openHubE2EEChannel(openCtx, p.lifeCtx, hub, workerID)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.channels == nil {
		p.mu.Unlock()
		ch.Close()
		return nil, context.Canceled
	}
	if existing, ok := p.channels[workerID]; ok && !existing.Closed() {
		p.mu.Unlock()
		ch.Close()
		return existing, nil
	}
	p.channels[workerID] = ch
	p.mu.Unlock()
	return ch, nil
}

func (p *browserRunPool) evictChannel(workerID string, ch *tunnel.Channel) {
	p.mu.Lock()
	if p.channels != nil && p.channels[workerID] == ch {
		delete(p.channels, workerID)
	}
	p.mu.Unlock()
	if ch != nil {
		ch.Close()
	}
}

func runBrowserRun(inv *cli.Invocation) (any, error) {
	inherited, err := browserRunInheritedFlags(inv)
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
		return nil, cli.Usagef("standard input holds no browser command").
			WithHint("give one command per line, such as: click e5")
	}
	steps, err := planBrowserSteps(inv, lines, inherited)
	if err != nil {
		return nil, err
	}
	pool := newBrowserRunPool(inv.Context)
	defer pool.Close()
	stepCtx := context.WithValue(inv.Context, browserRunPoolKey{}, pool)
	for _, step := range steps {
		// Each line runs on a fresh browser-only command tree so flag values do
		// not leak across lines without constructing unrelated control groups.
		// The line gets an empty standard input: run read its own, and
		// planBrowserStep refuses --stdin.
		code := cli.Execute(stepCtx, newBrowserRunRoot(), step.args, strings.NewReader(""), inv.Printer.Out, inv.Printer.Err)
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

// newBrowserRunRoot builds a minimal command tree holding only the browser
// group and the control root's persistent flags.
func newBrowserRunRoot() *cobra.Command {
	root := cli.Group("leapmux", "")
	cli.SetStateClassifier(root, leapmuxStateClassifier)
	browserCmd := newBrowserCommand()
	root.AddCommand(browserCmd)
	attachControlPersistentFlags(root)
	configureTargetArguments(browserCmd)
	return root
}

// parseBrowserScript splits the input of `run` into command lines. It skips
// an empty line and a line that starts with "#", and refuses the whole input
// when a line does not split.
func parseBrowserScript(text string) ([]browserScriptLine, error) {
	var out []browserScriptLine
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		words, err := splitShellWords(line)
		if err != nil {
			return nil, cli.Usagef("line %d: %v", i+1, err).
				WithHint("run runs no line while one does not split; close the quote, or escape the character")
		}
		out = append(out, browserScriptLine{number: i + 1, words: words})
	}
	return out, nil
}

// splitShellWords splits line into words as a POSIX shell splits a command,
// with no expansion. A space or a tab ends a word outside quotes. Single
// quotes keep every character. Double quotes keep every character, except
// that a backslash escapes ", \, $, and `. Outside quotes, a backslash escapes
// the next character. Quoted parts of one word join, and "" is an empty word.
// "$", "~", and "*" stay as they are.
func splitShellWords(line string) ([]string, error) {
	var (
		words  []string
		word   strings.Builder
		inWord bool
		quote  byte
	)
	// The quotes, the backslash, and the separators are ASCII, and no byte of
	// a multi-byte UTF-8 sequence is ASCII, so a byte loop keeps UTF-8 whole.
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch quote {
		case '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		case '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(line) && strings.IndexByte("\"\\$`", line[i+1]) >= 0:
				i++
				word.WriteByte(line[i])
			default:
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			inWord = true
		case '\\':
			if i+1 >= len(line) {
				return nil, errors.New("the line ends with a backslash, which escapes nothing")
			}
			i++
			word.WriteByte(line[i])
			inWord = true
		case ' ', '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("a %c quote is not closed", quote)
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// browserRunInheritedFlags reads the flags of `run` that its lines inherit:
// --tab, --page, and --worker, each when run gives it.
// Only an explicit --worker passes on: each line reads the default from the
// environment itself. It checks them before any line runs, so a value that a
// line would refuse stops the whole input.
func browserRunInheritedFlags(inv *cli.Invocation) ([]browserInheritedFlag, error) {
	pageID, err := browserPageID(inv)
	if err != nil {
		return nil, err
	}
	var out []browserInheritedFlag
	if tab := browserTabInput(inv); tab != "" {
		out = append(out, browserInheritedFlag{browserTabFlag, tab})
	}
	if pageID != "" {
		out = append(out, browserInheritedFlag{browserPageFlag, pageID})
	}
	if worker, changed := explicitWorkerFlag(inv.Command); changed {
		out = append(out, browserInheritedFlag{workerFlag, worker})
	}
	return out, nil
}

// planBrowserSteps checks every line of `run` and builds its command line,
// before any line runs.
func planBrowserSteps(inv *cli.Invocation, lines []browserScriptLine, inherited []browserInheritedFlag) ([]browserStep, error) {
	forwarded := forwardedRootFlags(inv)
	quiet := inv.Printer != nil && inv.Printer.Format == cli.FormatQuiet
	group := newBrowserCommand()
	steps := make([]browserStep, 0, len(lines))
	for _, line := range lines {
		args, invalidatesTabs, err := planBrowserStep(group, line, inherited, quiet)
		if err != nil {
			return nil, err
		}
		steps = append(steps, browserStep{
			line:            line.number,
			invalidatesTabs: invalidatesTabs,
			args:            slices.Concat(forwarded, []string{"browser"}, args),
		})
	}
	return steps, nil
}

// planBrowserStep checks one line against the browser leaf that it gives, and
// returns the line's words after "leapmux browser": the leaf's full path, each
// inherited flag that the leaf takes and the line does not give, and the rest
// of the line. A required positional argument supplies its own value, so it
// takes precedence over the inherited flag with the same name.
//
// It reuses group across lines and resets any flags that ParseFlags modified on
// the matched leaf before returning. The line resolves by full names and
// aliases, as cobra's Find does; an abbreviation fails the check.
func planBrowserStep(group *cobra.Command, line browserScriptLine, inherited []browserInheritedFlag, quiet bool) ([]string, bool, error) {
	fail := func(format string, args ...any) *cli.Error {
		return cli.Usagef("line %d: %s", line.number, fmt.Sprintf(format, args...))
	}
	if len(line.words) == 0 || strings.HasPrefix(line.words[0], "-") {
		return nil, false, fail("start the line with a browser command, such as click")
	}
	leaf, rest, err := group.Find(line.words)
	if err != nil || leaf == group || !leaf.Runnable() {
		// The line can hold secret text, so the error does not repeat it.
		return nil, false, fail("the line does not start with a browser command; give its full name").
			WithHint(`list the browser commands with "leapmux browser --help"`)
	}
	if leaf.Parent() == group && leaf.Name() == "run" {
		return nil, false, fail("run cannot run itself")
	}
	defer resetParsedFlags(leaf.Flags())
	if err := leaf.ParseFlags(rest); err != nil {
		return nil, false, fail("%s", cli.FlagErrorMessage(leaf, err)).
			WithHint("put output flags such as --json on run, not on a line")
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
	argSpecs := cli.ParseArgSpecs(leaf.Use)
	skipTargetFlags := leaf.Parent() == group && leaf.Name() == "open" && browserOpenCreatesNewTab(leaf)
	invalidatesTabs := leaf.Parent() == group && (leaf.Name() == "open" || leaf.Name() == "close")
	for _, f := range inherited {
		if skipTargetFlags && (f.name == browserTabFlag || f.name == browserPageFlag) {
			continue
		}
		flag := leaf.Flags().Lookup(f.name)
		hasRequiredArg := slices.ContainsFunc(argSpecs, func(spec cli.ArgSpec) bool {
			return spec.Required && spec.Name == f.name
		})
		if flag != nil && !flag.Changed && !hasRequiredArg {
			words = append(words, "--"+f.name+"="+f.value)
		}
	}
	return append(words, rest...), invalidatesTabs, nil
}

// browserOpenCreatesNewTab reports whether a parsed `browser open` leaf sets
// any flag that creates a new browser tab, which excludes --tab and --page.
func browserOpenCreatesNewTab(leaf *cobra.Command) bool {
	if flag := leaf.Flags().Lookup("new"); flag != nil && flag.Changed && flag.Value.String() == "true" {
		return true
	}
	for _, name := range newBrowserTabFlags {
		if flag := leaf.Flags().Lookup(name); flag != nil && flag.Changed {
			return true
		}
	}
	return false
}

// resetParsedFlags restores every flag modified during ParseFlags back to its
// default value so the same command tree can pre-validate subsequent lines.
func resetParsedFlags(fs *pflag.FlagSet) {
	fs.Visit(func(f *pflag.Flag) {
		if list, ok := f.Value.(pflag.SliceValue); ok {
			_ = list.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
}

var controlRootPersistentFlagNames = sync.OnceValue(func() map[string]bool {
	root := cli.Group("leapmux", "")
	attachControlPersistentFlags(root)
	names := map[string]bool{}
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		names[f.Name] = true
	})
	return names
})

// forwardedRootFlags returns the flags of the whole tree that the run
// invocation sets, such as --json or --hub, in the form that each line
// receives. A flag that the control tree does not declare stays behind: a line
// runs on that tree.
func forwardedRootFlags(inv *cli.Invocation) []string {
	known := controlRootPersistentFlagNames()
	var out []string
	inv.Command.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Changed || !known[f.Name] {
			return
		}
		if list, ok := f.Value.(pflag.SliceValue); ok {
			for _, value := range list.GetSlice() {
				out = append(out, "--"+f.Name+"="+value)
			}
			return
		}
		out = append(out, "--"+f.Name+"="+f.Value.String())
	})
	return out
}
