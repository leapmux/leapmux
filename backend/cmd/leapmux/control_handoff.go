package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// controlHandoffMarker marks a process that a hand-off started, so that the
// process never hands the command off again. A target that leads back to a
// `leapmux` with the hand-off, such as a script that runs `leapmux` from PATH,
// would otherwise start one process after another. The prefix makes
// controlenv.Apply strip the marker from each process that a Worker spawns.
const controlHandoffMarker = controlenv.VariablePrefix + "CLI_HANDOFF"

// controlHandoffOptOutEnv disables handing off control commands to the
// Worker's CLI when set to any non-empty value.
const controlHandoffOptOutEnv = "LEAPMUX_NO_CONTROL_HANDOFF"

// controlHandoff hands a control command that runs inside a LeapMux tab to the
// CLI of the Worker that started the tab.
//
// That CLI speaks the Worker's protocol, and another `leapmux` may not: the
// two come from separate releases when the user installed a `leapmux` of
// another version. The Worker puts the directory of its own CLI first on PATH,
// but a login shell's profile can move another `leapmux` before it. macOS
// path_helper does so for /usr/local/bin in every zsh login shell. The hand-off
// makes a control command reach the Worker's CLI anyway.
//
// It hands off any top-level command not marked local-only via cli.MarkLocalOnly
// (in any spelling that the CLI accepts), `help <command> ...`, shell completion
// of it, and unknown top-level command tokens or unknown leading flags so a
// newer Worker CLI handles commands and global flags added after this binary.
// Every local-only command describes or acts on the binary that the user ran,
// and stays with it: `leapmux daemon worker run` inside a tab starts the Worker
// that the user chose, `leapmux version` reports the binary that runs, and
// `leapmux commands` lists its commands.
type controlHandoff struct {
	// environ is the environment of this process. A target inherits it.
	environ []string
	// executable returns the path of the running executable. When it fails,
	// the hand-off cannot tell the two executables apart, so it hands the
	// command off, and the marker stops a second hand-off.
	executable func() (string, error)
	// exec runs target with argv and env in place of this process. It returns
	// only when target does not take over the process: on Unix after a failure
	// to run it, and on Windows with the exit code of target or a failure to
	// start it.
	exec func(target string, argv, env []string) (int, error)
	// root returns the root command tree used to classify args. When nil, a
	// fresh tree is built on demand.
	root func() *cobra.Command
	// stderr receives the warning of a hand-off that cannot run.
	stderr io.Writer
}

// handOffControlCommand runs the hand-off of args with the environment and
// the executable of this process. It returns the exit code of the process and
// true when the Worker's CLI ran the command. Otherwise it returns false, and
// this process runs the command.
func handOffControlCommand(args []string, root func() *cobra.Command) (int, bool) {
	code, handled := controlHandoff{
		environ:    os.Environ(),
		executable: os.Executable,
		exec:       execControlCLI,
		root:       root,
		stderr:     os.Stderr,
	}.run(args)
	// The marker served this process. A process that this one starts, such as
	// a command that a control command runs, decides for itself.
	if err := os.Unsetenv(controlHandoffMarker); err != nil {
		_ = (&cli.Printer{Err: os.Stderr}).Notice("warning: cannot clear %s: %v", controlHandoffMarker, err)
	}
	return code, handled
}

// run hands args off and returns the exit code and true, or returns false
// when this process must run the command itself. It reads the variables
// first, then compares the target against this executable, so a command
// outside a tab or already running the Worker's own CLI builds no command tree.
func (h controlHandoff) run(args []string) (int, bool) {
	if h.getenv(controlHandoffOptOutEnv) != "" || h.getenv(controlHandoffMarker) != "" || h.getenv(controlenv.SocketVariable) == "" || h.getenv(controlenv.TokenVariable) == "" {
		return 0, false
	}
	target := h.getenv(controlenv.CLIVariable)
	if target == "" {
		return 0, false
	}
	info, statErr := statControlCLI(target)
	if statErr == nil && h.isSelf(info) {
		return 0, false
	}
	if !h.actsOnControl(args) {
		return 0, false
	}
	if statErr != nil {
		h.warn(statErr)
		return 0, false
	}
	argv := append([]string{target}, args...)
	// PinEnv, not append: the target reads the first entry of a name, and an
	// empty marker that this process inherited would come first.
	env := envutil.PinEnv(h.environ, controlHandoffMarker+"=1")
	code, err := h.exec(target, argv, env)
	if err != nil {
		h.warn(fmt.Errorf("the Worker's CLI %s did not start: %w", target, err))
		return 0, false
	}
	return code, true
}

// getenv returns the value of name in h.environ, as os.Getenv and the C
// library read an environment: the first entry wins, and Windows ignores the
// case of the name.
func (h controlHandoff) getenv(name string) string {
	for _, entry := range h.environ {
		key, value, ok := strings.Cut(entry, "=")
		if ok && (key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}

// isSelf reports whether target, whose information is info, is the running
// executable. The comparison reads file identity, so the path itself, a hard
// link and a symbolic link all count as the running executable. It answers
// false when it cannot read the running executable.
func (h controlHandoff) isSelf(info fs.FileInfo) bool {
	path, err := h.executable()
	if err != nil {
		return false
	}
	self, err := os.Stat(path)
	return err == nil && os.SameFile(self, info)
}

// warn states on stderr why the hand-off cannot run, and that this process
// runs the command instead.
func (h controlHandoff) warn(err error) {
	_ = (&cli.Printer{Err: h.stderr}).Notice("warning: %v. This leapmux runs the command, and its version can differ from the Worker's.", err)
}

// actsOnControl reports whether args act on a control command (see
// controlHandoff).
//
// Inside a LeapMux tab, local-only commands (marked via cli.MarkLocalOnly),
// empty invocations, "--", bare root flags (--help, --version, -h, -v), and
// ambiguous prefixes that match at least one local-only command stay with
// this binary. Known non-local control commands, unknown top-level command
// tokens, and unknown leading flags hand off to the Worker's CLI so a newer
// Worker can serve commands or global flags added after this binary.
func (h controlHandoff) actsOnControl(args []string) bool {
	var root *cobra.Command
	if h.root != nil {
		root = h.root()
	} else {
		root = newRootCommand(defaultCLIRunners())
	}
	root.InitDefaultHelpCmd()
	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()

	start, end := 0, len(args)
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		start, end = 1, len(args)-1
		if start >= end {
			return false
		}
	}
	return walkControlHandoff(root, args[start:end], true, false, nil)
}

// walkControlHandoff walks cmd along args using declarative command metadata
// (cli.IsLocalOnly and cli.LocalUnlessFlags) at any command depth. Leading
// persistent flags seen before a conditional subcommand are carried in
// seenFlags so `leapmux --ssh host skill list` hands off identically to
// `leapmux skill list --ssh host`.
func walkControlHandoff(cmd *cobra.Command, args []string, isRoot, inHelp bool, seenFlags []string) bool {
	flagsOf := cmd
	sawHelpFlag := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return !isRoot
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			consumesNext, known, flagNames := scanRootFlagNames(flagsOf, a)
			if !known {
				return true
			}
			if len(flagNames) > 0 {
				seenFlags = append(seenFlags, flagNames...)
			}
			if isHelpFlagToken(flagsOf, a) {
				sawHelpFlag = true
			}
			if consumesNext {
				i++
			}
			continue
		}
		if a == "" {
			return false
		}
		matched, matches := matchSubcommands(cmd, a)
		if matched != nil {
			if isRoot && !inHelp && matched.Name() == "help" {
				inHelp = true
				flagsOf = matched
				continue
			}
			if cli.IsLocalOnly(matched) {
				return false
			}
			if condFlags := cli.LocalUnlessFlags(matched); len(condFlags) > 0 {
				if inHelp {
					return false
				}
				return walkConditionalHandoff(matched, args[i+1:], condFlags, seenFlags)
			}
			if hasSubtreeHandoffRules(matched) {
				return walkControlHandoff(matched, args[i+1:], false, inHelp, seenFlags)
			}
			return true
		}
		if len(matches) == 0 {
			return true
		}
		for _, m := range matches {
			if cli.IsLocalOnly(m) || len(cli.LocalUnlessFlags(m)) > 0 {
				return false
			}
		}
		return true
	}
	if isRoot || sawHelpFlag || inHelp {
		return false
	}
	return true
}

// hasSubtreeHandoffRules reports whether any descendant of cmd declares
// local-only or conditional-handoff metadata.
func hasSubtreeHandoffRules(cmd *cobra.Command) bool {
	for _, child := range cmd.Commands() {
		if cli.IsLocalOnly(child) || len(cli.LocalUnlessFlags(child)) > 0 || hasSubtreeHandoffRules(child) {
			return true
		}
	}
	return false
}

func anyFlagIn(seen, target []string) bool {
	for _, name := range seen {
		if slices.Contains(target, name) {
			return true
		}
	}
	return false
}

// walkConditionalHandoff resolves a command marked with
// cli.MarkLocalUnlessFlags. The invocation stays local unless one of
// unlessFlags appears before "--" (either as a leading persistent flag in
// seenFlags or inside rest) and the resolved (or ambiguous) subcommand is
// not marked local-only via cli.MarkLocalOnly.
func walkConditionalHandoff(cmd *cobra.Command, rest []string, unlessFlags []string, seenFlags []string) bool {
	cur := cmd
	canDescend := cur.HasSubCommands()
	activeUnless := unlessFlags
	matchedUnless := anyFlagIn(seenFlags, activeUnless)
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			consumesNext, hitUnless := scanConditionalFlag(cur, tok, activeUnless)
			if hitUnless {
				matchedUnless = true
			}
			if consumesNext {
				i++
			}
			continue
		}
		if tok == "" {
			return false
		}
		if !canDescend {
			continue
		}
		matched, matches := matchSubcommands(cur, tok)
		if matched != nil {
			if cli.IsLocalOnly(matched) {
				return false
			}
			if extra := cli.LocalUnlessFlags(matched); len(extra) > 0 {
				activeUnless = append(slices.Clone(activeUnless), extra...)
				if anyFlagIn(seenFlags, extra) {
					matchedUnless = true
				}
			}
			cur = matched
			canDescend = cur.HasSubCommands()
			continue
		}
		if slices.ContainsFunc(matches, cli.IsLocalOnly) {
			return false
		}
		canDescend = false
	}
	return matchedUnless
}

// scanConditionalFlag checks whether tok consumes the next argument as its
// value and whether tok sets any flag listed in unlessFlags. When cur still has
// subcommands, it inspects cur and its descendants so value-bearing subcommand
// flags placed before the subcommand consume their values instead of shifting
// subcommand detection or flag scanning.
func scanConditionalFlag(cur *cobra.Command, tok string, unlessFlags []string) (consumesNext, hitUnless bool) {
	if long, ok := strings.CutPrefix(tok, "--"); ok {
		name, _, hasValue := strings.Cut(long, "=")
		hitUnless = slices.Contains(unlessFlags, name)
		consumes, known := scanSubtreeFlag(cur, tok)
		if known {
			return consumes, hitUnless
		}
		return hitUnless && !hasValue, hitUnless
	}
	cluster := strings.TrimPrefix(tok, "-")
	for i, r := range cluster {
		if r == '=' {
			return false, hitUnless
		}
		f := lookupSubtreeFlag(cur, func(fs *pflag.FlagSet) *pflag.Flag { return fs.ShorthandLookup(string(r)) })
		if f == nil {
			return false, hitUnless
		}
		if slices.Contains(unlessFlags, f.Name) {
			hitUnless = true
		}
		if f.NoOptDefVal == "" {
			return i+utf8.RuneLen(r) == len(cluster), hitUnless
		}
	}
	return false, hitUnless
}

// scanSubtreeFlag reports whether flag token tok consumes the next argument as
// its value on cmd or (when cmd is a group) any of its descendants.
func scanSubtreeFlag(cmd *cobra.Command, tok string) (consumesNext, known bool) {
	if consumesNext, known = scanRootFlag(cmd, tok); known {
		return consumesNext, true
	}
	if !cmd.HasSubCommands() {
		return false, false
	}
	for _, child := range cmd.Commands() {
		if c, ok := scanSubtreeFlag(child, tok); ok {
			if c {
				return true, true
			}
			known = true
		}
	}
	return false, known
}

func lookupSubtreeFlag(cmd *cobra.Command, lookup func(*pflag.FlagSet) *pflag.Flag) *pflag.Flag {
	cmd.InitDefaultHelpFlag()
	if f := lookupCommandFlag(cmd, lookup); f != nil {
		return f
	}
	if !cmd.HasSubCommands() {
		return nil
	}
	for _, child := range cmd.Commands() {
		if f := lookupSubtreeFlag(child, lookup); f != nil {
			return f
		}
	}
	return nil
}

// isHelpFlagToken reports whether a known flag token invokes Cobra's help flag.
func isHelpFlagToken(cmd *cobra.Command, tok string) bool {
	if long, ok := strings.CutPrefix(tok, "--"); ok {
		name, _, _ := strings.Cut(long, "=")
		return name == "help"
	}
	cluster := strings.TrimPrefix(tok, "-")
	for _, r := range cluster {
		if r == '=' {
			return false
		}
		f := lookupCommandFlag(cmd, func(fs *pflag.FlagSet) *pflag.Flag { return fs.ShorthandLookup(string(r)) })
		if f == nil {
			return false
		}
		if f.Name == "help" {
			return true
		}
		if f.NoOptDefVal == "" {
			return false
		}
	}
	return false
}

// matchSubcommands resolves token against parent's children using the same
// exact-then-prefix rule as cli.Execute. It returns a single matched command
// or all prefix candidates when zero or more than one command matched.
func matchSubcommands(parent *cobra.Command, token string) (*cobra.Command, []*cobra.Command) {
	for _, sub := range parent.Commands() {
		if sub.Name() == token || sub.HasAlias(token) {
			return sub, nil
		}
	}
	var matches []*cobra.Command
	for _, sub := range parent.Commands() {
		if !sub.IsAvailableCommand() {
			continue
		}
		if strings.HasPrefix(sub.Name(), token) || slices.ContainsFunc(sub.Aliases, func(a string) bool { return strings.HasPrefix(a, token) }) {
			matches = append(matches, sub)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, matches
}

// scanRootFlag reports whether flag token a consumes the next argument as its
// value, and whether cmd knows every flag in the token.
func scanRootFlag(cmd *cobra.Command, a string) (consumesNext, known bool) {
	c, k, _ := scanRootFlagNames(cmd, a)
	return c, k
}

// scanRootFlagNames extends scanRootFlag by returning the canonical names of
// the known flags parsed from token a.
func scanRootFlagNames(cmd *cobra.Command, a string) (consumesNext, known bool, names []string) {
	cmd.InitDefaultHelpFlag()
	if long, ok := strings.CutPrefix(a, "--"); ok {
		name, _, hasValue := strings.Cut(long, "=")
		f := lookupCommandFlag(cmd, func(fs *pflag.FlagSet) *pflag.Flag { return fs.Lookup(name) })
		if f == nil {
			return false, false, nil
		}
		return !hasValue && f.NoOptDefVal == "", true, []string{f.Name}
	}
	cluster := strings.TrimPrefix(a, "-")
	for i, r := range cluster {
		if r == '=' {
			return false, i != 0, names
		}
		f := lookupCommandFlag(cmd, func(fs *pflag.FlagSet) *pflag.Flag { return fs.ShorthandLookup(string(r)) })
		if f == nil {
			return false, false, nil
		}
		names = append(names, f.Name)
		if f.NoOptDefVal == "" {
			return i+utf8.RuneLen(r) == len(cluster), true, names
		}
	}
	return false, true, names
}

func lookupCommandFlag(cmd *cobra.Command, lookup func(*pflag.FlagSet) *pflag.Flag) *pflag.Flag {
	if f := lookup(cmd.Flags()); f != nil {
		return f
	}
	for c := cmd; c != nil; c = c.Parent() {
		if f := lookup(c.PersistentFlags()); f != nil {
			return f
		}
	}
	return nil
}

// statControlCLI returns the information of target, or an error that states
// why target cannot run the command.
func statControlCLI(target string) (fs.FileInfo, error) {
	if !filepath.IsAbs(target) {
		return nil, fmt.Errorf("%s holds %q, which is not an absolute path", controlenv.CLIVariable, target)
	}
	info, err := os.Stat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("the Worker's CLI %s does not exist", target)
	case err != nil:
		return nil, fmt.Errorf("cannot read the Worker's CLI: %w", err)
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("the Worker's CLI %s is not a file", target)
	case runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0:
		// Windows has no execute permission bit; it runs a file by its
		// extension.
		return nil, fmt.Errorf("the Worker's CLI %s is not executable", target)
	}
	return info, nil
}
