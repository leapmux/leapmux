package clitest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
)

// recorder collects the failures that CheckTree reports.
type recorder struct {
	failures []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Helper() {}

func (r *recorder) all() string { return strings.Join(r.failures, "\n---\n") }

var rules = TreeRules{Targets: []string{"tab"}}

func noop(*cli.Invocation) (any, error) { return nil, nil }

// tree builds `tool tab <leaf>` with the leaf under test, beside a sibling
// leaf that keeps every rule.
func tree(leaf cli.Leaf) *cobra.Command {
	if leaf.Run == nil {
		leaf.Run = noop
	}
	good := cli.NewLeaf(cli.Leaf{
		Use:      "get [tab]",
		Short:    "Show a tab",
		Args:     map[string]string{"tab": "A tab id."},
		Examples: []cli.Example{{Comment: "Show this tab.", Command: "tool tab get"}},
		Run:      noop,
	})
	root := cli.Group("tool", "A tool", cli.Group("tab", "Tabs", good, cli.NewLeaf(leaf)))
	root.PersistentFlags().Bool("json", false, "print JSON")
	return root
}

func check(leaf cli.Leaf) *recorder {
	r := &recorder{}
	CheckTree(r, tree(leaf), rules)
	return r
}

func TestCheckTree_PassesALeafThatKeepsEveryRule(t *testing.T) {
	r := check(cli.Leaf{
		Use:     "close <tab>",
		Short:   "Close a tab",
		Mutates: true,
		Args:    map[string]string{"tab": "A tab id."},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("worktree", "", "what happens to the worktree")
			fs.String("url", "", "URL of the hub")
			fs.StringSlice("label", nil, "add a label; comma-separated values also work")
		},
		Examples: []cli.Example{
			{Command: "tool tab close 87a19d5f --worktree keep"},
			{Comment: "Close the tab that a list printed.", Command: `tool tab get --json | tool tab close "87a19d5f" --json`},
			{Command: "ID=$(tool tab close 87a19d5f --json)"},
		},
	})
	assert.Empty(t, r.failures, r.all())
}

func TestCheckTree_ReportsEachBrokenRule(t *testing.T) {
	base := cli.Leaf{
		Use:      "close <tab>",
		Short:    "Close a tab",
		Args:     map[string]string{"tab": "A tab id."},
		Examples: []cli.Example{{Command: "tool tab close 87a19d5f"}},
	}
	cases := []struct {
		name  string
		edit  func(l *cli.Leaf)
		wants string
	}{
		{"no example", func(l *cli.Leaf) { l.Examples = nil }, "has no example"},
		{"an example of another command", func(l *cli.Leaf) {
			l.Examples = []cli.Example{{Command: "tool tab get"}}
		}, "does not run it with full command names"},
		{"an abbreviated example", func(l *cli.Leaf) {
			l.Examples = []cli.Example{{Command: "tool tab clo 87a19d5f"}}
		}, "does not run it with full command names"},
		{"an example with an unknown flag", func(l *cli.Leaf) {
			l.Examples = []cli.Example{{Command: "tool tab close 87a19d5f --tab-id x"}}
		}, "does not parse"},
		{"an example with too few arguments", func(l *cli.Leaf) {
			l.Examples = []cli.Example{{Command: "tool tab close"}}
		}, "has the wrong arguments"},
		{"a comment that is no sentence", func(l *cli.Leaf) {
			l.Examples = []cli.Example{{Comment: "close it", Command: "tool tab close 87a19d5f"}}
		}, "is a sentence"},
		{"a summary in lower case", func(l *cli.Leaf) { l.Short = "close a tab" }, "starts with a capital letter"},
		{"a summary with a period", func(l *cli.Leaf) { l.Short = "Close a tab." }, "ends without a period"},
		{"flag help in capitals", func(l *cli.Leaf) {
			l.Flags = func(fs *pflag.FlagSet) { fs.String("worktree", "", "What happens") }
		}, "must start with a lowercase letter"},
		{"flag help with a period", func(l *cli.Leaf) {
			l.Flags = func(fs *pflag.FlagSet) { fs.String("worktree", "", "what happens.") }
		}, "ends without a period"},
		{"help that repeats a word of the declaration", func(l *cli.Leaf) {
			l.Flags = func(fs *pflag.FlagSet) { fs.StringArray("label", nil, "add a label (repeatable)") }
		}, "must not say \"repeatable\""},
		{"a target without its forms", func(l *cli.Leaf) { l.Args = nil }, "states no forms"},
		{"an optional target on a command that changes state", func(l *cli.Leaf) {
			l.Use, l.Mutates = "close [tab]", true
			l.Examples = []cli.Example{{Command: "tool tab close"}}
		}, "must be required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leaf := base
			tc.edit(&leaf)
			r := check(leaf)
			assert.Contains(t, r.all(), tc.wants)
		})
	}
}

func TestCheckTree_RequiresTheAliasOfCreate(t *testing.T) {
	create := func(aliases ...string) *cobra.Command {
		return cli.NewLeaf(cli.Leaf{
			Use:      "create <title>",
			Aliases:  aliases,
			Short:    "Create a tab",
			Mutates:  true,
			Examples: []cli.Example{{Command: `tool tab create "Release"`}},
			Run:      noop,
		})
	}
	newLeaf := cli.NewLeaf(cli.Leaf{
		Use:      "new",
		Short:    "Start a tab",
		Mutates:  true,
		Examples: []cli.Example{{Command: "tool tab new"}},
		Run:      noop,
	})
	for name, tc := range map[string]struct {
		leaves []*cobra.Command
		wants  string
	}{
		"create with the alias":         {[]*cobra.Command{create("new")}, ""},
		"create with one more alias":    {[]*cobra.Command{create("add", "new")}, ""},
		"create without an alias":       {[]*cobra.Command{create()}, `tool tab create has no alias "new"`},
		"create with another alias":     {[]*cobra.Command{create("add")}, `tool tab create has no alias "new"`},
		"create beside new":             {[]*cobra.Command{create("new"), newLeaf}, `tool tab has the command "new" beside "create"`},
		"new in a group without create": {[]*cobra.Command{newLeaf}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := &recorder{}
			CheckTree(r, cli.Group("tool", "A tool", cli.Group("tab", "Tabs", tc.leaves...)), TreeRules{})
			if tc.wants == "" {
				assert.Empty(t, r.failures, r.all())
				return
			}
			assert.Contains(t, r.all(), tc.wants)
		})
	}
}

func TestStartsWithCapitalizedWord(t *testing.T) {
	for text, want := range map[string]bool{
		"Path to the file": true,
		"P":                true,
		"path to the file": false,
		"URL of the Hub":   false,
		"Hub URL":          false,
		"Worker: an id":    false,
		"Workers to list":  true,
		"OAuth client ID":  false,
		"":                 false,
	} {
		assert.Equal(t, want, startsWithCapitalizedWord(text), "%q", text)
	}
}

func TestCommandRuns(t *testing.T) {
	assert.Equal(t, [][]string{{"tab", "close", "a b", "it's"}},
		commandRuns(`tool tab close "a b" "it's"`, "tool"))
	assert.Equal(t, [][]string{{"tab", "get", "--json"}, {"tab", "close", "-"}},
		commandRuns(`tool tab get --json | tool tab close -`, "tool"))
	assert.Equal(t, [][]string{{"tab", "close", "x"}},
		commandRuns(`T=$(tool tab close x) && echo "$T"`, "tool"))
	assert.Equal(t, [][]string{{"tab", "close", "x"}},
		commandRuns(`tool tab close x > out.json`, "tool"))
	assert.Nil(t, commandRuns("echo hello", "tool"))
}

func TestCheckTree_RequireFlagGroupsAndTargetCompletion(t *testing.T) {
	leaf := cli.Leaf{
		Use:     "open <tab>",
		Short:   "Open a tab",
		Mutates: true,
		Args:    map[string]string{"tab": "A tab id."},
		Flags: func(fs *pflag.FlagSet) {
			for i := 1; i <= 8; i++ {
				fs.String(fmt.Sprintf("opt-%d", i), "", "an option")
			}
		},
		Examples: []cli.Example{{Command: "tool tab open 87a19d5f"}},
	}
	r := &recorder{}
	CheckTree(r, tree(leaf), TreeRules{
		Targets:                []string{"tab"},
		RequireCompleteTargets: true,
		RequireFlagGroupsAt:    8,
	})
	assert.Contains(t, r.all(), "declares 8 flags without cli.SetFlagGroup")
	assert.Contains(t, r.all(), "takes a target argument and must register Complete")

	leaf.Complete = func(*cobra.Command, cli.ArgSpec, string) ([]string, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	leaf.Flags = func(fs *pflag.FlagSet) {
		for i := 1; i <= 8; i++ {
			name := fmt.Sprintf("opt-%d", i)
			fs.String(name, "", "an option")
			cli.SetFlagGroup(fs, name, "Options")
		}
	}
	r2 := &recorder{}
	// Also give the sibling "get [tab]" a completer so only leaf is tested.
	good := cli.NewLeaf(cli.Leaf{
		Use:      "get [tab]",
		Short:    "Show a tab",
		Args:     map[string]string{"tab": "A tab id."},
		Examples: []cli.Example{{Comment: "Show this tab.", Command: "tool tab get"}},
		Complete: leaf.Complete,
		Run:      noop,
	})
	leaf.Run = noop
	root := cli.Group("tool", "A tool", cli.Group("tab", "Tabs", good, cli.NewLeaf(leaf)))
	root.PersistentFlags().Bool("json", false, "print JSON")
	CheckTree(r2, root, TreeRules{
		Targets:                []string{"tab"},
		RequireCompleteTargets: true,
		RequireFlagGroupsAt:    8,
	})
	assert.Empty(t, r2.failures, r2.all())
}

func TestCheckTree_DoesNotMutateLiveFlagsAndRejectsDisallowedInheritedFlags(t *testing.T) {
	var worktreeVal string
	leaf := cli.NewLeaf(cli.Leaf{
		Use:      "close <tab>",
		Short:    "Close a tab",
		Mutates:  true,
		Args:     map[string]string{"tab": "A tab id."},
		Examples: []cli.Example{{Command: "tool tab close 87a19d5f --worktree keep --json"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringVar(&worktreeVal, "worktree", "default", "what happens to the worktree")
		},
		Run: noop,
	})
	root := cli.Group("tool", "A tool", cli.Group("tab", "Tabs", leaf))
	root.PersistentFlags().Bool("json", false, "print JSON")
	root.PersistentFlags().String("hub", "", "hub URL")

	r := &recorder{}
	CheckTree(r, root, rules)
	assert.Empty(t, r.failures, r.all())

	// Parsing examples must not mutate live flag values or Changed bits.
	assert.Equal(t, "default", worktreeVal)
	assert.False(t, leaf.Flags().Lookup("worktree").Changed)
	assert.False(t, root.PersistentFlags().Lookup("json").Changed)
	assert.Equal(t, "false", root.PersistentFlags().Lookup("json").Value.String())

	// Examples that pass an inherited flag disallowed on the leaf must fail.
	offline := cli.NewLeaf(cli.Leaf{
		Use:      "status",
		Short:    "Show local status",
		Examples: []cli.Example{{Command: "tool local status --hub https://hub.example"}},
		Run:      noop,
	})
	localGroup := cli.Group("local", "Local commands", offline)
	cli.DisallowInheritedFlags(localGroup, "hub")
	root2 := cli.Group("tool", "A tool", localGroup)
	root2.PersistentFlags().String("hub", "", "hub URL")

	r2 := &recorder{}
	CheckTree(r2, root2, TreeRules{})
	assert.Contains(t, r2.all(), "does not parse")
}

func TestCheckTree_ExampleArgsSeesParsedFlagsAndDash(t *testing.T) {
	t.Parallel()
	makeRoot := func(example string) *cobra.Command {
		leaf := cli.NewLeaf(cli.Leaf{
			Use:   "exec [worker] [flags] -- <program> [arg...]",
			Short: "Run a program",
			Flags: func(fs *pflag.FlagSet) {
				fs.String("shell", "", "shell")
				fs.Lookup("shell").NoOptDefVal = "default"
			},
			Examples: []cli.Example{{Command: example}},
			Run:      noop,
		})
		leaf.Args = func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Parsed() {
				return fmt.Errorf("flags not parsed")
			}
			dash := cmd.ArgsLenAtDash()
			if dash < 0 || dash >= len(args) {
				return fmt.Errorf("missing --")
			}
			if cmd.Flags().Changed("shell") && len(args)-dash != 1 {
				return fmt.Errorf("shell requires one command string")
			}
			return nil
		}
		return cli.Group("tool", "A tool", cli.Group("worker", "Workers", leaf))
	}

	rGood := &recorder{}
	CheckTree(rGood, makeRoot("tool worker exec --shell -- 'echo hi'"), TreeRules{})
	assert.Empty(t, rGood.failures, rGood.all())

	rBad := &recorder{}
	CheckTree(rBad, makeRoot("tool worker exec --shell -- echo hi"), TreeRules{})
	assert.Contains(t, rBad.all(), "shell requires one command string")

	rNoDash := &recorder{}
	CheckTree(rNoDash, makeRoot("tool worker exec echo hi"), TreeRules{})
	assert.Contains(t, rNoDash.all(), "missing --")
}

func TestCheckTree_ExampleRepeatedFlagsShorthandDisallowedAndTypedValues(t *testing.T) {
	t.Run("repeated flags parse cleanly without mutating live slices", func(t *testing.T) {
		var liveTags []string
		leaf := cli.NewLeaf(cli.Leaf{
			Use:   "tag <item>",
			Short: "Tag an item",
			Args:  map[string]string{"item": "Item id."},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArrayVar(&liveTags, "tag", nil, "tag to attach")
				fs.StringSlice("label", nil, "comma-separated labels")
				fs.Int("count", 1, "repeat count")
				fs.Uint("port", 8080, "port number")
				fs.Float64("ratio", 0.5, "sample ratio")
				fs.BoolP("force", "f", false, "force write")
			},
			Examples: []cli.Example{
				{Command: "tool item tag i1 --tag a --tag b --label x,y --label z --count 2 --port 9000 --ratio 1.25 -f"},
			},
			Run: noop,
		})
		root := cli.Group("tool", "A tool", cli.Group("item", "Items", leaf))
		r := &recorder{}
		CheckTree(r, root, TreeRules{})
		assert.Empty(t, r.failures, r.all())
		assert.Empty(t, liveTags, "parsing repeated flags must not mutate live slice")
	})

	t.Run("rejects shorthand of disallowed inherited flag and allows local override", func(t *testing.T) {
		bad := cli.NewLeaf(cli.Leaf{
			Use:      "status",
			Short:    "Show status",
			Examples: []cli.Example{{Command: "tool local status -q"}},
			Run:      noop,
		})
		goodOverride := cli.NewLeaf(cli.Leaf{
			Use:   "connect",
			Short: "Connect locally",
			Flags: func(fs *pflag.FlagSet) {
				fs.String("hub", "", "local hub URL")
			},
			Examples: []cli.Example{{Command: "tool local connect --hub https://hub.example"}},
			Run:      noop,
		})
		localGroup := cli.Group("local", "Local commands", bad, goodOverride)
		cli.DisallowInheritedFlags(localGroup, "quiet", "hub")
		root := cli.Group("tool", "A tool", localGroup)
		root.PersistentFlags().BoolP("quiet", "q", false, "quiet output")
		root.PersistentFlags().String("hub", "", "hub URL")

		r := &recorder{}
		CheckTree(r, root, TreeRules{})
		assert.Contains(t, r.all(), "tool local status")
		assert.Contains(t, r.all(), "does not parse")
		assert.NotContains(t, r.all(), "tool local connect")
	})

	t.Run("rejects invalid typed flag values in examples", func(t *testing.T) {
		for name, tc := range map[string]struct {
			register func(*pflag.FlagSet)
			example  string
		}{
			"invalid bool":  {func(fs *pflag.FlagSet) { fs.Bool("dry", false, "dry run") }, "tool tab close 1 --dry=nope"},
			"invalid int":   {func(fs *pflag.FlagSet) { fs.Int("limit", 1, "row limit") }, "tool tab close 1 --limit=abc"},
			"invalid uint":  {func(fs *pflag.FlagSet) { fs.Uint("port", 80, "port number") }, "tool tab close 1 --port=-1"},
			"invalid float": {func(fs *pflag.FlagSet) { fs.Float64("ratio", 1, "sample ratio") }, "tool tab close 1 --ratio=nanx"},
		} {
			t.Run(name, func(t *testing.T) {
				r := check(cli.Leaf{
					Use:      "close <tab>",
					Short:    "Close a tab",
					Args:     map[string]string{"tab": "A tab id."},
					Flags:    tc.register,
					Examples: []cli.Example{{Command: tc.example}},
				})
				assert.Contains(t, r.all(), "does not parse")
			})
		}
	})

	t.Run("flags mentioning one of: require SetEnum, and empty summary/help/tree fail", func(t *testing.T) {
		rNoEnum := check(cli.Leaf{
			Use:   "close <tab>",
			Short: "Close a tab",
			Args:  map[string]string{"tab": "A tab id."},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("mode", "", "mode, one of: fast, slow")
			},
			Examples: []cli.Example{{Command: "tool tab close 1"}},
		})
		assert.Contains(t, rNoEnum.all(), `mentions "one of:" in usage without cli.SetEnum`)

		rWithEnum := check(cli.Leaf{
			Use:   "close <tab>",
			Short: "Close a tab",
			Args:  map[string]string{"tab": "A tab id."},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("mode", "", "mode, one of: fast, slow")
				cli.SetEnum(fs, "mode", "fast", "slow")
			},
			Examples: []cli.Example{{Command: "tool tab close 1"}},
		})
		assert.Empty(t, rWithEnum.failures, rWithEnum.all())

		rEmpty := check(cli.Leaf{
			Use:   "close <tab>",
			Short: "",
			Args:  map[string]string{"tab": "A tab id."},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("mode", "", "")
			},
			Examples: []cli.Example{{Command: "tool tab close 1"}},
		})
		assert.Contains(t, rEmpty.all(), "has no summary")
		assert.Contains(t, rEmpty.all(), "has no help")

		rNoLeaves := &recorder{}
		CheckTree(rNoLeaves, cli.Group("tool", "Empty root"), TreeRules{})
		assert.Contains(t, rNoLeaves.all(), "the walk must find the leaves of the tree")
	})
}

func TestFlagsHelp(t *testing.T) {
	help := FlagsHelp(t, func(fs *pflag.FlagSet) {
		fs.String("mode", "", "execution mode")
		cli.SetEnum(fs, "mode", "fast", "safe")
	})
	assert.Contains(t, help, "--mode string")
	assert.Contains(t, help, "execution mode (one of: fast, safe)")
}

func TestCloneCommandFlags(t *testing.T) {
	buildTree := func() (*cobra.Command, *cobra.Command, *cobra.Command, *int) {
		liveLimit := 10
		leaf := cli.NewLeaf(cli.Leaf{
			Use:   "run",
			Short: "Run a check",
			Flags: func(fs *pflag.FlagSet) {
				fs.IntVarP(&liveLimit, "limit", "n", 10, "row limit")
				fs.Uint("port", 8080, "port number")
				fs.Float64("ratio", 0.5, "sample ratio")
				fs.Duration("timeout", time.Minute, "wait timeout")
				fs.Bool("dry", false, "dry run")
				fs.String("dir", "", "working directory")
				fs.String("optval", "", "optional value")
				fs.Lookup("optval").NoOptDefVal = "default"
			},
			Examples: []cli.Example{{Command: "tool local run"}},
			Run:      noop,
		})
		override := cli.NewLeaf(cli.Leaf{
			Use:   "connect",
			Short: "Connect with local hub",
			Flags: func(fs *pflag.FlagSet) {
				fs.StringP("host", "h", "", "target host")
				fs.String("hub", "", "local hub URL")
			},
			Examples: []cli.Example{{Command: "tool local connect"}},
			Run:      noop,
		})
		localGroup := cli.Group("local", "Local commands", leaf, override)
		cli.DisallowInheritedFlags(localGroup, "hub", "quiet")
		root := cli.Group("tool", "A tool", localGroup)
		root.PersistentFlags().Bool("json", false, "print JSON")
		root.PersistentFlags().String("hub", "", "hub URL")
		root.PersistentFlags().BoolP("quiet", "q", false, "quiet output")
		return root, leaf, override, &liveLimit
	}

	t.Run("handles nil command", func(t *testing.T) {
		fs := CloneCommandFlags(nil, false)
		require.NotNil(t, fs)
		assert.NoError(t, fs.Parse(nil))
	})

	t.Run("clones allowed flags without mutating live values and rejects disallowed inherited flags", func(t *testing.T) {
		root, leaf, override, liveLimit := buildTree()

		fs := CloneCommandFlags(leaf, false)
		require.NoError(t, fs.Parse([]string{"--limit", "25", "--port", "9090", "--ratio", "0.75", "--timeout", "15m", "--dry", "--json", "--optval", "--help"}))
		assert.Equal(t, 10, *liveLimit)
		assert.False(t, leaf.Flags().Lookup("limit").Changed)
		assert.False(t, root.PersistentFlags().Lookup("json").Changed)

		assert.NoError(t, CloneCommandFlags(leaf, false).Parse([]string{"-h"}))
		assert.Error(t, CloneCommandFlags(leaf, false).Parse([]string{"--hub", "https://hub.example"}))
		assert.Error(t, CloneCommandFlags(leaf, false).Parse([]string{"-q"}))
		assert.Error(t, CloneCommandFlags(leaf, true).Parse([]string{"--hub", "https://hub.example"}))
		assert.Error(t, CloneCommandFlags(leaf, true).Parse([]string{"-q"}))

		// Local override of a disallowed inherited flag and local -h shorthand both stay usable.
		overrideFlags := CloneCommandFlags(override, false)
		assert.NoError(t, overrideFlags.Parse([]string{"--hub", "https://hub.example", "-h", "example.com", "--help"}))
	})

	t.Run("respects NoOptDefVal and rejects missing trailing arguments", func(t *testing.T) {
		_, leaf, _, _ := buildTree()

		// --optval must not swallow --json as its value because NoOptDefVal is set.
		fs := CloneCommandFlags(leaf, false)
		require.NoError(t, fs.Parse([]string{"--optval", "--json"}))
		assert.Equal(t, "default", fs.Lookup("optval").Value.String())
		assert.Equal(t, "true", fs.Lookup("json").Value.String())

		assert.Error(t, CloneCommandFlags(leaf, false).Parse([]string{"--limit"}))
		assert.Error(t, CloneCommandFlags(leaf, true).Parse([]string{"--limit"}))
		assert.Error(t, CloneCommandFlags(leaf, true).Parse([]string{"--dir"}))
	})

	t.Run("handles placeholders according to allowPlaceholders", func(t *testing.T) {
		_, leaf, _, _ := buildTree()

		placeholderArgs := [][]string{
			{"--limit", "<n>"},
			{"--limit", "$LIMIT"},
			{"--limit", "${LIMIT}"},
			{"--port", "<port>"},
			{"--ratio", "<ratio>"},
			{"--timeout", "<duration>"},
			{"--timeout", "$TIMEOUT"},
			{"--dir", "<path>"},
			{"--optval=<val>"},
		}
		for _, args := range placeholderArgs {
			assert.NoError(t, CloneCommandFlags(leaf, true).Parse(args), "allowPlaceholders=true should accept %v", args)
		}

		// When allowPlaceholders is false, typed flags reject placeholders.
		for _, args := range [][]string{
			{"--limit", "<n>"},
			{"--limit", "$LIMIT"},
			{"--port", "<port>"},
			{"--ratio", "<ratio>"},
			{"--timeout", "<duration>"},
		} {
			assert.Error(t, CloneCommandFlags(leaf, false).Parse(args), "allowPlaceholders=false should reject %v", args)
		}

		// Bool flags never accept placeholders, and malformed placeholders fail on typed flags.
		for _, args := range [][]string{
			{"--dry=<bool>"},
			{"--dry=$DRY"},
			{"--limit", "<>"},
			{"--limit", "< >"},
			{"--limit", "$"},
			{"--limit", "$ "},
		} {
			assert.Error(t, CloneCommandFlags(leaf, true).Parse(args), "should reject %v", args)
		}
	})

	t.Run("rejects invalid typed values in both modes", func(t *testing.T) {
		_, leaf, _, _ := buildTree()

		invalidArgs := [][]string{
			{"--dry=nope"},
			{"--limit", "abc"},
			{"--port", "-1"},
			{"--ratio", "not-a-float"},
			{"--timeout", "forever"},
		}
		for _, allow := range []bool{false, true} {
			for _, args := range invalidArgs {
				assert.Error(t, CloneCommandFlags(leaf, allow).Parse(args), "allowPlaceholders=%v should reject %v", allow, args)
			}
		}
	})
}

func TestCheckTree_OptionalMutatingTargetsAllowlist(t *testing.T) {
	t.Parallel()
	allowed := cli.NewLeaf(cli.Leaf{
		Use:      "exec [worker]",
		Short:    "Run a command",
		Mutates:  true,
		Args:     map[string]string{"worker": "A worker id."},
		Examples: []cli.Example{{Command: "tool worker exec"}},
		Run:      noop,
	})
	disallowed := cli.NewLeaf(cli.Leaf{
		Use:      "restart [worker]",
		Short:    "Restart a worker",
		Mutates:  true,
		Args:     map[string]string{"worker": "A worker id."},
		Examples: []cli.Example{{Command: "tool worker restart"}},
		Run:      noop,
	})

	rootAllowed := cli.Group("tool", "A tool", cli.Group("worker", "Workers", allowed))
	rAllowed := &recorder{}
	CheckTree(rAllowed, rootAllowed, TreeRules{
		Targets:                 []string{"worker"},
		OptionalMutatingTargets: map[string][]string{"tool worker exec": {"worker"}},
	})
	assert.Empty(t, rAllowed.failures, rAllowed.all())

	rootDisallowed := cli.Group("tool", "A tool", cli.Group("worker", "Workers", disallowed))
	rDisallowed := &recorder{}
	CheckTree(rDisallowed, rootDisallowed, TreeRules{
		Targets:                 []string{"worker"},
		OptionalMutatingTargets: map[string][]string{"tool worker exec": {"worker"}},
	})
	assert.Contains(t, rDisallowed.all(), "must be required")
	assert.Contains(t, rDisallowed.all(), `OptionalMutatingTargets entry "tool worker exec" (worker) does not match`)

	// A stale allowlist entry for a non-mutating leaf or required target fails CheckTree.
	nonMutating := cli.NewLeaf(cli.Leaf{
		Use:      "info [worker]",
		Short:    "Show a worker",
		Args:     map[string]string{"worker": "A worker id."},
		Examples: []cli.Example{{Command: "tool worker info"}},
		Run:      noop,
	})
	requiredTarget := cli.NewLeaf(cli.Leaf{
		Use:      "kill <worker>",
		Short:    "Stop a worker",
		Mutates:  true,
		Args:     map[string]string{"worker": "A worker id."},
		Examples: []cli.Example{{Command: "tool worker kill w-1"}},
		Run:      noop,
	})
	rootStale := cli.Group("tool", "A tool", cli.Group("worker", "Workers", nonMutating, requiredTarget))
	rStale := &recorder{}
	CheckTree(rStale, rootStale, TreeRules{
		Targets: []string{"worker"},
		OptionalMutatingTargets: map[string][]string{
			"tool worker info": {"worker"},
			"tool worker kill": {"worker"},
		},
	})
	assert.Contains(t, rStale.all(), `OptionalMutatingTargets entry "tool worker info" (worker) does not match`)
	assert.Contains(t, rStale.all(), `OptionalMutatingTargets entry "tool worker kill" (worker) does not match`)
}
