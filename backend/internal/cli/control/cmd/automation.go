package cmd

import (
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
)

// The `automation` group manages the Automations: agents that start at a time, or when a check finds a problem. An agent uses
// the same commands. The machine of an Automation decides what an agent may do.

const (
	automationHelp     = `The name of the Automation, its id, or a unique prefix of its id with at least 4 characters. Write "title:<name>" for a name that looks like an id.`
	automationFileHelp = `The file in YAML or JSON, or "-" to read it from standard input.`
	automationRunHelp  = `The id of the run, as "automation runs" prints it, or a unique prefix of at least 4 characters.`
)

const defaultAutomationSnooze = 30 * time.Minute

// automationCodesHelp says what the exit codes of the commands mean, in the words of the app.
const automationCodesHelp = `The exit code of a check decides:
  - 0: no problem.
  - 1 to 125: a problem starts a run.
  - 126 or more: the check could not look.

Only agent runs receive the output of the check. Do not use a command that prints text from
strangers, such as titles of public issues.

The condition only_if has other codes. 0: the run starts. 1: no run starts. Another
code is an error.

A slash command at the start of the instruction does not run. The agent reads it as
text, and it can use the skill by itself.`

func newAutomationCommand() *cobra.Command {
	familyFlag := func(fs *pflag.FlagSet) {
		fs.Bool("family", false, "also each Automation that the runs of this one created, also through others, on every online machine")
	}
	cmd := cli.Group("automation", "Run agents or terminal commands on a schedule, a failed check, or a webhook",
		newAutomationWebhookCommand(),
		newAutomationFireLeaf(),
		newAutomationRelayLeaf(),
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your Automations with their next time and what needs you",
			Long: `List your Automations on every online machine: the state, the next time, the runs that
wait, failed, or hold back others, and the changes of agents. An Automation that an agent
deleted stands only in the list of --deleted, until you dismiss it. "automation restore"
brings it back.`,
			Examples: []cli.Example{
				{Command: "leapmux automation list"},
				{Comment: "List the ones that an agent deleted.", Command: "leapmux automation list --deleted"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addWorkerFilterFlag(fs)
				fs.Bool("deleted", false, "list the Automations that an agent deleted, and that you did not dismiss")
			},
			Run: runAutomationList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "get <automation>",
			Short: "Show an Automation with its events, its commands, and what agents changed",
			Long: `Show an Automation: each event with its next time, the commands, the agent, the
instruction, and the Automations that its runs created. The command also prints the
cumulative changes since version 1 (when more than one version exists) and each change
by an agent since you last dismissed the news, with every value before and after it,
and the number that "automation restore" takes. Pass --all-versions to fetch every
earlier version when more than 20 changes exist.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation get "Watch payments-api"`},
				{Comment: "Show every earlier version when more than 20 changes exist.", Command: `leapmux automation get "Watch payments-api" --all-versions`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("all-versions", false, "fetch every earlier version when more than 20 changes exist")
			},
			Complete: completeAnyAutomationArgument,
			Run:      runAutomationGet,
		}),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "create <file>",
			Aliases: []string{"new"},
			Short:   "Create an Automation from a file",
			Mutates: true,
			Long: `Create an Automation from a file in YAML or JSON. It is active at once. The command
fails when the machine has an Automation with this name.

The keys of the file:
  - name: the name, which is also the title of its workspace.
  - machine: the Worker. Without it, the one of --worker, of the tab, of
    "leapmux context use", or the only one.
  - agent: the choices of an agent tab of "leapmux workspace apply". worktree and
    new_branch hold a branch prefix here, because each run adds the date and the time.
  - events: 1 to 20 events. Each one starts its own run. An event is a time, a check, or a webhook:
      - time: "daily 09:00", "weekdays 09:00", "mon,thu 14:00", or five fields of cron.
        Also zone, missed (run-once or skip), and random_delay (up to 60m).
      - check: a command that finds a problem, with a title. Also shell and every.
      - webhook: an external trigger with mode ("doorbell" or "mailbox"). A mailbox webhook
        also accepts signature_header, max_runs_per_hour, and dedup_window_seconds.
  - only_if: a command that runs before each run, and only_if_shell.
  - instruction: the task of each agent run.
  - terminal: use this instead of agent and instruction to run a command. Set command,
    optionally shell, and the same folder or Git settings as for an agent. Exit code
    zero means success. LeapMux never adds event text to the command.
  - stop_after: the time limit of a run (default: 2h).
  - notify_when_done: true tells you when a run ends.
  - tidies_memory: true tidies up the shared memory. Its agent can change the entries
    of every level except the workspaces when the run looks at them, and read the
    committed files of your repositories on this machine.

Write each command on the lines below "command: |", "check: |" or "only_if: |". In one line, YAML drops
a "!" at the start and cuts everything after " #".

` + automationCodesHelp,
			Args: map[string]string{"file": automationFileHelp},
			Examples: []cli.Example{
				{Command: "leapmux automation create watch.yaml"},
				{Comment: "Check the file, and print the next start of each time.", Command: "leapmux automation create watch.yaml --dry-run"},
				{Comment: "Create one from standard input.", Command: `printf '%s\n' '{"name": "Disk", "agent": {"scratch": true}, "events": [{"time": "daily 09:00"}], "instruction": "Tell me how full the disk is."}' | leapmux automation create -`},
			},
			Next:  []string{"leapmux automation test <automation>", "leapmux automation run <automation>"},
			Flags: addAutomationFileFlags,
			Run:   runAutomationCreate,
		}), commandSshPolicy{ambientWorker: true}),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "apply <file>",
			Short:   "Create an Automation from a file, or change the one with this name",
			Mutates: true,
			Long: `Create the Automation of a file, or change the one with this name on the same machine.
"leapmux automation create --help" explains the keys of the file, and
"leapmux automation export" writes the file of an Automation.

An event keeps its state when its kind and its title stay the same. A run that works
keeps the earlier version. When an agent uses this command, Needs Attention shows you the
change.

` + automationCodesHelp,
			Args: map[string]string{"file": automationFileHelp},
			Examples: []cli.Example{
				{Command: "leapmux automation apply watch.yaml"},
				{Command: "leapmux automation apply watch.yaml --dry-run"},
			},
			Flags: addAutomationFileFlags,
			Run:   runAutomationApply,
		}), commandSshPolicy{ambientWorker: true}),
		cli.NewLeaf(cli.Leaf{
			Use:   "export <automation>",
			Short: `Write the file of an Automation, for "automation apply"`,
			Args:  map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation export "Watch payments-api" --output watch.yaml`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("output", "", "write the file here (default: standard output)")
			},
			Complete: completeAutomationArgument,
			Run:      runAutomationExport,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "rename <automation> <name>",
			Short:   "Give an Automation and its workspace another name",
			Mutates: true,
			Args:    map[string]string{"automation": automationHelp, "name": "The new name."},
			Examples: []cli.Example{
				{Command: `leapmux automation rename 3kf82m1q "Watch the payments"`},
			},
			Complete: completeAutomationArgument,
			Run:      runAutomationRename,
		}),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "test [automation]",
			Short: "Run the checks and the condition once, and say what they mean",
			Long: `Run each check and the condition once, as LeapMux does. The command prints the output of
each one, and it says whether a run would start. It starts no run and stores nothing.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: "leapmux automation test --file watch.yaml"},
				{Command: `leapmux automation test "Watch payments-api"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("file", "", `test the commands of this file, or of stdin with "-"`)
				addWorkerFlag(fs)
			},
			Complete: completeAutomationArgument,
			Run:      runAutomationTest,
		}), commandSshPolicy{ambientWorker: true}),
		cli.NewLeaf(cli.Leaf{
			Use:     "run <automation>",
			Short:   "Start a run now, or send a text to the run that you started",
			Mutates: true,
			Long: `Start a run now, without its events and without the condition. Only agent runs accept text. The agent gets the text as
data, beside the instruction. While a run that you started still works, its agent gets
the text as your message, and no new run starts. An agent cannot start an Automation whose
run led to its work.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation run "Watch payments-api"`},
				{Command: `leapmux automation run 3kf82m1q --text "Look at the build of yesterday."`},
				{Command: "git log -5 | leapmux automation run 3kf82m1q --file -"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("text", "", "the text for the agent, at most 16 KB")
				fs.String("file", "", `read the text from this file, or from stdin with "-"`)
			},
			Next:     []string{"leapmux automation runs <automation>"},
			Complete: completeAutomationArgument,
			Run:      runAutomationRun,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "runs <automation>",
			Short: "List the runs, what started them, and why an event started none",
			Long: `List the runs of an Automation, the newest first: what started each one, how it ended, the
agents that it opened, and when its program closes. A line without a run says why an
event started none.

LeapMux deletes old finished runs. A run says why it stays: its tab is pinned, its
folder is pinned, its tab is in another workspace, or you wrote to its agent. To keep a
run, use leapmux tab pin.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation runs "Watch payments-api"`},
				{Comment: "Show one run with its complete output.", Command: "leapmux automation runs 3kf82m1q --run 8f2k3m1q"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("run", "", "show only this run, with each text from its first to its last line")
				fs.Int("limit", defaultRunLines, "how many lines to list, at most 200")
				fs.String("before", "", "list the lines before this run")
			},
			FlagComplete: map[string]cobra.CompletionFunc{"run": completeAutomationRunFlag, "before": completeAutomationRunFlag},
			Complete:     completeAutomationArgument,
			Run:          runAutomationRuns,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "stop <run>",
			Short:   "Stop a run and the agents that it opened, and keep its tabs",
			Mutates: true,
			Args:    map[string]string{"run": automationRunHelp},
			Examples: []cli.Example{
				{Command: "leapmux automation stop 8f2k3m1q"},
			},
			Run: runAutomationStop,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "pause <automation>",
			Short:   "Pause an Automation, so no event starts a run",
			Mutates: true,
			Long: `Pause an Automation. No event starts a run any more. A run that works goes on until it is
done, and "automation run" still works.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation pause "Watch payments-api"`},
				{Command: "leapmux automation pause 3kf82m1q --family"},
			},
			Flags:    familyFlag,
			Complete: completeAutomationArgument,
			Run:      runAutomationPause,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "resume <automation>",
			Short:   "Resume an Automation, or try an event or the condition again",
			Mutates: true,
			Long: `Resume an Automation. A time from the pause starts nothing. A check looks at once, so a
problem that is still there starts a run.

With --event, end the pause of one event after 3 runs without a solution, or try a check
again that failed. With --condition, ask the condition again for each run that it stopped.
Both wait until LeapMux handled the event. An agent cannot use them for an Automation whose
run led to its work.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation resume "Watch payments-api"`},
				{Command: `leapmux automation resume 3kf82m1q --event "The disk is more than 90 % full"`},
				{Command: "leapmux automation resume 3kf82m1q --condition"},
			},
			Flags: func(fs *pflag.FlagSet) {
				familyFlag(fs)
				fs.String("event", "", "handle only this event at once: its title, its id, or a unique prefix of its id")
				fs.Bool("condition", false, "ask the condition again for each run that it stopped")
			},
			FlagComplete: map[string]cobra.CompletionFunc{"event": completeAutomationEventFlag},
			Complete:     completeAutomationArgument,
			Run:          runAutomationResume,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "delete <automation>",
			Aliases:     []string{"rm"},
			Short:       "Delete an Automation with its workspace and its runs",
			Mutates:     true,
			Destructive: true,
			Long: `Delete an Automation. Its runs stop, and its workspace goes with every tab, also with the
pinned ones. The worktrees and the scratch folders of the runs stay, except with
--delete-scratch, which an agent cannot use. The command waits until everything is gone,
which can take minutes.

After a deletion by an agent, you can bring the Automation back with "automation restore".
Your own deletion is final.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation delete "Watch payments-api"`},
				{Comment: "Also delete the scratch folders of its runs, with every file in them.", Command: "leapmux automation delete 3kf82m1q --delete-scratch"},
			},
			Flags: func(fs *pflag.FlagSet) {
				familyFlag(fs)
				fs.Bool("delete-scratch", false, "also delete the scratch folders of the runs of this Automation, with every file in them, but not the ones of its family")
			},
			Complete: completeAutomationArgument,
			Run:      runAutomationDelete,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "restore <automation>",
			Short:   "Bring back a version from before a change by an agent, or a deleted Automation",
			Mutates: true,
			Long: `Bring back a version of an Automation from before a change by an agent, with its state
"active" or "paused". "leapmux automation get" lists the versions with their numbers.
Without --version, the command takes the version before the first change that you did
not dismiss.

An Automation that an agent deleted comes back with a new workspace, and without its old
runs. "leapmux automation list --deleted" lists such Automations.

After your restore, the earlier versions are gone. "leapmux automation dismiss" deletes
them also.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation restore "Watch payments-api"`},
				{Command: "leapmux automation restore 3kf82m1q --version 2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Uint32("version", 0, "the number of the version, as automation get prints it (default: 1, the oldest one)")
			},
			Complete: completeAnyAutomationArgument,
			Run:      runAutomationRestore,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "dismiss <automation>",
			Short:   "Remove an entry of an Automation from Needs Attention",
			Mutates: true,
			Long: `Remove the news about an Automation that an agent created, changed, or deleted. This also
deletes its earlier versions, so "automation restore" cannot bring one back any more. The
next change of an agent shows the Automation again. An agent cannot use this command.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation dismiss "Watch payments-api"`},
				{Command: "leapmux automation dismiss 3kf82m1q --run 8f2k3m1q"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("run", "", "dismiss the failure or the time limit of this run, and the ones of the runs that ended before it")
				fs.Bool("condition", false, "dismiss the error of the condition")
			},
			FlagComplete: map[string]cobra.CompletionFunc{"run": completeAutomationRunFlag},
			Complete:     completeAnyAutomationArgument,
			Run:          runAutomationDismiss,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "snooze <automation>",
			Short:   "Hide the entries of an Automation in Needs Attention for some time",
			Mutates: true,
			Long: `Hide each present entry of an Automation in Needs Attention. The entries return after the
time, and a later one shows. An agent cannot use this command.`,
			Args: map[string]string{"automation": automationHelp},
			Examples: []cli.Example{
				{Command: `leapmux automation snooze "Watch payments-api" --duration 2h`},
				{Command: "leapmux automation snooze 3kf82m1q --off"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Duration("duration", defaultAutomationSnooze, "how long to hide the entries, at most 7 days")
				fs.Bool("off", false, "show the entries again now")
			},
			Complete: completeAutomationArgument,
			Run:      runAutomationSnooze,
		}),
	)
	// See newMemoryCommand.
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}
