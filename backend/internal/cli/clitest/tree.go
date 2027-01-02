// Package clitest checks the rules that every command tree built with package
// cli keeps. A test of the binary runs CheckTree over the whole tree, so a
// command that a later change adds is checked without a test of its own.
package clitest

import (
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/cli"
)

// TestingT is the part of *testing.T that CheckTree uses. A test of the
// checker itself passes a recorder.
type TestingT interface {
	assert.TestingT
	Helper()
}

// TreeRules holds what a tree states about its own vocabulary.
type TreeRules struct {
	// Targets lists the argument names that select an existing object, such
	// as "tab". A command that changes state takes such an argument as a
	// REQUIRED one: an optional one defaults to the caller's own object, so
	// a bare invocation would act on the tab that runs it.
	// OptionalMutatingTargets lists the exceptions. Each such argument also
	// states its forms in the help.
	Targets []string
	// RequireCompleteTargets requires every leaf that declares an argument in
	// Targets to register a positional completion function (Leaf.Complete).
	RequireCompleteTargets bool
	// RequireFlagGroupsAt requires every leaf with at least this many visible
	// local flags to organize them into named sections via cli.SetFlagGroup.
	// Zero disables the check.
	RequireFlagGroupsAt int
	// OptionalMutatingTargets maps a full command path (such as "leapmux worker exec")
	// to target argument names permitted to be optional even when Mutates is true.
	OptionalMutatingTargets map[string][]string
}

// CheckTree checks every leaf under root that cli.NewLeaf built. root is the
// command whose name each example starts with, such as "leapmux".
func CheckTree(t TestingT, root *cobra.Command, rules TreeRules) {
	t.Helper()
	leaves := 0
	matchedOptional := map[string]map[string]bool{}
	walkLeaves(root, func(leaf *cobra.Command) {
		leaves++
		path := leaf.CommandPath()
		checkSummary(t, path, leaf.Short)
		checkFlags(t, leaf, rules)
		checkTargets(t, leaf, rules, matchedOptional)
		checkCreateAlias(t, leaf)
		examples := cli.ExamplesOf(leaf)
		assert.NotEmptyf(t, examples, "%s has no example", path)
		for _, ex := range examples {
			checkExample(t, root, leaf, ex)
		}
	})
	assert.NotZero(t, leaves, "the walk must find the leaves of the tree")
	for _, path := range slices.Sorted(maps.Keys(rules.OptionalMutatingTargets)) {
		for _, arg := range rules.OptionalMutatingTargets[path] {
			assert.Truef(t, matchedOptional[path][arg],
				"OptionalMutatingTargets entry %q (%s) does not match any optional target on a mutating leaf", path, arg)
		}
	}
}

// walkLeaves calls fn for each runnable public command of the tree.
func walkLeaves(cmd *cobra.Command, fn func(*cobra.Command)) {
	if cmd.Hidden {
		return
	}
	if cmd.Runnable() && !cmd.HasSubCommands() && cmd.Name() != "help" {
		fn(cmd)
	}
	for _, child := range cmd.Commands() {
		walkLeaves(child, fn)
	}
}

// checkSummary checks the one line that a group's help prints for the
// command: a phrase that starts with a capital letter and ends without a
// period, as every other summary does.
func checkSummary(t TestingT, path, short string) {
	t.Helper()
	if !assert.NotEmptyf(t, short, "%s has no summary", path) {
		return
	}
	assert.Truef(t, unicode.IsUpper([]rune(short)[0]), "the summary of %s starts with a capital letter: %q", path, short)
	assert.Falsef(t, strings.HasSuffix(short, "."), "the summary of %s ends without a period: %q", path, short)
}

// checkFlags checks the help of each flag that the leaf declares: a phrase
// that starts with a lowercase letter and ends without a period, so the
// clauses that the help appends ("required", "one of: ...") read as one line.
func checkFlags(t TestingT, leaf *cobra.Command, rules TreeRules) {
	t.Helper()
	visible := 0
	hasGroup := false
	leaf.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		visible++
		if cli.FlagGroupOf(f) != "" {
			hasGroup = true
		}
		if !assert.NotEmptyf(t, f.Usage, "%s --%s has no help", leaf.CommandPath(), f.Name) {
			return
		}
		assert.Falsef(t, startsWithCapitalizedWord(f.Usage), "the help of %s --%s must start with a lowercase letter: %q", leaf.CommandPath(), f.Name, f.Usage)
		assert.Falsef(t, strings.HasSuffix(f.Usage, "."), "the help of %s --%s ends without a period: %q", leaf.CommandPath(), f.Name, f.Usage)
		if (cli.FlagInfo{Type: f.Value.Type()}).Repeatable() {
			assert.NotContainsf(t, f.Usage, "repeatable", "the help of %s --%s must not say \"repeatable\", because cli.FlagInfo.Text adds it", leaf.CommandPath(), f.Name)
		}
		// Guard against hand-written "one of: ..." in flag help when cli.SetEnum
		// was forgotten (SetEnum populates the enum annotation and drives shell
		// completion and `leapmux commands --json`).
		if strings.Contains(strings.ToLower(f.Usage), "one of:") {
			assert.NotEmptyf(t, cli.EnumOf(f), "%s --%s mentions \"one of:\" in usage without cli.SetEnum", leaf.CommandPath(), f.Name)
		}
	})
	if rules.RequireFlagGroupsAt > 0 && visible >= rules.RequireFlagGroupsAt {
		assert.Truef(t, hasGroup, "%s declares %d flags without cli.SetFlagGroup", leaf.CommandPath(), visible)
	}
}

// startsWithCapitalizedWord reports whether text starts with a word whose
// first letter alone is upper case, such as "Path". An acronym such as "URL"
// or "OAuth" keeps its own case, so it does not count. Neither do "Hub" and
// "Worker", which site/WRITING.md writes with a capital letter everywhere.
func startsWithCapitalizedWord(text string) bool {
	word, _, _ := strings.Cut(text, " ")
	if name := strings.TrimRight(word, ":,"); name == "Hub" || name == "Worker" {
		return false
	}
	runes := []rune(word)
	if len(runes) == 0 || !unicode.IsUpper(runes[0]) {
		return false
	}
	return !slices.ContainsFunc(runes[1:], unicode.IsUpper)
}

// checkTargets checks the arguments that select an existing object.
func checkTargets(t TestingT, leaf *cobra.Command, rules TreeRules, matchedOptional map[string]map[string]bool) {
	t.Helper()
	path := leaf.CommandPath()
	hasTarget := false
	for _, spec := range cli.ArgsOf(leaf) {
		if !slices.Contains(rules.Targets, spec.Name) {
			continue
		}
		hasTarget = true
		assert.NotEmptyf(t, spec.Help, "<%s> of %s states no forms", spec.Name, path)
		if cli.IsMutating(leaf) {
			if slices.Contains(rules.OptionalMutatingTargets[path], spec.Name) {
				if !spec.Required {
					if matchedOptional[path] == nil {
						matchedOptional[path] = map[string]bool{}
					}
					matchedOptional[path][spec.Name] = true
				}
			} else {
				assert.Truef(t, spec.Required,
					"%s changes state, so its <%s> must be required: an optional one acts on the caller's own object", path, spec.Name)
			}
		}
	}
	if hasTarget && rules.RequireCompleteTargets {
		assert.NotNilf(t, leaf.ValidArgsFunction, "%s takes a target argument and must register Complete", path)
	}
}

// checkCreateAlias checks that "new" always means "create": each command with
// the name "create" has this alias, and its group has no other command "new".
// "ls" for "list" and "rm" for a removal follow the same idea, so a user can
// type the short name without a look at the help.
func checkCreateAlias(t TestingT, leaf *cobra.Command) {
	t.Helper()
	if leaf.Name() != "create" {
		return
	}
	assert.Truef(t, slices.Contains(leaf.Aliases, "new"), "%s has no alias \"new\"", leaf.CommandPath())
	group := leaf.Parent()
	if group == nil {
		return
	}
	for _, sibling := range group.Commands() {
		assert.Falsef(t, sibling != leaf && (sibling.Name() == "new" || slices.Contains(sibling.Aliases, "new")),
			"%s has the command \"new\" beside \"create\"", group.CommandPath())
	}
}

// checkExample checks that an example runs the leaf that declares it, with
// flags the leaf knows and the argument count its Use line allows. A renamed
// command or flag then fails here instead of in the help that a reader
// copies from.
func checkExample(t TestingT, root, leaf *cobra.Command, ex cli.Example) {
	t.Helper()
	path := leaf.CommandPath()
	if ex.Comment != "" {
		assert.Truef(t, strings.HasSuffix(ex.Comment, "."), "the comment of an example of %s is a sentence: %q", path, ex.Comment)
	}
	// A pipeline can run the binary more than once, as in "... get | ...
	// set". The run that reaches the leaf is the one this example shows.
	var rest []string
	reached := false
	for _, words := range commandRuns(ex.Command, root.Name()) {
		found, args, err := root.Find(words)
		if err == nil && found == leaf {
			rest, reached = args, true
			break
		}
	}
	if !assert.Truef(t, reached, "an example of %s does not run it with full command names: %s", path, ex.Command) {
		return
	}
	// Find leaves the flags and the arguments in rest. Parse them on a throwaway
	// command carrying cloned flag specs so parsing never mutates the live tree
	// while leaf.Args still sees Parsed(), Changed(), Get*, and ArgsLenAtDash().
	parsed := &cobra.Command{Use: leaf.Use}
	parsed.Flags().AddFlagSet(CloneCommandFlags(leaf, false))
	if !assert.NoErrorf(t, parsed.ParseFlags(rest), "an example of %s does not parse: %s", path, ex.Command) {
		return
	}
	if leaf.Args != nil {
		assert.NoErrorf(t, leaf.Args(parsed, parsed.Flags().Args()), "an example of %s has the wrong arguments: %s", path, ex.Command)
	}
}

// CloneCommandFlags returns a fresh FlagSet containing cmd's local flags,
// every non-disallowed inherited flag, and a fallback --help/-h flag. Each
// cloned flag writes into a throwaway value so parsing never mutates cmd.
//
// When allowPlaceholders is true, non-bool flags accept documentation
// placeholders (<...> and $..., such as <n>, <path>, or $A1) in addition to
// valid typed values.
func CloneCommandFlags(cmd *cobra.Command, allowPlaceholders bool) *pflag.FlagSet {
	name := ""
	if cmd != nil {
		name = cmd.CommandPath()
	}
	flags := pflag.NewFlagSet(name, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if cmd == nil {
		return flags
	}
	addClone := func(f *pflag.Flag) {
		if flags.Lookup(f.Name) != nil {
			return
		}
		clone := cloneFlag(f, allowPlaceholders)
		if clone.Shorthand != "" && flags.ShorthandLookup(clone.Shorthand) != nil {
			clone.Shorthand = ""
		}
		flags.AddFlag(clone)
	}
	cmd.LocalFlags().VisitAll(addClone)
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		if cli.IsInheritedFlagDisallowed(cmd, f.Name) {
			return
		}
		addClone(f)
	})
	if flags.Lookup("help") == nil {
		if flags.ShorthandLookup("h") == nil {
			flags.BoolP("help", "h", false, "")
		} else {
			flags.Bool("help", false, "")
		}
	}
	return flags
}

type clonedFlagValue struct {
	flagType          string
	val               string
	allowPlaceholders bool
}

func (v *clonedFlagValue) String() string { return v.val }
func (v *clonedFlagValue) Type() string   { return v.flagType }

func (v *clonedFlagValue) Set(s string) error {
	if v.allowPlaceholders && v.flagType != "bool" && isDocPlaceholder(s) {
		v.val = s
		return nil
	}
	switch v.flagType {
	case "bool":
		if _, err := strconv.ParseBool(s); err != nil {
			return err
		}
	case "int", "int8", "int16", "int32", "int64":
		if _, err := strconv.ParseInt(s, 0, 64); err != nil {
			return err
		}
	case "uint", "uint8", "uint16", "uint32", "uint64":
		if _, err := strconv.ParseUint(s, 0, 64); err != nil {
			return err
		}
	case "float32", "float64":
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return err
		}
	case "duration":
		if _, err := time.ParseDuration(s); err != nil {
			return err
		}
	}
	v.val = s
	return nil
}

// isDocPlaceholder reports whether s is a documentation placeholder such as
// <path>, <n>, $A1, or ${LIMIT}.
func isDocPlaceholder(s string) bool {
	if len(s) >= 3 && s[0] == '<' && s[len(s)-1] == '>' {
		return strings.TrimSpace(s[1:len(s)-1]) != ""
	}
	return len(s) >= 2 && s[0] == '$' && strings.TrimSpace(s[1:]) != ""
}

func cloneFlag(f *pflag.Flag, allowPlaceholders bool) *pflag.Flag {
	return &pflag.Flag{
		Name:        f.Name,
		Shorthand:   f.Shorthand,
		Usage:       f.Usage,
		Value:       &clonedFlagValue{flagType: f.Value.Type(), allowPlaceholders: allowPlaceholders},
		DefValue:    f.DefValue,
		NoOptDefVal: f.NoOptDefVal,
	}
}

// commandRuns returns the words of each run of name in a shell command line,
// honoring single and double quotes. A run ends at a pipe, a redirection, a
// command separator or the end of a command substitution.
func commandRuns(line, name string) [][]string {
	var runs [][]string
	for offset := 0; ; {
		i := strings.Index(line[offset:], name+" ")
		if i < 0 {
			return runs
		}
		start := offset + i + len(name) + 1
		words, end := wordsUntilOperator(line[start:])
		runs = append(runs, words)
		offset = start + end
	}
}

// wordsUntilOperator splits text into words up to the first shell operator
// outside quotes, and returns the words and the length of text it read.
func wordsUntilOperator(text string) ([]string, int) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	for i, r := range text {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case strings.ContainsRune("|;)<>&", r):
			flush()
			return words, i
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	flush()
	return words, len(text)
}
