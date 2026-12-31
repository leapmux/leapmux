package cmd

import (
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
)

// The `memory` group reads and changes the shared memory: the entries, the instructions, the
// post-change review notices, and system questions (changed remote or file-match). An agent uses
// the same commands. The Worker applies agent writes immediately and posts notices for user review.

// minMemoryPrefix is the shortest prefix of the ID of an entry, a question, or a role.
const minMemoryPrefix = memory.MinIDPrefix

const (
	memoryEntryHelp   = `The entry's id, as "memory list" prints it, or a unique prefix of at least 4 characters. "<entry>@<revision>" states the version that you read.`
	memoryRequestHelp = `The id of the question that waits, as "memory requests" prints it, or a unique prefix of at least 4 characters.`
	memoryNoticeHelp  = `The id of the notice, as "memory notices" prints it, or a unique prefix of at least 4 characters.`
	memorySnoozeHelp  = `The id of a waiting question or an active notice, or a unique prefix of at least 4 characters.`
	memoryTextHelp    = `The text, or "-" to read it from standard input.`
	memoryTargetHelp  = `The level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:<path or key>", "workspace:<workspace>", or "role:<role>".`
)

const defaultMemorySnooze = 30 * time.Minute

func addMemoryWorkerFlag(fs *pflag.FlagSet) {
	fs.String("worker", "", "the Worker that answers (id, unique prefix, or name:<name>; default: the Worker of the tab, else the first online one)")
}

func newMemoryCommand() *cobra.Command {
	workerFlag := addMemoryWorkerFlag
	levelFlag := func(fs *pflag.FlagSet, usage string) { fs.String("level", "", usage) }
	levelComplete := map[string]cobra.CompletionFunc{"level": completeMemoryLevel}
	cmd := cli.Group("memory", "Read and change the memory that your agents share",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List the entries of the shared memory",
			Long: `List the entries of the shared memory. For an agent, the list has the entries that
this agent gets, unless --level asks for another level.

With --agent, the column AGENT HAS says which version the agent has: "yes" for the
present one, "older" for an earlier one, "with its next input" for an entry that the
agent does not have yet, and "no longer" for one that it does not get any more.`,
			Examples: []cli.Example{
				{Command: "leapmux memory list"},
				{Comment: "List what every agent in a repository gets.", Command: "leapmux memory list --level repository:github.com/acme/app"},
				{Command: `leapmux memory list --search "test database"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArray("level", nil, "list only this level; repeat it for several: "+memoryLevelHelp)
				fs.String("agent", "", "list only what this agent has")
				fs.String("search", "", "list only the entries with this text in the title or in the text")
				fs.Bool("deleted", false, "also list the deleted entries that you can restore")
				workerFlag(fs)
			},
			FlagComplete: mergeFlagCompletions(levelComplete, map[string]cobra.CompletionFunc{"agent": completeAgentFlag}),
			Run:          runMemoryList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "search <query>",
			Short: "Search shared memory entries, roles, and instructions",
			Long:  "Search shared memory entries, role definitions, and level instructions with multilingual matching.",
			Examples: []cli.Example{
				{Command: `leapmux memory search "test database"`},
				{Command: `leapmux memory search "retry" --include-roles --include-instructions`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArray("level", nil, "search only this level; repeat for several: "+memoryLevelHelp)
				fs.String("agent", "", "search only what this agent has")
				fs.Bool("deleted", false, "also search deleted entries that you can restore")
				fs.Bool("include-roles", true, "include role definitions in search results")
				fs.Bool("include-instructions", true, "include level instructions in search results")
				fs.IntP("limit", "n", 50, "maximum number of hits to return")
				workerFlag(fs)
			},
			FlagComplete: mergeFlagCompletions(levelComplete, map[string]cobra.CompletionFunc{"agent": completeAgentFlag}),
			Run:          runMemorySearch,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "get <entry>",
			Short: "Show one entry of the shared memory",
			Args:  map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory get 8f2k"},
				{Comment: "Show the earlier versions, and what changed in each one.", Command: "leapmux memory get 8f2k --history"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("history", false, "also show the earlier versions of the last 30 days")
				workerFlag(fs)
			},
			Complete: completeMemoryEntries,
			Run:      runMemoryGet,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create [text]",
			Aliases: []string{"new"},
			Short:   "Save a new entry in the shared memory",
			Mutates: true,
			Long: `Save a new entry in the shared memory. An agent must state --level: "repository" for
later work in this repository, "workspace" for the present task only, or "user" for
every repository of the user. Without --level, a user saves the entry for every agent.

The title should have the fact itself, because other agents often see only the title.

High-impact agent changes (such as "user" or "role" entries) apply at once and appear
in Needs Attention for review and restore.`,
			Args: map[string]string{"text": memoryTextHelp},
			Examples: []cli.Example{
				{Command: `leapmux memory create "Port 5432 belongs to the main one." --title "The test database needs port 5433" --level repository`},
				{Command: `leapmux memory create --file note.md --title "Release steps" --level repository`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("title", "", "the title of the entry")
				cli.MarkRequired(fs, "title")
				levelFlag(fs, "where the entry belongs: "+memoryLevelHelp)
				fs.String("file", "", `read the text from this file, or from stdin with "-"`)
				workerFlag(fs)
			},
			FlagComplete: levelComplete,
			Run:          runMemoryCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "edit <entry> [text]",
			Short:   "Change the text or the title of an entry",
			Mutates: true,
			Long: `Change the text or the title of an entry.

A new text for the whole entry needs the revision that you read, such as 8f2k@3, so
that no change of somebody else gets lost. To change a part, give the old and the new
passage with --replace and --with. The old passage must occur exactly once in the text.
Change the title with --title.

Without a text, the command opens your editor.`,
			Args: map[string]string{"entry": memoryEntryHelp, "text": memoryTextHelp},
			Examples: []cli.Example{
				{Command: `leapmux memory edit 8f2k --replace "port 5432" --with "port 5433"`},
				{Command: `leapmux memory edit 8f2k@3 "The test database needs port 5433."`},
				{Command: `leapmux memory edit 8f2k --append "The container has the name test-db."`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("title", "", "the new title")
				fs.String("file", "", `read the new text from this file, or from stdin with "-"`)
				fs.String("replace", "", "the passage to replace; it needs --with")
				fs.String("with", "", "the passage that replaces the one of --replace")
				fs.String("append", "", "add this text at the end")
				workerFlag(fs)
			},
			Complete: completeMemoryEntries,
			Run:      runMemoryEdit,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "move <entry>...",
			Aliases: []string{"mv"},
			Short:   "Move entries to another level",
			Mutates: true,
			Args:    map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory move 8f2k q7r2 --to repository"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("to", "", "the new level: "+memoryLevelHelp)
				cli.MarkRequired(fs, "to")
				workerFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{"to": completeMemoryLevel},
			Complete:     completeMemoryEntries,
			Run:          runMemoryMove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "delete <entry>...",
			Aliases:     []string{"rm"},
			Short:       "Delete entries, and keep them for 30 days",
			Mutates:     true,
			Destructive: true,
			Args:        map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory delete 8f2k"},
			},
			Flags:    workerFlag,
			Next:     []string{"leapmux memory restore <entry>"},
			Complete: completeMemoryEntries,
			Run:      runMemoryDelete,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "undo <entry>...",
			Short:   "Undo the latest change of entries",
			Mutates: true,
			Args:    map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory undo 8f2k"},
			},
			Flags:    workerFlag,
			Complete: completeMemoryEntries,
			Run:      runMemoryUndo,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "restore <entry>",
			Short:   "Bring back a deleted entry or an earlier version",
			Mutates: true,
			Args:    map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory restore 8f2k"},
				{Command: "leapmux memory restore 8f2k --revision 2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("revision", "", `the version to bring back: its number or its change id, as "memory get --history" prints them`)
				fs.String("to", "", "bring the entry back on this level: "+memoryLevelHelp)
				workerFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{"to": completeMemoryLevel},
			Complete:     completeMemoryEntries,
			Run:          runMemoryRestore,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "notices [notice]",
			Short: "List agent changes that need review, or show one",
			Long: `List active notices for changes that agents made to roles, instructions, memory settings,
launch defaults, or high-impact memory entries. Give one notice id to see its cumulative
changes since version 1 and its earlier versions.`,
			Args: map[string]string{"notice": memoryNoticeHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory notices"},
				{Command: "leapmux memory notices r-8f2k"},
			},
			Flags:    workerFlag,
			Complete: completeMemoryNotices,
			Run:      runMemoryNotices,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "dismiss <notice>",
			Short:   "Dismiss a post-change notice",
			Mutates: true,
			Long:    "Dismiss a post-change notice from Needs Attention. An agent cannot use this command.",
			Args:    map[string]string{"notice": memoryNoticeHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory dismiss r-8f2k"},
			},
			Flags:    workerFlag,
			Complete: completeMemoryNotices,
			Run:      runMemoryDismiss,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "revert <notice>",
			Short:   "Restore a target to an earlier version from its notice",
			Mutates: true,
			Long: `Restore the target of a notice (a role, instructions, memory settings, launch defaults,
or a memory entry) to version 1 or to a specific earlier version with --version.

For a deleted role, this also brings back the entries deleted with it.`,
			Args: map[string]string{"notice": memoryNoticeHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory revert r-8f2k"},
				{Command: "leapmux memory revert r-8f2k --version 2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Uint32("version", 0, `the version number to restore, as "memory notices <notice>" prints it (default: 1)`)
				workerFlag(fs)
			},
			Complete: completeMemoryNotices,
			Run:      runMemoryRevert,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "requests [change]",
			Short: "List the questions that wait for your decision, or show one",
			Args:  map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory requests"},
				{Comment: "Show one question, also after its decision.", Command: "leapmux memory requests 8f2k"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("all", false, "also list the questions of the last 30 days that do not wait any more")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
			Run:      runMemoryRequests,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "approve <change>",
			Short:   "Accept a waiting memory question",
			Mutates: true,
			Long: `Accept a waiting question from LeapMux, such as linking a repository whose remote URL
changed or deleting an entry whose fact arrived in AGENTS.md. An agent cannot use this command.`,
			Args: map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory approve 8f2k"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("reason", "", "record why you accepted the question")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
			Run:      runMemoryApprove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "deny <change>",
			Short:   "Decline a waiting memory question",
			Mutates: true,
			Long:    "Decline a waiting question from LeapMux. An agent cannot use this command.",
			Args:    map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory deny 8f2k"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("reason", "", "record why you declined the question")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
			Run:      runMemoryDeny,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "snooze <id>",
			Short:   "Hide a waiting question or active notice for some time",
			Mutates: true,
			Long: `Hide a waiting question or an active post-change notice from Needs Attention. It returns
after the time. An agent cannot use this command.`,
			Args: map[string]string{"id": memorySnoozeHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory snooze 8f2k --duration 2h"},
				{Command: "leapmux memory snooze r-8f2k --off"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Duration("duration", defaultMemorySnooze, "how long to hide the item")
				fs.Bool("off", false, "show the item again now")
				workerFlag(fs)
			},
			Complete: completeMemorySnooze,
			Run:      runMemorySnooze,
		}),
		cli.Group("instructions", "Read and change what every agent of a level must follow",
			cli.NewLeaf(cli.Leaf{
				Use:   "get <level>",
				Short: "Show the instructions of a level",
				Args:  map[string]string{"level": memoryTargetHelp},
				Examples: []cli.Example{
					{Command: "leapmux memory instructions get user"},
					{Command: "leapmux memory instructions get repository"},
				},
				Flags:    workerFlag,
				Complete: completeMemoryLevelArgument,
				Run:      runMemoryInstructionsGet,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:     "edit <level> [text]",
				Short:   "Change the instructions of a level",
				Mutates: true,
				Long: `Change the instructions of a level. Without a text, the command opens your editor. When
an agent runs this command, the change applies at once and appears in Needs Attention for
review and restore.`,
				Args: map[string]string{"level": memoryTargetHelp, "text": memoryTextHelp},
				Examples: []cli.Example{
					{Command: `leapmux memory instructions edit user "Answer in English."`},
					{Command: "leapmux memory instructions edit repository --clear"},
				},
				Flags: func(fs *pflag.FlagSet) {
					fs.String("file", "", `read the text from this file, or from stdin with "-"`)
					fs.Bool("clear", false, "remove the instructions")
					workerFlag(fs)
				},
				Complete: completeMemoryLevelArgument,
				Run:      runMemoryInstructionsEdit,
			}),
		),
		cli.NewLeaf(cli.Leaf{
			Use:     "set-file <entry>",
			Short:   "Report the passage of AGENTS.md that holds an entry now",
			Mutates: true,
			Long: `Report the passage of an AGENTS.md or a CLAUDE.md that holds the fact of an entry now.
When the passage arrives on the default branch, LeapMux deletes the entry or asks the
user, because the file then holds the fact.`,
			Args: map[string]string{"entry": memoryEntryHelp},
			Examples: []cli.Example{
				{Command: `leapmux memory set-file 8f2k --path AGENTS.md --passage "- The test database needs port 5433, because 5432 belongs to the main one."`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("path", "", "the file, absolute or relative to the present folder")
				cli.MarkRequired(fs, "path")
				fs.String("passage", "", "the whole sentence or list item that holds the fact")
				cli.MarkRequired(fs, "passage")
				fs.String("branch", "", "the branch that holds the passage (default: the present branch of the checkout)")
				fs.String("task", "", "the task, as the prompt of the task gives it")
				workerFlag(fs)
			},
			Complete: completeMemoryEntries,
			Run:      runMemorySetFile,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "link <repository-a> <repository-b>",
			Short:   "Let the agents of two repositories read the entries of both",
			Mutates: true,
			Long: `Let the agents of two repositories read the entries of both, such as a repository that
moved to another host. New entries stay with the repository where the agent works. An
agent cannot use this command.`,
			Args: map[string]string{
				"repository-a": "The path or the key of the first repository.",
				"repository-b": "The path or the key of the second repository.",
			},
			Examples: []cli.Example{
				{Command: "leapmux memory link github.com/acme/app git.example.com/acme/app"},
			},
			Flags: workerFlag,
			Run:   runMemoryLink,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "unlink <repository>",
			Short:   "Separate a repository from the ones that it is linked with",
			Mutates: true,
			Long:    "Separate a repository from the ones that it is linked with. An agent cannot use this command.",
			Args:    map[string]string{"repository": "The path or the key of the repository."},
			Examples: []cli.Example{
				{Command: "leapmux memory unlink github.com/acme/app"},
			},
			Flags: workerFlag,
			Run:   runMemoryUnlink,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "status",
			Short:            "Show the settings of the shared memory, and which machines have it",
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux memory status"},
			},
			Flags: workerFlag,
			Run:   runMemoryStatus,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "enable",
			Short:            "Turn the shared memory on",
			Mutates:          true,
			QuietUnsupported: true,
			Long:             contracts.MemorySwitchText + "\n\nWhen an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.",
			Examples: []cli.Example{
				{Command: "leapmux memory enable"},
			},
			Flags: workerFlag,
			Run:   func(inv *cli.Invocation) (any, error) { return switchMemory(inv, true) },
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "disable",
			Short:            "Turn the shared memory off, and keep its entries",
			Mutates:          true,
			QuietUnsupported: true,
			Long: `Turn the shared memory off. The entries stay, and "memory enable" brings them back to
the agents. A role still gives its instructions, and an agent can still read the roles.
Agents that LeapMux starts then use their own memories again. When an agent runs this
command, the change applies at once and appears in Needs Attention for review and restore.`,
			Examples: []cli.Example{
				{Command: "leapmux memory disable"},
			},
			Flags: workerFlag,
			Run:   func(inv *cli.Invocation) (any, error) { return switchMemory(inv, false) },
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "export",
			Short:            "Write the shared memory to a file that you can read and import",
			QuietUnsupported: true,
			Long: `Write the shared memory as Markdown: the entries, the instructions, the roles, and the
linked repositories. Without --level, the file has all of it. "memory import" reads the
file back.`,
			Examples: []cli.Example{
				{Command: "leapmux memory export --output memory.md"},
				{Command: "leapmux memory export --level repository:github.com/acme/app"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArray("level", nil, "export only this level; repeat it for several: "+memoryLevelHelp)
				fs.String("output", "", "write the file here (default: standard output)")
				workerFlag(fs)
			},
			FlagComplete: levelComplete,
			Run:          runMemoryExport,
		}),
		newMemoryImportLeaf(workerFlag),
		newMemoryIncorporateCommand(),
		newMemoryTidyLeaf(workerFlag),
		newMemoryTidyNextLeaf(workerFlag),
		newMemoryCheckLeaf(workerFlag),
	)
	// In a tab, a call with --hub would act as the user, and the rules for an agent would not hold.
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}
