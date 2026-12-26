package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/unifieddiff"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The `memory` group reads and changes the shared memory: the entries, the instructions, and the
// questions of the agents. An agent uses the same commands. The Worker decides what an agent may do,
// and which of its changes the user must allow.

// minMemoryPrefix is the shortest prefix of the ID of an entry, a question, or a role.
const minMemoryPrefix = memory.MinIDPrefix

const (
	memoryEntryHelp   = `The entry's id, as "memory list" prints it, or a unique prefix of at least 4 characters. "<entry>@<revision>" states the version that you read.`
	memoryRequestHelp = `The id of the change that waits, as "memory requests" prints it, or a unique prefix of at least 4 characters.`
	memoryTextHelp    = `The text, or "-" to read it from standard input.`
	memoryTargetHelp  = `The level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:<path or key>", "workspace:<workspace>", or "role:<role>".`
)

const defaultMemorySnooze = 30 * time.Minute

func addMemoryWorkerFlag(fs *pflag.FlagSet) {
	fs.String("worker", "", "the Worker that answers (id, unique prefix, or name:<name>; default: the Worker of the tab, else the first online one)")
}

func newMemoryCommand() *cobra.Command {
	askFlag := func(fs *pflag.FlagSet) {
		fs.String("ask", "", "let the user decide about the change, and give the reason; only for an agent")
	}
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
			Long: `Save a new entry in the shared memory. Without --level, an agent saves the entry in
its workspace, and a user saves it for every agent.

A change that needs the decision of the user waits. The command says so and ends with
exit code 0.`,
			Args: map[string]string{"text": memoryTextHelp},
			Examples: []cli.Example{
				{Command: `leapmux memory create "The test database needs port 5433." --title "Port of the test database"`},
				{Command: `leapmux memory create --file note.md --title "Release steps" --level repository`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("title", "", "the title of the entry")
				cli.MarkRequired(fs, "title")
				levelFlag(fs, "where the entry belongs: "+memoryLevelHelp)
				fs.String("file", "", `read the text from this file, or from stdin with "-"`)
				askFlag(fs)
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
passage with --replace and --with. The old passage must occur exactly once.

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
				askFlag(fs)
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
				askFlag(fs)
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
			Flags: func(fs *pflag.FlagSet) {
				askFlag(fs)
				workerFlag(fs)
			},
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
			Flags: func(fs *pflag.FlagSet) {
				askFlag(fs)
				workerFlag(fs)
			},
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
				askFlag(fs)
				workerFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{"to": completeMemoryLevel},
			Complete:     completeMemoryEntries,
			Run:          runMemoryRestore,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "requests [change]",
			Short: "List the changes that wait for your decision, or show one",
			Args:  map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory requests"},
				{Comment: "Show one change, also after its decision.", Command: "leapmux memory requests 8f2k"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("all", false, "also list the decided changes of the last 30 days")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
			Run:      runMemoryRequests,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "approve <change> [text]",
			Short:   "Allow a change that an agent asked for",
			Mutates: true,
			Long: `Allow a change that an agent asked for. With a text or --level, the command saves
your version in place of the one that the agent proposed. When the change is about an entry of
another level, this entry stays as it is, and --level gets a new entry with the change. An agent
cannot use this command.`,
			Args: map[string]string{"change": memoryRequestHelp, "text": memoryTextHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory approve 8f2k"},
				{Command: `leapmux memory approve 8f2k "The test database needs port 5433." --level repository`},
			},
			Flags: func(fs *pflag.FlagSet) {
				levelFlag(fs, "save the entry on this level: "+memoryLevelHelp)
				fs.String("file", "", `read the text from this file, or from stdin with "-"`)
				fs.String("reason", "", "tell the agent why")
				workerFlag(fs)
			},
			FlagComplete: levelComplete,
			Complete:     completeMemoryRequests,
			Run:          runMemoryApprove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "deny <change>",
			Short:   "Refuse a change that an agent asked for",
			Mutates: true,
			Long:    "Refuse a change that an agent asked for. An agent cannot use this command.",
			Args:    map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: `leapmux memory deny 8f2k --reason "This holds only on my machine."`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("reason", "", "tell the agent why")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
			Run:      runMemoryDeny,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "snooze <change>",
			Short:   "Hide a change that waits for some time",
			Mutates: true,
			Long: `Hide a change that waits from the list of what needs your attention. It returns after
the time. An agent cannot use this command.`,
			Args: map[string]string{"change": memoryRequestHelp},
			Examples: []cli.Example{
				{Command: "leapmux memory snooze 8f2k --duration 2h"},
				{Command: "leapmux memory snooze 8f2k --off"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Duration("duration", defaultMemorySnooze, "how long to hide the change")
				fs.Bool("off", false, "show the change again now")
				workerFlag(fs)
			},
			Complete: completeMemoryRequests,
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
				Long: `Change the instructions of a level. Without a text, the command opens your editor. An
agent cannot use this command.`,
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
			Use:              "mode <mode>",
			Short:            "Set who decides about the changes of the agents",
			Mutates:          true,
			QuietUnsupported: true,
			Long: `Set who decides about a change of the shared memory that an agent makes. With "smart",
the user decides about a change that reaches many agents or that changes a confirmed
entry. With "bypass", every change is saved at once.

This does not change what an agent may run. For that, use leapmux agent set --permissions.
An agent cannot use this command.`,
			Args: map[string]string{"mode": `The mode: "smart" or "bypass".`},
			Examples: []cli.Example{
				{Command: "leapmux memory mode smart"},
			},
			Flags: workerFlag,
			Complete: func(_ *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
				return completeWords(enumTokens(leapmuxv1.MemoryMode_MEMORY_MODE_UNSPECIFIED), word), cobra.ShellCompDirectiveNoFileComp
			},
			Run: runMemoryMode,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "enable",
			Short:            "Turn the shared memory on",
			Mutates:          true,
			QuietUnsupported: true,
			Long:             contracts.MemorySwitchText + "\n\nAn agent cannot use this command.",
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
Agents that LeapMux starts then use their own memories again. An agent cannot use this
command.`,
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
	)
	// In a tab, a call with --hub would act as the user, and the rules for an agent would not hold.
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}

// ---------------------------------------------------------------------------
// Entries
// ---------------------------------------------------------------------------

// The states of an entry.
const (
	memorySaved         = "saved"
	memoryWaits         = "waiting"
	memoryWaitsForHub   = "waiting_for_hub"
	memoryEntryDeleted  = "deleted"
	agentHasPresent     = "yes"
	agentHasOlder       = "older"
	agentGetsItNext     = "with its next input"
	agentGetsItNoLonger = "no longer"
)

// memoryActor is who changed an entry.
type memoryActor struct {
	// Kind is "user" or "agent".
	Kind     string `json:"kind"`
	AgentID  string `json:"agent_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	Title    string `json:"title,omitempty"`
	name     string
}

var _ cli.TextValuer = memoryActor{}

func (a memoryActor) TextValue() string { return a.name }

func memoryActorOf(actor *leapmuxv1.ChangeActor) *memoryActor {
	switch a := actor.GetActor().(type) {
	case *leapmuxv1.ChangeActor_User:
		return &memoryActor{Kind: "user", name: "you"}
	case *leapmuxv1.ChangeActor_Agent:
		name := agentProviderName(a.Agent.GetProvider())
		if title := a.Agent.GetTitle(); title != "" && title != name {
			name += " (" + title + ")"
		}
		return &memoryActor{
			Kind: "agent", AgentID: a.Agent.GetAgentId(), Provider: agentlabels.CLIAlias(a.Agent.GetProvider()), Title: a.Agent.GetTitle(),
			name: cmp.Or(name, "an agent"),
		}
	default:
		return nil
	}
}

// memoryEntry is one entry in a result.
type memoryEntry struct {
	ID    string         `json:"id" table:"ID,short"`
	Title string         `json:"title" table:"TITLE"`
	Level memoryLevelRef `json:"level" table:"LEVEL"`
	Text  string         `json:"text"`
	// Revision is absent for a new entry that did not reach the Hub yet.
	Revision uint64 `json:"revision,omitempty" table:"REV"`
	ChangeID string `json:"change_id"`
	// State is "saved", "waiting_for_hub", or "deleted".
	State string `json:"state" table:"STATE,state"`
	// AgentHas belongs to --agent.
	AgentHas  string       `json:"agent_has,omitempty" table:"AGENT HAS"`
	Confirmed bool         `json:"confirmed,omitempty"`
	ChangedBy *memoryActor `json:"changed_by,omitempty" table:"BY"`
	ChangedAt string       `json:"changed_at,omitempty" table:"CHANGED,dim"`
	// RequestID is a change of this entry that waits for the user.
	RequestID      string         `json:"request_id,omitempty"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	Passage        *memoryPassage `json:"passage,omitempty"`
}

// memoryPassage is the place of the fact in a file.
type memoryPassage struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Passage    string `json:"passage"`
	// DefaultBranch is where LeapMux looks for the passage. It is empty while no machine with a clone
	// looked.
	DefaultBranch string `json:"default_branch,omitempty"`
	// FileChanged: the file changed on the default branch after the report, without the passage.
	FileChanged bool `json:"file_changed,omitempty"`
}

func memoryPassageOf(p *leapmuxv1.MemoryFilePassage) *memoryPassage {
	return &memoryPassage{
		Repository: p.GetRepositoryKey(), Path: p.GetPath(), Branch: p.GetBranch(), Passage: p.GetPassage(),
		DefaultBranch: p.GetDefaultBranch(), FileChanged: p.GetFileChanged(),
	}
}

func (p memoryPassage) TextValue() string {
	switch text := p.Path + " on " + p.Branch; {
	case p.FileChanged:
		return text + ". The file changed on " + p.DefaultBranch + " without this passage, so look at it"
	case p.DefaultBranch != "":
		return text + ", not on " + p.DefaultBranch + " yet"
	default:
		return text
	}
}

func (m *memoryCall) entry(view *leapmuxv1.MemoryEntryView) memoryEntry {
	entry := memoryEntry{
		ID: view.GetEntryId(), Title: view.GetEntry().GetTitle(), Level: m.levelRef(view.GetEntry().GetLevel()), Text: view.GetEntry().GetText(),
		Revision: view.GetRevision(), ChangeID: view.GetChangeId(), State: memorySaved, Confirmed: view.GetEntry().GetConfirmed(),
		ChangedBy: memoryActorOf(view.GetChangedBy()), ChangedAt: formatTime(view.GetChangedAt()), RequestID: view.GetWaitingRequestId(),
		RunningReaders: view.GetRunningReaders(),
	}
	switch {
	case view.GetDeleted():
		entry.State = memoryEntryDeleted
	case view.GetWaiting():
		entry.State = memoryWaitsForHub
	}
	if p := view.GetEntry().GetPassage(); p != nil {
		entry.Passage = memoryPassageOf(p)
	}
	return entry
}

// memoryList is the result of `memory list`.
type memoryList struct {
	Entries []memoryEntry `json:"entries"`
}

func (l memoryList) DefaultHiddenColumns() []string {
	if slices.ContainsFunc(l.Entries, func(e memoryEntry) bool { return e.AgentHas != "" }) {
		return nil
	}
	return []string{"agent_has"}
}

func runMemoryList(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevels(inv.StringArray("level"))
	if err != nil {
		return nil, err
	}
	agent := strings.TrimSpace(stringFlag(inv, "agent"))
	switch {
	case inv.Changed("agent") && agent == "":
		return nil, cli.Usagef("--agent is empty")
	case agent != "" && inv.Changed("worker"):
		return nil, cli.Usagef("--worker does not apply with --agent, because only the Worker of the agent can answer")
	}
	result := memoryList{Entries: []memoryEntry{}}
	off := false
	list := func(m *memoryCall, agentID string) error {
		levels, err := m.levels(stated)
		if err != nil {
			return err
		}
		resp := &leapmuxv1.ListMemoryResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{
			Levels: levels, AgentId: agentID, Search: stringFlag(inv, "search"), IncludeDeleted: boolFlag(inv, "deleted"),
		}, resp); err != nil {
			return err
		}
		m.noteOldCopy()
		m.names.gone = resp.GetGoneLevels()
		enabled, _ := m.knownSettings(resp.GetState())
		off = enabled != nil && !*enabled
		for _, view := range resp.GetEntries() {
			entry := m.entry(view)
			if agentID != "" {
				entry.AgentHas = agentHas(view)
			}
			result.Entries = append(result.Entries, entry)
		}
		return nil
	}
	if agent != "" {
		err = withMemoryOfAgent(inv, agent, list)
	} else {
		err = withMemory(inv, func(m *memoryCall) error { return list(m, "") })
	}
	if err != nil {
		return nil, err
	}
	if off {
		_ = inv.Printer.Notice(`The shared memory is off, so no agent reads these entries. Turn it on with "leapmux memory enable".`)
	}
	return result, nil
}

// knownSettings returns the switch and the mode, or nothing when the machine does not know them.
func (m *memoryCall) knownSettings(state *leapmuxv1.MemoryState) (enabled *bool, mode string) {
	if m.machine.status() == storeWaitsForFirst {
		return nil, ""
	}
	return new(state.GetEnabled()), enumToken(state.GetMode())
}

func agentHas(view *leapmuxv1.MemoryEntryView) string {
	switch {
	case view.GetLost():
		return agentGetsItNoLonger
	case view.GetHeldChangeId() == "":
		return agentGetsItNext
	case view.GetHeldChangeId() != view.GetChangeId():
		return agentHasOlder
	default:
		return agentHasPresent
	}
}

// memoryHandle is an entry as the user wrote it: "<id>" or "<id>@<version>".
type memoryHandle struct {
	id, version string
}

func readMemoryHandle(raw string) (memoryHandle, error) {
	entry, version, hasVersion := strings.Cut(raw, "@")
	handle, err := normalizeIDHandle(entry, "entry id")
	if err != nil {
		return memoryHandle{}, err
	}
	version = strings.TrimSpace(version)
	if hasVersion && version == "" {
		return memoryHandle{}, cli.Usagef("%q has no revision after the @", raw)
	}
	return memoryHandle{id: handle, version: version}, nil
}

func readMemoryHandles(raw []string) ([]memoryHandle, error) {
	handles := make([]memoryHandle, len(raw))
	for i, one := range raw {
		var err error
		if handles[i], err = readMemoryHandle(one); err != nil {
			return nil, err
		}
	}
	return handles, nil
}

// foundEntry is an entry that a command found, with the version that the user stated.
type foundEntry struct {
	view *leapmuxv1.MemoryEntryView
	// expected is the change of the version that the user stated, or "".
	expected string
}

// findEntries finds the entries of the command line. One list serves each entry that it has.
func (m *memoryCall) findEntries(handles []memoryHandle) ([]foundEntry, error) {
	resp := &leapmuxv1.ListMemoryResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{IncludeDeleted: true}, resp); err != nil {
		return nil, err
	}
	found := make([]foundEntry, len(handles))
	for i, handle := range handles {
		view, err := findMemoryEntry(m.call, resp.GetEntries(), handle.id)
		if err != nil {
			return nil, err
		}
		found[i].view = view
		if handle.version != "" {
			version, err := m.version(view, handle.version)
			if err != nil {
				return nil, err
			}
			found[i].expected = version.GetChangeId()
		}
	}
	return found, nil
}

// findMemoryEntry finds an entry by its ID, or by a prefix of its ID. The list of an agent has only what
// it gets, and the agent can read each other entry too, so the Worker looks for one that is not there.
func findMemoryEntry(call workerCaller, entries []*leapmuxv1.MemoryEntryView, handle string) (*leapmuxv1.MemoryEntryView, error) {
	view, matches, ok := lookupByIDPrefixMin(entries, handle, minMemoryPrefix, (*leapmuxv1.MemoryEntryView).GetEntryId)
	if ok {
		return view, nil
	}
	if len(matches) == 0 {
		resp := &leapmuxv1.GetMemoryEntryResponse{}
		err := call(leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: handle}, resp)
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return nil, err
		}
		if resp.GetEntry() != nil {
			return resp.GetEntry(), nil
		}
		matches = resp.GetMatches()
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "the shared memory has no entry %s", handle).
			WithHint(`list the entries with "leapmux memory list", and the deleted ones with --deleted`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d entries", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetEntryId(), Kind: "entry", Title: match.GetEntry().GetTitle()})
	}
	return nil, e
}

func (m *memoryCall) history(entryID string) ([]*leapmuxv1.MemoryEntryView, error) {
	resp := &leapmuxv1.GetMemoryEntryResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: entryID, History: true}, resp)
	return resp.GetHistory(), err
}

// version finds a version of an entry by its number, by its change ID, or by a prefix of that ID. Two
// versions can have one number after a restored backup, so the number alone can be ambiguous.
func (m *memoryCall) version(view *leapmuxv1.MemoryEntryView, stated string) (*leapmuxv1.MemoryEntryView, error) {
	history, err := m.history(view.GetEntryId())
	if err != nil {
		return nil, err
	}
	matches := slices.DeleteFunc(slices.Clone(history), func(v *leapmuxv1.MemoryEntryView) bool {
		return strconv.FormatUint(v.GetRevision(), 10) != stated && (len(stated) < minMemoryPrefix || !strings.HasPrefix(v.GetChangeId(), stated))
	})
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return nil, cli.Newf(cli.CodeNotFound, "entry %s has no version %s", cli.ShortID(view.GetEntryId()), stated).
			WithHint("list its versions: leapmux memory get %s --history", cli.ShortID(view.GetEntryId()))
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "entry %s has %d versions with the number %s", cli.ShortID(view.GetEntryId()), len(matches), stated).
		WithHint("give the change id in place of the number, such as %s@%s", cli.ShortID(view.GetEntryId()), cli.ShortID(matches[0].GetChangeId()))
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetChangeId(), Kind: "version", Title: match.GetEntry().GetTitle()})
	}
	return nil, e
}

// memoryEntryDetail is the result of `memory get`.
type memoryEntryDetail struct {
	memoryEntry
	// History has the versions, the newest first.
	History []memoryEntry `json:"history,omitempty"`
}

func (d memoryEntryDetail) RenderText(w io.Writer) error {
	var b strings.Builder
	line := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", key, termsanitize.SingleLine(value))
		}
	}
	fmt.Fprintf(&b, "%s\n", termsanitize.SingleLine(d.Title))
	line("id", d.ID)
	line("level", d.Level.shown)
	line("version", memoryVersionLine(d.memoryEntry))
	if d.State != memorySaved {
		line("state", d.State)
	}
	if d.Confirmed {
		line("confirmed", "yes")
	}
	if d.Passage != nil {
		line("passage", d.Passage.TextValue())
	}
	if d.RequestID != "" {
		line("waiting change", cli.ShortID(d.RequestID))
	}
	fmt.Fprintf(&b, "\n%s\n", termsanitize.Text(d.Text))
	for i := 1; i < len(d.History); i++ {
		newer, older := d.History[i-1], d.History[i]
		fmt.Fprintf(&b, "\nChanges of %s:\n%s", memoryVersionLine(newer), memoryDiff(older, newer))
		if i == len(d.History)-1 {
			fmt.Fprintf(&b, "\nThe earliest known version is %s.\n", memoryVersionLine(older))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// memoryVersionLine describes one version, such as "revision 3 by Codex, 2026-12-26T05:00:00Z (3kf82m1q)".
func memoryVersionLine(e memoryEntry) string {
	line := "not sent yet"
	if e.Revision > 0 {
		line = "revision " + strconv.FormatUint(e.Revision, 10)
	}
	if e.ChangedBy != nil {
		line += " by " + e.ChangedBy.name
	}
	if e.ChangedAt != "" {
		line += ", " + e.ChangedAt
	}
	return line + " (" + cli.ShortID(e.ChangeID) + ")"
}

func memoryDiff(older, newer memoryEntry) string {
	whole := func(e memoryEntry) string {
		return "title: " + e.Title + "\nlevel: " + e.Level.shown + "\nstate: " + strings.Replace(e.State, memoryWaitsForHub, memorySaved, 1) + "\n\n" + e.Text + "\n"
	}
	return termsanitize.Text(unifieddiff.UnifiedDiff(cli.ShortID(older.ChangeID), cli.ShortID(newer.ChangeID), whole(older), whole(newer)))
}

func runMemoryGet(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	var result memoryEntryDetail
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{{id: handle.id}})
		if err != nil {
			return err
		}
		view := found[0].view
		if handle.version != "" {
			if view, err = m.version(view, handle.version); err != nil {
				return err
			}
		}
		result.memoryEntry = m.entry(view)
		if boolFlag(inv, "history") {
			history, err := m.history(view.GetEntryId())
			if err != nil {
				return err
			}
			for _, version := range history {
				result.History = append(result.History, m.entry(version))
			}
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Changes of the entries
// ---------------------------------------------------------------------------

// memoryChange is what became of one change.
type memoryChange struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// State is "saved", "waiting" for the user, or "waiting_for_hub".
	State string `json:"state"`
	// RequestID is the question that waits for the user.
	RequestID string         `json:"request_id,omitempty"`
	Level     memoryLevelRef `json:"level"`
	Revision  uint64         `json:"revision,omitempty"`
	ChangeID  string         `json:"change_id,omitempty"`
	verb      string
}

func (c memoryChange) lines() []string {
	switch c.State {
	case memoryWaits:
		return []string{fmt.Sprintf("%s: This change waits for the user. See the decision with: leapmux memory requests %s", c.Title, cli.ShortID(c.RequestID))}
	case memoryWaitsForHub:
		return []string{
			fmt.Sprintf("%s %s: %s", c.verb, cli.ShortID(c.ID), c.Title),
			"Saved on this machine. LeapMux sends it to your other machines when it reaches the Hub.",
		}
	default:
		return []string{fmt.Sprintf("%s %s: %s", c.verb, cli.ShortID(c.ID), c.Title)}
	}
}

// memoryChanged is the result of a command that changes one entry.
type memoryChanged struct {
	memoryChange
	// RunningReaders counts the running agents that have read the old text.
	RunningReaders uint32 `json:"running_readers,omitempty"`
	next           string
}

func (c memoryChanged) RenderText(w io.Writer) error {
	return writeMemoryLines(w, c.lines(), c.RunningReaders, c.next)
}

func (c memoryChanged) QuietLines() []string { return []string{c.ID} }

// memoryChangedEntries is the result of a command that changes several entries.
type memoryChangedEntries struct {
	Entries        []memoryChange `json:"entries"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	next           string
}

func (c memoryChangedEntries) RenderText(w io.Writer) error {
	var lines []string
	for _, entry := range c.Entries {
		lines = append(lines, entry.lines()...)
	}
	return writeMemoryLines(w, lines, c.RunningReaders, c.next)
}

func writeMemoryLines(w io.Writer, lines []string, readers uint32, next string) error {
	if text := countedAgents(readers, "1 running agent has read the old text. It gets the change with its next input.",
		"%d running agents have read the old text. They get the change with their next input."); text != "" {
		lines = append(lines, text)
	}
	if next != "" {
		lines = append(lines, next)
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

// memoryConflict is what a command prints for a change that does not fit the present entry. It holds the
// present entries, because nothing of their batch was saved.
type memoryConflict struct {
	Present []memoryEntry `json:"present"`
	// Entries and RunningReaders belong to the earlier batches, which are saved.
	Entries        []memoryChange `json:"entries,omitempty"`
	RunningReaders uint32         `json:"running_readers,omitempty"`
	next           string
	// yours is the text that the user gave, so that it is not lost.
	yours string
}

// QuietLines has only what the command changed, because a script takes each line for that.
func (c memoryConflict) QuietLines() []string {
	ids := make([]string, len(c.Entries))
	for i, entry := range c.Entries {
		ids[i] = entry.ID
	}
	return ids
}

func (c memoryConflict) RenderText(w io.Writer) error {
	var b strings.Builder
	if len(c.Entries) > 0 {
		if err := (memoryChangedEntries{Entries: c.Entries, RunningReaders: c.RunningReaders, next: c.next}).RenderText(&b); err != nil {
			return err
		}
		b.WriteByte('\n')
	}
	for _, entry := range c.Present {
		fmt.Fprintf(&b, "The present text of %s, %s:\n\n%s\n\n%s\n\n", cli.ShortID(entry.ID), memoryVersionLine(entry), termsanitize.SingleLine(entry.Title), termsanitize.Text(entry.Text))
	}
	if c.yours != "" {
		fmt.Fprintf(&b, "Your text:\n\n%s\n\n", termsanitize.Text(c.yours))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// memoryWrite is a change of entries by one command.
type memoryWrite struct {
	changes []*leapmuxv1.MemoryEntryChange
	verb    string
	// yours is the text of the user for a conflict, and conflict its reason.
	yours, conflict string
	// edited says that the user wrote yours in an editor. The file of the editor is gone.
	edited bool
	next   string
	// countReaders says that running agents can have read the old text.
	countReaders bool
	// ask is the reason why the user must decide, or "".
	ask string
}

// readAskReason reads --ask, before the command connects to anything.
func readAskReason(inv *cli.Invocation) (string, error) {
	ask := strings.TrimSpace(stringFlag(inv, "ask"))
	if inv.Changed("ask") && ask == "" {
		return "", cli.Usagef("--ask needs a reason")
	}
	return ask, nil
}

// change makes the changes. Two changes of one entry have one result. Each batch is saved completely or not
// at all, so a failure of a later one leaves the earlier ones saved. The command then prints them before the
// failure.
func (m *memoryCall) change(write memoryWrite) (memoryChangedEntries, error) {
	result := memoryChangedEntries{Entries: []memoryChange{}, next: write.next}
	var changed []*leapmuxv1.MemoryEntryView
	var failure error
	var conflict memoryConflict
	for batch := range slices.Chunk(write.changes, contracts.MemoryLimitsChangesPerBatch) {
		resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
		failure = m.call(leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{
			ChangeId: newChangeID(), Changes: batch, AskReason: write.ask,
		}, resp)
		if failure == nil {
			conflict, failure = m.conflictOf(write, resp.GetResults(), len(result.Entries) > 0)
		}
		if failure != nil {
			failure = partialFailure(result.Entries, len(write.changes), len(batch), failure)
			break
		}
		for i, r := range resp.GetResults() {
			if slices.ContainsFunc(result.Entries, func(c memoryChange) bool { return c.ID == batch[i].GetEntryId() }) {
				continue
			}
			view := r.GetEntry()
			title, level := view.GetEntry().GetTitle(), view.GetEntry().GetLevel()
			if view == nil { // A new entry that waits for the user does not exist yet.
				title, level = batch[i].GetAdd().GetTitle(), batch[i].GetAdd().GetLevel()
			}
			one := memoryChange{
				ID: batch[i].GetEntryId(), Title: title, Level: m.levelRef(level), Revision: view.GetRevision(), ChangeID: view.GetChangeId(),
				State: memorySaved, RequestID: r.GetRequestId(), verb: write.verb,
			}
			switch {
			case r.GetOutcome() == leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_WAITING:
				one.State = memoryWaits
			case view.GetWaiting():
				one.State = memoryWaitsForHub
			}
			if one.State != memoryWaits && view != nil {
				changed = append(changed, view)
			}
			result.Entries = append(result.Entries, one)
		}
	}
	if write.countReaders && len(changed) > 0 {
		result.RunningReaders = m.runningReaders(changed)
	}
	if len(changed) == 0 {
		result.next = ""
	}
	switch {
	case len(conflict.Present) > 0:
		conflict.Entries, conflict.RunningReaders, conflict.next = result.Entries, result.RunningReaders, result.next
		failure = m.inv.Printer.PartialResult(conflict, failure)
	case failure != nil && len(result.Entries) > 0:
		failure = m.inv.Printer.PartialResult(result, failure)
	case failure != nil && write.edited:
		showUnsavedText(m.inv, write.yours)
	}
	return result, failure
}

// partialFailure puts what the earlier batches did before the reason why the next one, with size changes,
// is not saved. Without an earlier batch, it returns the failure as it is.
func partialFailure(done []memoryChange, total, size int, failure error) error {
	if len(done) == 0 {
		return failure
	}
	waiting := 0
	for _, change := range done {
		if change.State == memoryWaits {
			waiting++
		}
	}
	text := fmt.Sprintf("Changed %d of %d entries", len(done)-waiting, total)
	if waiting > 0 {
		text += fmt.Sprintf(", and %s for the user", pluralize(waiting, "change waits", "changes wait"))
	}
	out := *cli.FromError(failure)
	if hasNoAnswer(failure) {
		text += fmt.Sprintf(". Nobody knows whether the next %d are saved: ", size)
	} else {
		text += ". "
	}
	out.Message = text + out.Message
	return &out
}

// hasNoAnswer reports whether a call failed without an answer of the Worker, so that nobody knows what the
// Worker did.
func hasNoAnswer(err error) bool {
	var coded *codedRPCError
	return errors.As(err, &coded) && coded.Code != stageRPCError
}

// showUnsavedText prints a text from an editor that could not be saved, so that it is not lost.
func showUnsavedText(inv *cli.Invocation, text string) {
	_ = inv.Printer.Notice("Your text:\n\n%s\n", text)
}

// conflictOf returns the present entries of a batch that did not fit, and the failure. later says that
// earlier batches are saved.
func (m *memoryCall) conflictOf(write memoryWrite, results []*leapmuxv1.MemoryChangeResult, later bool) (memoryConflict, error) {
	conflict := memoryConflict{yours: write.yours}
	for _, r := range results {
		if r.GetOutcome() == leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT {
			conflict.Present = append(conflict.Present, m.entry(r.GetEntry()))
		}
	}
	if len(conflict.Present) == 0 {
		return conflict, nil
	}
	first := cli.ShortID(conflict.Present[0].ID)
	reason := cmp.Or(write.conflict, "entry "+first+" changed since you read it, so nothing is saved")
	if later {
		reason = "Entry " + first + " changed since you read it, so the other ones are not saved."
	}
	return conflict, cli.Newf(cli.CodeConflict, "%s", reason).WithHint("read it again: leapmux memory get %s", first)
}

// changeOne is change for one entry.
func (m *memoryCall) changeOne(write memoryWrite) (memoryChanged, error) {
	result, err := m.change(write)
	if err != nil {
		return memoryChanged{}, err
	}
	return memoryChanged{memoryChange: result.Entries[0], RunningReaders: result.RunningReaders, next: result.next}, nil
}

func requireMemoryTitle(inv *cli.Invocation) (string, error) {
	title := strings.TrimSpace(stringFlag(inv, "title"))
	if inv.Changed("title") && title == "" {
		return "", cli.Usagef("--title is empty")
	}
	return title, nil
}

func runMemoryCreate(inv *cli.Invocation) (any, error) {
	title, err := requireMemoryTitle(inv)
	if err != nil {
		return nil, err
	}
	stated := statedMemoryLevel{}
	if inv.Changed("level") {
		if stated, err = readMemoryLevel(stringFlag(inv, "level")); err != nil {
			return nil, err
		}
	}
	ask, err := readAskReason(inv)
	if err != nil {
		return nil, err
	}
	text, err := inputText(inv, "text")
	if err != nil {
		return nil, err
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		if stated.kind == "" {
			stated.kind = m.defaultLevel()
		}
		level, err := m.level(stated, true)
		if err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Saved", ask: ask, changes: []*leapmuxv1.MemoryEntryChange{{
			EntryId: newChangeID(), Change: &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: title, Text: text, Level: level}},
		}}})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// defaultLevel is the level of a new entry without --level: the workspace of an agent, because its
// first findings belong to its task, and otherwise the user.
func (m *memoryCall) defaultLevel() string {
	if isAgentTab() {
		return levelWorkspace
	}
	return levelUser
}

func runMemoryEdit(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	title, err := requireMemoryTitle(inv)
	if err != nil {
		return nil, err
	}
	edit := &leapmuxv1.MemoryTextEdit{}
	if title != "" {
		edit.Title = &title
	}
	ask, err := readAskReason(inv)
	if err != nil {
		return nil, err
	}
	write := memoryWrite{verb: "Changed", countReaders: true, ask: ask}
	hasText := inv.HasArg("text") || inv.Changed("file")
	var ways []string
	for _, way := range []struct {
		name  string
		given bool
	}{{"a text", hasText}, {"--replace", inv.Changed("replace")}, {"--append", inv.Changed("append")}} {
		if way.given {
			ways = append(ways, way.name)
		}
	}
	var editor *cli.Editor
	switch {
	case len(ways) > 1:
		return nil, cli.Usagef("give only one of %s", strings.Join(ways, " and "))
	case inv.Changed("replace") != inv.Changed("with"):
		return nil, cli.Usagef("--replace and --with belong together")
	case hasText:
		if handle.version == "" {
			return nil, cli.Usagef("Give the revision that you read, such as %s@3, or change a part with --replace.", handle.id)
		}
		text, err := inputText(inv, "text")
		if err != nil {
			return nil, err
		}
		edit.Text, write.yours = &leapmuxv1.MemoryTextEdit_FullText{FullText: text}, text
	case inv.Changed("replace"):
		if stringFlag(inv, "replace") == "" {
			return nil, cli.Usagef("--replace is empty")
		}
		edit.Text = &leapmuxv1.MemoryTextEdit_Replacement{Replacement: &leapmuxv1.MemoryTextReplacement{OldText: stringFlag(inv, "replace"), NewText: stringFlag(inv, "with")}}
	case inv.Changed("append"):
		if strings.TrimSpace(stringFlag(inv, "append")) == "" {
			return nil, cli.Usagef("--append is empty")
		}
		edit.Text = &leapmuxv1.MemoryTextEdit_Append{Append: stringFlag(inv, "append")}
	case title == "":
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("missing [text]").
				WithHint(`give the new text, "-" to read stdin, --file, --replace with --with, --append, or --title`)
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		entry := found[0]
		if editor != nil {
			before := entry.view.GetEntry().GetText()
			if entry.expected == "" {
				entry.expected = entry.view.GetChangeId()
			}
			text, err := m.editText(editor, "leapmux-memory.md", before+"\n")
			if err != nil {
				return err
			}
			if text = strings.TrimSpace(text); text == strings.TrimSpace(before) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = memoryEntryDetail{memoryEntry: m.entry(entry.view)}
				return nil
			}
			if text == "" {
				return cli.Usagef("the text is empty, so nothing changed").WithHint("delete the entry: leapmux memory delete %s", cli.ShortID(entry.view.GetEntryId()))
			}
			edit.Text, write.yours, write.edited = &leapmuxv1.MemoryTextEdit_FullText{FullText: text}, text, true
		}
		if edit.GetReplacement() != nil && (entry.expected == "" || entry.expected == entry.view.GetChangeId()) {
			write.conflict = "the passage of --replace does not occur exactly once in entry " + cli.ShortID(entry.view.GetEntryId()) + ", so nothing is saved"
		}
		write.changes = []*leapmuxv1.MemoryEntryChange{{EntryId: entry.view.GetEntryId(), ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: edit}}}
		result, err = m.changeOne(write)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// changeEntries runs a command that makes the same change to each entry of the command line.
func changeEntries(inv *cli.Invocation, write memoryWrite, change func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error)) (any, error) {
	handles, err := readMemoryHandles(inv.Variadic("entry"))
	if err != nil {
		return nil, err
	}
	if write.ask, err = readAskReason(inv); err != nil {
		return nil, err
	}
	var result memoryChangedEntries
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries(handles)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, entry := range found {
			if seen[entry.view.GetEntryId()] {
				continue
			}
			seen[entry.view.GetEntryId()] = true
			one, err := change(m, entry)
			if err != nil {
				return err
			}
			one.EntryId = entry.view.GetEntryId()
			write.changes = append(write.changes, one)
		}
		result, err = m.change(write)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryMove(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(stringFlag(inv, "to"))
	if err != nil {
		return nil, err
	}
	var level *leapmuxv1.MemoryLevel
	return changeEntries(inv, memoryWrite{verb: "Moved"}, func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		if level == nil {
			var err error
			if level, err = m.level(stated, true); err != nil {
				return nil, err
			}
		}
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: level}}, nil
	})
}

func runMemoryDelete(inv *cli.Invocation) (any, error) {
	write := memoryWrite{verb: "Deleted", countReaders: true, next: "LeapMux keeps a deleted entry for 30 days. Bring it back with: leapmux memory restore <entry>"}
	return changeEntries(inv, write, func(_ *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: entry.expected, Change: &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}}, nil
	})
}

func runMemoryUndo(inv *cli.Invocation) (any, error) {
	return changeEntries(inv, memoryWrite{verb: "Undone", countReaders: true}, func(m *memoryCall, entry foundEntry) (*leapmuxv1.MemoryEntryChange, error) {
		if err := m.checkUndo(entry.view); err != nil {
			return nil, err
		}
		// Without a stated version, the command undoes the change that it just read, and no later one.
		return &leapmuxv1.MemoryEntryChange{ExpectedChangeId: cmp.Or(entry.expected, entry.view.GetChangeId()), Change: &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}}}, nil
	})
}

// checkUndo is checkArrival for an undo. The entry returns to the level of the version before the present
// one. Nothing arrives when that version is a deleted one, and when the entry has none.
func (m *memoryCall) checkUndo(present *leapmuxv1.MemoryEntryView) error {
	if present.GetReplacesChangeId() == "" {
		return nil
	}
	history, err := m.history(present.GetEntryId())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(history, func(v *leapmuxv1.MemoryEntryView) bool { return v.GetChangeId() == present.GetReplacesChangeId() })
	if i < 0 || history[i].GetDeleted() { // The Worker refuses an undo to a version that is gone.
		return nil
	}
	return m.checkArrival(present, history[i].GetEntry().GetLevel())
}

func runMemoryRestore(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	ask, err := readAskReason(inv)
	if err != nil {
		return nil, err
	}
	revision := strings.TrimSpace(stringFlag(inv, "revision"))
	if inv.Changed("revision") && revision == "" {
		return nil, cli.Usagef("--revision is empty")
	}
	var stated statedMemoryLevel
	if inv.Changed("to") {
		if stated, err = readMemoryLevel(stringFlag(inv, "to")); err != nil {
			return nil, err
		}
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		view := found[0].view
		if revision == "" && !view.GetDeleted() {
			return cli.Usagef("entry %s is not deleted, so give the version with --revision", cli.ShortID(view.GetEntryId())).
				WithHint("list its versions: leapmux memory get %s --history", cli.ShortID(view.GetEntryId()))
		}
		restore, arrives := &leapmuxv1.MemoryEntryChange_RestoreChangeId{}, view.GetEntry().GetLevel()
		if revision != "" {
			version, err := m.version(view, revision)
			if err != nil {
				return err
			}
			restore.RestoreChangeId = version.GetChangeId()
			arrives = version.GetEntry().GetLevel()
		}
		changes := []*leapmuxv1.MemoryEntryChange{{EntryId: view.GetEntryId(), ExpectedChangeId: found[0].expected, Change: restore}}
		if stated.kind != "" {
			level, err := m.level(stated, true)
			if err != nil {
				return err
			}
			changes = append(changes, &leapmuxv1.MemoryEntryChange{EntryId: view.GetEntryId(), Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: level}})
		} else if err := m.checkArrival(view, arrives); err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Restored", countReaders: true, ask: ask, changes: changes})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemorySetFile(inv *cli.Invocation) (any, error) {
	handle, err := readMemoryHandle(inv.Arg("entry"))
	if err != nil {
		return nil, err
	}
	file, passage := strings.TrimSpace(stringFlag(inv, "path")), strings.TrimSpace(stringFlag(inv, "passage"))
	switch {
	case file == "":
		return nil, cli.Usagef("--path is empty")
	case passage == "":
		return nil, cli.Usagef("--passage is empty")
	case inv.Changed("branch") && strings.TrimSpace(stringFlag(inv, "branch")) == "":
		return nil, cli.Usagef("--branch is empty")
	}
	if !filepath.IsAbs(file) {
		if file, err = filepath.Abs(file); err != nil {
			return nil, cli.Wrap(cli.CodeInternal, err, "find the present folder")
		}
	}
	var result memoryChanged
	err = withMemory(inv, func(m *memoryCall) error {
		info := &leapmuxv1.GetGitInfoResponse{}
		if err := m.call(leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: filepath.Dir(file)}, info); err != nil {
			return err
		}
		if info.GetCheckoutRoot() == "" {
			return cli.Newf(cli.CodeNotFound, "%s is not in a Git checkout", file)
		}
		root, target := slashWorkerPath(info.GetCheckoutRoot()), slashWorkerPath(file)
		relative, inside := relativeWorkerPath(root, target)
		if !inside {
			// The folder can have a second name, such as /tmp for /private/tmp.
			stat := &leapmuxv1.StatFileResponse{}
			if err := m.call(leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: filepath.Dir(file)}, stat); err != nil {
				return err
			}
			if relative, inside = relativeWorkerPath(root, path.Join(slashWorkerPath(stat.GetCanonicalPath()), path.Base(target))); !inside {
				return cli.Newf(cli.CodeNotFound, "%s is not in the checkout %s", file, root)
			}
		}
		branch := cmp.Or(strings.TrimSpace(stringFlag(inv, "branch")), info.GetAttachedBranch())
		if branch == "" {
			return cli.Usagef("the checkout has no branch now, so give it with --branch")
		}
		found, err := m.findEntries([]memoryHandle{handle})
		if err != nil {
			return err
		}
		result, err = m.changeOne(memoryWrite{verb: "Saved the passage of", changes: []*leapmuxv1.MemoryEntryChange{{
			EntryId: found[0].view.GetEntryId(), ExpectedChangeId: found[0].expected,
			Change: &leapmuxv1.MemoryEntryChange_SetPassage{SetPassage: &leapmuxv1.MemoryPassageReport{
				Passage: &leapmuxv1.MemoryFilePassage{RepositoryKey: info.GetRepositoryKey(), Path: relative, Passage: passage, Branch: branch},
				TaskId:  strings.TrimSpace(stringFlag(inv, "task")),
			}},
		}}})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Questions
// ---------------------------------------------------------------------------

// memoryRequest is one change that an agent asked for, or a question of LeapMux itself.
type memoryRequest struct {
	ID string `json:"id" table:"ID,short"`
	// Kind is "add", "edit", "move", "delete", "undo", "restore", "in_agents_md", or "remote_changed".
	Kind string `json:"kind" table:"KIND"`
	// Title is the title of the entry, or the folder of a clone whose remote changed.
	Title   string `json:"title" table:"TITLE"`
	EntryID string `json:"entry_id,omitempty"`
	// State is "waiting", "allowed", or "denied".
	State string `json:"state" table:"STATE,state"`
	// Outdated says that the entry changed since the agent asked.
	Outdated     bool         `json:"outdated,omitempty"`
	Reason       string       `json:"reason,omitempty" table:"REASON"`
	AskedBy      *memoryActor `json:"asked_by,omitempty" table:"FROM"`
	AskedAt      string       `json:"asked_at,omitempty" table:"ASKED,dim"`
	SnoozedUntil string       `json:"snoozed_until,omitempty"`
	DecidedAt    string       `json:"decided_at,omitempty"`
	DecisionNote string       `json:"decision_note,omitempty"`
	// SavedEntryID is the new entry that holds the change, when the user allowed it on another level. The
	// entry of EntryID then stayed as it was.
	SavedEntryID string `json:"saved_entry_id,omitempty"`
	// Proposed is what the change saves. Its fields are empty where the change leaves the entry alone.
	Proposed *memoryProposal `json:"proposed,omitempty"`
	Present  *memoryEntry    `json:"present,omitempty"`
	Passage  *memoryPassage  `json:"passage,omitempty"`
	// PreviousRepository and PresentRepository belong to "remote_changed".
	PreviousRepository string `json:"previous_repository,omitempty"`
	PresentRepository  string `json:"present_repository,omitempty"`
}

type memoryProposal struct {
	Title string          `json:"title,omitempty"`
	Text  string          `json:"text,omitempty"`
	Level *memoryLevelRef `json:"level,omitempty"`
	// Replaces is the passage that Text replaces, for a change of a part.
	Replaces string `json:"replaces,omitempty"`
}

func (m *memoryCall) request(view *leapmuxv1.MemoryRequestView) memoryRequest {
	r := view.GetRequest()
	out := memoryRequest{
		ID: view.GetRequestId(), State: enumToken(r.GetState()), Outdated: view.GetOutdated(), Reason: r.GetReason(), AskedBy: memoryActorOf(r.GetAskedBy()),
		AskedAt: formatTime(r.GetAskedAt()), SnoozedUntil: formatTime(r.GetSnoozedUntil()), DecidedAt: formatTime(r.GetDecidedAt()), DecisionNote: r.GetDecisionNote(),
		SavedEntryID: r.GetSavedEntryId(),
	}
	if view.GetPresent() != nil {
		present := m.entry(view.GetPresent())
		out.Present, out.Title = &present, present.Title
	} else if seen := r.GetSeen(); seen != nil {
		out.Title = seen.GetTitle()
	}
	switch q := r.GetQuestion().(type) {
	case *leapmuxv1.MemoryRequest_Change:
		out.EntryID = q.Change.GetEntryId()
		m.describeChange(&out, q.Change)
	case *leapmuxv1.MemoryRequest_FileMatch:
		p := q.FileMatch.GetPassage()
		out.Kind, out.EntryID = "in_agents_md", q.FileMatch.GetEntryId()
		out.Passage = memoryPassageOf(p)
		if p.GetDefaultBranch() != "" {
			out.Reason = "In " + p.GetPath() + " on " + p.GetDefaultBranch()
		}
	case *leapmuxv1.MemoryRequest_RemoteChange:
		out.Kind, out.Title = "remote_changed", q.RemoteChange.GetFolder()
		out.PreviousRepository, out.PresentRepository = q.RemoteChange.GetPreviousKey(), q.RemoteChange.GetPresentKey()
	}
	return out
}

func (m *memoryCall) describeChange(out *memoryRequest, change *leapmuxv1.MemoryEntryChange) {
	level := func(l *leapmuxv1.MemoryLevel) *memoryLevelRef {
		ref := m.levelRef(l)
		return &ref
	}
	switch c := change.GetChange().(type) {
	case *leapmuxv1.MemoryEntryChange_Add:
		out.Kind, out.Title = "add", c.Add.GetTitle()
		out.Proposed = &memoryProposal{Title: c.Add.GetTitle(), Text: c.Add.GetText(), Level: level(c.Add.GetLevel())}
	case *leapmuxv1.MemoryEntryChange_Edit:
		out.Kind, out.Proposed = "edit", &memoryProposal{Title: c.Edit.GetTitle()}
		switch t := c.Edit.GetText().(type) {
		case *leapmuxv1.MemoryTextEdit_FullText:
			out.Proposed.Text = t.FullText
		case *leapmuxv1.MemoryTextEdit_Replacement:
			out.Proposed.Replaces, out.Proposed.Text = t.Replacement.GetOldText(), t.Replacement.GetNewText()
		case *leapmuxv1.MemoryTextEdit_Append:
			out.Proposed.Text = t.Append
		}
	case *leapmuxv1.MemoryEntryChange_MoveTo:
		out.Kind, out.Proposed = "move", &memoryProposal{Level: level(c.MoveTo)}
	case *leapmuxv1.MemoryEntryChange_Delete:
		out.Kind = "delete"
	case *leapmuxv1.MemoryEntryChange_Undo:
		out.Kind = "undo"
	case *leapmuxv1.MemoryEntryChange_RestoreChangeId:
		out.Kind = "restore"
	case *leapmuxv1.MemoryEntryChange_SetPassage:
		out.Kind = "set_file"
	}
}

func (m *memoryCall) requests(decided bool) ([]*leapmuxv1.MemoryRequestView, error) {
	resp := &leapmuxv1.ListMemoryRequestsResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, &leapmuxv1.ListMemoryRequestsRequest{IncludeDecided: decided}, resp)
	return resp.GetRequests(), err
}

func (m *memoryCall) findRequest(raw string) (*leapmuxv1.MemoryRequestView, error) {
	handle, err := normalizeIDHandle(raw, "change id")
	if err != nil {
		return nil, err
	}
	requests, err := m.requests(true)
	if err != nil {
		return nil, err
	}
	request, matches, ok := lookupByIDPrefixMin(requests, handle, minMemoryPrefix, (*leapmuxv1.MemoryRequestView).GetRequestId)
	if ok {
		return request, nil
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "there is no change %s that waits", handle).WithHint(`list the changes with "leapmux memory requests"`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d changes", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRequestId(), Kind: "change", Title: m.request(match).Title})
	}
	return nil, e
}

func runMemoryRequests(inv *cli.Invocation) (any, error) {
	if inv.HasArg("change") {
		if inv.Changed("all") {
			return nil, cli.Usagef("--all does not apply to one change")
		}
		var result memoryRequest
		err := withMemory(inv, func(m *memoryCall) error {
			view, err := m.findRequest(inv.Arg("change"))
			if err != nil {
				return err
			}
			result = m.request(view)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	result := struct {
		Requests []memoryRequest `json:"requests"`
	}{Requests: []memoryRequest{}}
	err := withMemory(inv, func(m *memoryCall) error {
		requests, err := m.requests(boolFlag(inv, "all"))
		if err != nil {
			return err
		}
		for _, view := range requests {
			result.Requests = append(result.Requests, m.request(view))
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// memoryElsewhere is the result of a decision that saved the change of an entry on another level.
type memoryElsewhere struct {
	memoryRequest
	// SavedEntry is the new entry. KeptEntry is the one that stays as it is, and it is absent when
	// nobody can read it any more.
	SavedEntry memoryEntry  `json:"saved_entry"`
	KeptEntry  *memoryEntry `json:"kept_entry,omitempty"`
}

func (e memoryElsewhere) RenderText(w io.Writer) error {
	saved := cli.ShortID(e.SavedEntry.ID)
	lines := []string{fmt.Sprintf("Saved %s as a new entry of %s: %s", saved, e.SavedEntry.Level.shown, e.SavedEntry.Title)}
	if kept := e.KeptEntry; kept != nil && kept.State != memoryEntryDeleted {
		lines = append(lines, fmt.Sprintf("%s of %s stays as it is.", cli.ShortID(kept.ID), kept.Level.shown))
	}
	return writeMemoryLines(w, lines, 0, "Undo it with: leapmux memory undo "+saved)
}

// decideRequest allows or refuses a change.
func decideRequest(inv *cli.Invocation, answer *leapmuxv1.DecideMemoryRequestRequest, stated statedMemoryLevel) (any, error) {
	answer.Note = strings.TrimSpace(stringFlag(inv, "reason"))
	var result any
	err := withMemory(inv, func(m *memoryCall) error {
		view, err := m.findRequest(inv.Arg("change"))
		if err != nil {
			return err
		}
		if stated.kind != "" {
			answer.Level, err = m.level(stated, true)
		} else if answer.GetAllow() {
			err = m.checkArrival(view.GetPresent(), view.GetProposed().GetLevel())
		}
		if err != nil {
			return err
		}
		answer.RequestId, answer.ExpectedChangeId, answer.ChangeId = view.GetRequestId(), view.GetChangeId(), newChangeID()
		resp := &leapmuxv1.DecideMemoryRequestResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, answer, resp); err != nil {
			return err
		}
		decided := m.request(resp.GetRequest())
		result = decided
		if resp.GetSavedEntry() != nil {
			kept := decided.Present
			decided.Present = nil // KeptEntry is the same entry.
			result = memoryElsewhere{memoryRequest: decided, SavedEntry: m.entry(resp.GetSavedEntry()), KeptEntry: kept}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryApprove(inv *cli.Invocation) (any, error) {
	answer := &leapmuxv1.DecideMemoryRequestRequest{Allow: true}
	if inv.HasArg("text") || inv.Changed("file") {
		text, err := inputText(inv, "text")
		if err != nil {
			return nil, err
		}
		answer.Text = &text
	}
	var stated statedMemoryLevel
	if inv.Changed("level") {
		var err error
		if stated, err = readMemoryLevel(stringFlag(inv, "level")); err != nil {
			return nil, err
		}
	}
	return decideRequest(inv, answer, stated)
}

func runMemoryDeny(inv *cli.Invocation) (any, error) {
	return decideRequest(inv, &leapmuxv1.DecideMemoryRequestRequest{}, statedMemoryLevel{})
}

func runMemorySnooze(inv *cli.Invocation) (any, error) {
	duration, err := inv.Command.Flags().GetDuration("duration")
	if err != nil {
		return nil, err
	}
	off := boolFlag(inv, "off")
	switch {
	case off && inv.Changed("duration"):
		return nil, cli.Usagef("give --duration or --off, not both")
	case duration <= 0:
		return nil, cli.Usagef("--duration must be more than 0")
	}
	result := struct {
		ID           string `json:"id"`
		SnoozedUntil string `json:"snoozed_until,omitempty"`
	}{}
	err = withMemory(inv, func(m *memoryCall) error {
		view, err := m.findRequest(inv.Arg("change"))
		if err != nil {
			return err
		}
		request := &leapmuxv1.SnoozeMemoryRequestRequest{RequestId: view.GetRequestId(), ChangeId: newChangeID()}
		if !off {
			request.Until = timestamppb.New(time.Now().Add(duration))
		}
		result.ID, result.SnoozedUntil = view.GetRequestId(), formatTime(request.GetUntil())
		return m.decide(leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, request, &leapmuxv1.SnoozeMemoryRequestResponse{})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Instructions, links, and settings
// ---------------------------------------------------------------------------

// memoryInstructions are the instructions of one level.
type memoryInstructions struct {
	Level    memoryLevelRef `json:"level"`
	Text     string         `json:"text"`
	Revision uint64         `json:"revision,omitempty"`
	ChangeID string         `json:"change_id,omitempty"`
	// level is the level that Level shows, for a change of the same one.
	level *leapmuxv1.MemoryLevel
}

func (i memoryInstructions) QuietLines() []string { return []string{i.Level.ref} }

func (m *memoryCall) instructionsOf(view *leapmuxv1.MemoryInstructionsView) memoryInstructions {
	level := view.GetInstructions().GetLevel()
	return memoryInstructions{Level: m.levelRef(level), Text: view.GetInstructions().GetText(), Revision: view.GetRevision(), ChangeID: view.GetChangeId(), level: level}
}

// instructions reads the instructions of a level. The ones of a role belong to the role. For a path, the
// result has the main key of its repository, which only the Worker knows.
func (m *memoryCall) instructions(level *leapmuxv1.MemoryLevel) (memoryInstructions, error) {
	if roleID := level.GetRoleId(); roleID != "" {
		roles, err := m.roles()
		if err != nil {
			return memoryInstructions{}, err
		}
		role, err := findMemoryRole(roles, "id:"+roleID)
		return memoryInstructions{Level: m.levelRef(level), Text: role.GetRole().GetInstructions(), Revision: role.GetRevision(), ChangeID: role.GetChangeId()}, err
	}
	resp := &leapmuxv1.ListMemoryResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{level}}, resp); err != nil {
		return memoryInstructions{}, err
	}
	if found := resp.GetLevels(); len(found) == 1 {
		level = found[0]
	}
	// The answer also has the instructions of the linked repositories, and of each other remote of a clone.
	for _, view := range resp.GetInstructions() {
		if proto.Equal(view.GetInstructions().GetLevel(), level) {
			return m.instructionsOf(view), nil
		}
	}
	return memoryInstructions{Level: m.levelRef(level), level: level}, nil
}

func runMemoryInstructionsGet(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(inv.Arg("level"))
	if err != nil {
		return nil, err
	}
	var result memoryInstructions
	err = withMemory(inv, func(m *memoryCall) error {
		level, err := m.level(stated, false)
		if err != nil {
			return err
		}
		result, err = m.instructions(level)
		if err == nil {
			m.noteOldCopy()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if result.Text == "" {
		_ = inv.Printer.Notice("This level has no instructions.")
	}
	return result, nil
}

func runMemoryInstructionsEdit(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(inv.Arg("level"))
	if err != nil {
		return nil, err
	}
	if stated.kind == levelRole {
		return nil, cli.Usagef("the instructions of a role belong to the role").WithHint("change them with: leapmux role edit <role> --instructions <text>")
	}
	hasText, clears := inv.HasArg("text") || inv.Changed("file"), boolFlag(inv, "clear")
	var text string
	var editor *cli.Editor
	switch {
	case hasText && clears:
		return nil, cli.Usagef("give a text or --clear, not both")
	case hasText:
		if text, err = inputText(inv, "text"); err != nil {
			return nil, err
		}
	case !clears:
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("missing [text]").WithHint(`give the text, "-" to read stdin, --file, or --clear`)
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result memoryInstructions
	err = withMemory(inv, func(m *memoryCall) error {
		level, err := m.level(stated, true)
		if err != nil {
			return err
		}
		present, err := m.instructions(level)
		if err != nil {
			return err
		}
		if editor != nil {
			if text, err = m.editText(editor, "leapmux-instructions.md", strings.TrimRight(present.Text+"\n", "\n")+"\n"); err != nil {
				return err
			}
			if strings.TrimSpace(text) == strings.TrimSpace(present.Text) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = present
				return nil
			}
		}
		resp := &leapmuxv1.SetMemoryInstructionsResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
			Level: present.level, ExpectedChangeId: present.ChangeID, Text: strings.TrimSpace(text), ChangeId: newChangeID(),
		}, resp); err != nil {
			if editor != nil {
				showUnsavedText(inv, strings.TrimSpace(text))
			}
			return err
		}
		result = m.instructionsOf(resp.GetInstructions())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *memoryCall) repositoryArgument(value string, store bool) (*leapmuxv1.MemoryLevel, error) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), levelRepository+":"))
	if value == "" {
		return nil, cli.Usagef("a repository is empty")
	}
	return m.repositoryLevel(value, store)
}

func runMemoryLink(inv *cli.Invocation) (any, error) {
	result := struct {
		Repositories []string `json:"repositories"`
	}{}
	err := withMemory(inv, func(m *memoryCall) error {
		request := &leapmuxv1.LinkMemoryRepositoriesRequest{ChangeId: newChangeID()}
		for _, name := range []string{"repository-a", "repository-b"} {
			level, err := m.repositoryArgument(inv.Arg(name), true)
			if err != nil {
				return err
			}
			request.Repositories = append(request.Repositories, level)
		}
		resp := &leapmuxv1.LinkMemoryRepositoriesResponse{}
		err := m.decide(leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, request, resp)
		result.Repositories = resp.GetRepositoryKeys()
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryUnlink(inv *cli.Invocation) (any, error) {
	result := struct {
		Repository string `json:"repository"`
		Unlinked   bool   `json:"unlinked"`
	}{Unlinked: true}
	err := withMemory(inv, func(m *memoryCall) error {
		level, err := m.repositoryArgument(inv.Arg("repository"), false)
		if err != nil {
			return err
		}
		result.Repository = strings.TrimPrefix(m.levelRef(level).ref, levelRepository+":")
		return m.decide(leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure, &leapmuxv1.UnlinkMemoryRepositoryRequest{Repository: level, ChangeId: newChangeID()}, &leapmuxv1.UnlinkMemoryRepositoryResponse{})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// memoryStatus is the result of `memory status`.
type memoryStatus struct {
	// Enabled is absent while the machine waits for its first copy, because it does not know the setting.
	Enabled *bool  `json:"enabled,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// AnsweredBy is the machine that gave this answer.
	AnsweredBy string               `json:"answered_by,omitempty"`
	Machines   []memoryMachineState `json:"machines"`
}

// memoryMachineState is where the copy of one machine stands.
type memoryMachineState struct {
	ID string `json:"id" table:"ID,short"`
	// Name is absent for an offline machine, because only the machine itself knows it.
	Name string `json:"name,omitempty" table:"NAME"`
	// State is "up_to_date", "gets_changes", "offline", "waits_for_copy", or "key_changed".
	State memoryMachineToken `json:"state" table:"MEMORY"`
	// OnlyCopy says that no other machine has the memory.
	OnlyCopy      bool   `json:"only_copy,omitempty"`
	LastContactAt string `json:"last_contact_at,omitempty"`
}

type memoryMachineToken struct {
	token, sentence string
}

func (t memoryMachineToken) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(t.token)), nil }

func (t memoryMachineToken) TextValue() string { return t.sentence }

// memoryKeepsChanges is how long the Hub keeps the changes for an offline machine. Later, the machine
// gets a full copy.
const memoryKeepsChanges = contracts.MemoryLimitsRecoverDays * 24 * time.Hour

func memoryMachineStateOf(machine *leapmuxv1.AccountStoreMachine, online bool, now time.Time) memoryMachineToken {
	switch {
	case machine.GetKeyChanged():
		return memoryMachineToken{"key_changed", "Its key changed, so it gets nothing"}
	case online && !machine.GetHasCopy():
		return memoryMachineToken{"waits_for_copy", "Waits for a copy"}
	case online && machine.GetUpToDate():
		return memoryMachineToken{"up_to_date", "Up to date"}
	case online:
		return memoryMachineToken{"gets_changes", "Gets the last changes…"}
	}
	away := "Offline"
	if machine.GetLastContactAt() == nil {
		return memoryMachineToken{"offline", away}
	}
	absence := now.Sub(machine.GetLastContactAt().AsTime())
	if days := int(absence / (24 * time.Hour)); days > 0 {
		away += " for " + pluralize(days, "day")
	}
	if absence > memoryKeepsChanges || !machine.GetHasCopy() {
		return memoryMachineToken{"offline", away + ". It gets a full copy when it is back."}
	}
	return memoryMachineToken{"offline", away + ". It gets the changes when it is back."}
}

func runMemoryStatus(inv *cli.Invocation) (any, error) {
	result := memoryStatus{Machines: []memoryMachineState{}}
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.GetMemoryStateResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, resp); err != nil {
			return err
		}
		result.Enabled, result.Mode = m.knownSettings(resp.GetState())
		result.AnsweredBy = m.ownName()
		workers, err := m.s.listAllWorkersCached(m.s.ctx)
		if err != nil {
			return err
		}
		var onlineIDs []string
		for _, worker := range workers {
			if worker.GetOnline() {
				onlineIDs = append(onlineIDs, worker.GetId())
			}
		}
		names := fetchWorkerNames(m.s.ctx, m.s.c, onlineIDs)
		for _, machine := range m.machine.store.GetMachines() {
			id := machine.GetWorkerId()
			result.Machines = append(result.Machines, memoryMachineState{
				ID: id, Name: names[id], State: memoryMachineStateOf(machine, slices.Contains(onlineIDs, id), time.Now()),
				OnlyCopy: machine.GetOnlyCopy(), LastContactAt: formatTime(machine.GetLastContactAt()),
			})
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// memorySettings is the result of a command that changes the settings.
type memorySettings struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	// AgentsAtNextStart counts the running agents whose own memory changes at their next start.
	AgentsAtNextStart uint32 `json:"agents_at_next_start,omitempty"`
	explained         bool
}

func (s memorySettings) RenderText(w io.Writer) error {
	lines := []string{"The shared memory is off."}
	if s.Enabled {
		lines[0] = "The shared memory is on."
	}
	if s.explained && s.Enabled {
		lines = append(lines, contracts.MemorySwitchText)
	}
	if !s.explained {
		lines = append(lines, "mode: "+s.Mode)
	}
	if text := countedAgents(s.AgentsAtNextStart, "The own memory of 1 running agent changes at its next start.", "The own memories of %d running agents change at their next start."); text != "" {
		lines = append(lines, text)
	}
	return writeMemoryLines(w, lines, 0, "")
}

func setMemorySettings(inv *cli.Invocation, change *leapmuxv1.SetMemorySettingsRequest, countAgents bool) (any, error) {
	result := memorySettings{explained: countAgents}
	err := withMemory(inv, func(m *memoryCall) error {
		change.ChangeId = newChangeID()
		resp := &leapmuxv1.SetMemorySettingsResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, change, resp); err != nil {
			return err
		}
		result.Enabled, result.Mode = resp.GetState().GetEnabled(), enumToken(resp.GetState().GetMode())
		if countAgents {
			result.AgentsAtNextStart = m.agentsAtNextStart(resp.GetState())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func switchMemory(inv *cli.Invocation, enabled bool) (any, error) {
	return setMemorySettings(inv, &leapmuxv1.SetMemorySettingsRequest{Enabled: &enabled}, true)
}

func runMemoryMode(inv *cli.Invocation) (any, error) {
	number, ok := parseEnumToken(leapmuxv1.MemoryMode_MEMORY_MODE_UNSPECIFIED, inv.Arg("mode"))
	if !ok {
		return nil, cli.Usagef("the mode must be one of %s; got %q", strings.Join(enumTokens(leapmuxv1.MemoryMode_MEMORY_MODE_UNSPECIFIED), ", "), inv.Arg("mode"))
	}
	mode := leapmuxv1.MemoryMode(number)
	return setMemorySettings(inv, &leapmuxv1.SetMemorySettingsRequest{Mode: &mode}, false)
}

// ---------------------------------------------------------------------------
// The export
// ---------------------------------------------------------------------------

const memoryExportNote = "The file has the entries, the instructions, the roles, and the linked repositories. It has no earlier versions, no deleted entries, and no workspace titles. Read it back with: leapmux memory import <file>"

// memoryExport is the result of `memory export`.
type memoryExport struct {
	// File is the file that the command wrote. Without it, Markdown is the content.
	File     string `json:"file,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

func (e memoryExport) RenderText(w io.Writer) error {
	if e.File != "" {
		_, err := fmt.Fprintln(w, termsanitize.SingleLine("Saved "+e.File))
		return err
	}
	_, err := io.WriteString(w, e.Markdown)
	return err
}

func runMemoryExport(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevels(inv.StringArray("level"))
	if err != nil {
		return nil, err
	}
	output := stringFlag(inv, "output")
	if inv.Changed("output") && strings.TrimSpace(output) == "" {
		return nil, cli.Usagef("--output is empty")
	}
	resp := &leapmuxv1.ExportMemoryResponse{}
	err = withMemory(inv, func(m *memoryCall) error {
		levels, err := m.levels(stated)
		if err != nil {
			return err
		}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: levels}, resp); err != nil {
			return err
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if output == "" || output == "-" {
		_ = inv.Printer.Notice("%s", memoryExportNote)
		return memoryExport{Markdown: resp.GetMarkdown()}, nil
	}
	if err := writePrivateFile(output, []byte(resp.GetMarkdown())); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "write "+output)
	}
	_ = inv.Printer.Notice("%s", memoryExportNote)
	return memoryExport{File: output}, nil
}

// writePrivateFile writes a file that only its owner can read. An existing file keeps its content until
// the new one is complete.
func writePrivateFile(name string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(name), ".leapmux-export-*") // It has the mode 0600.
	if err != nil {
		return err
	}
	_, err = temporary.Write(content)
	if err = errors.Join(err, temporary.Close()); err == nil {
		err = os.Rename(temporary.Name(), name)
	}
	if err != nil {
		_ = os.Remove(temporary.Name())
	}
	return err
}
