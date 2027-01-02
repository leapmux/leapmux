package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// addScratchFlag registers the --scratch of a command that opens an agent or a terminal.
func addScratchFlag(fs *pflag.FlagSet) {
	fs.Bool("scratch", false, "create a new retained Scratch folder on the Worker")
	cli.SetFlagGroup(fs, "scratch", "Git & Directory")
}

func addAgentDirectoryFlags(fs *pflag.FlagSet) {
	addScratchFlag(fs)
	fs.StringArray("add-dir", nil, "request access to another absolute directory on this Worker (repeat for each directory)")
	cli.SetFlagGroup(fs, "add-dir", "Git & Directory")
}

func newAgentCommand() *cobra.Command {
	cmd := cli.SetAliases(cli.Group("agent", "Start, message, watch and configure coding agents",
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your agents with their states",
			Examples: []cli.Example{
				{Command: "leapmux agent list"},
				{Comment: "List the agents of the workspace that this tab lives in.", Command: "leapmux agent list --workspace self"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("workspace", "", `list only the agents of this workspace (an id, a prefix, "title:<title>" or "self")`)
				fs.String("worker", "", `list only the agents hosted by this Worker (an id, a prefix, "name:<name>", "ssh:<target>", or "self")`)
				fs.String("state", "", "list only the agents in this activity state")
				cli.SetEnum(fs, "state", enumTokens(leapmuxv1.AgentActivityState(0))...)
				fs.String("provider", "", `list only the agents of this provider (such as claude, codex)`)
				fs.String("parent", "", `list only direct child subagents or spawned agents of this parent agent (an id, prefix, title, or "self")`)
				fs.Bool("all", false, "always show the STATUS column even when every listed agent is active")
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"provider": completeProviderFlag,
			},
			Run: runAgentList,
		}), "Core"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:   "get [agent]",
			Short: "Show an agent's state and settings (default: this agent)",
			Examples: []cli.Example{
				{Command: "leapmux agent get"},
				{Comment: "Show every option that the agent offers.", Command: "leapmux agent get 87a19d5f --options"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("options", false, "include every option group with its choices")
				addTargetWorkspaceFlag(fs)
			},
			Complete: completeTargets,
			Run:      runAgentGet,
		}), "Core"),
		cli.SetCommandGroup(withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "open [prompt]",
			Mutates: true,
			Short:   "Start a new agent in a new tab",
			Args: map[string]string{
				"prompt": `Optional first message to send to the new agent ("-" reads stdin). Mutually exclusive with --message and --file.`,
			},
			Next: []string{
				`leapmux agent send <id> "Run the tests" --wait`,
				`leapmux agent wait <id>`,
				`leapmux agent messages <id> --follow`,
			},
			Long: `Start a new agent in a new tab.

Use --scratch to create a separate folder on the Worker. Its files stay
there after close. Do not combine it with --dir, Git options, --resume or
--add-dir. For a project, use --dir for the primary directory and repeat
--add-dir for up to 32 distinct additional directories. Keep the same order
on retry. A changed directory list conflicts with the original request ID.

Check "agent providers" on the target Worker. Some providers must confirm
support during startup. Unsupported requests fail without dropping folders.
The provider's permission rules still apply to every directory.

For Claude Code, --model accepts a family alias or an exact model ID.
LeapMux warns when the last model list from the provider on this Worker
omits the requested model or when the launch changes the requested effort.
Check warnings on stderr or in the warnings array with --json. The agent
starts asynchronously. Use "agent get" to check its settings after startup.

--resume continues an earlier session of the provider in the new tab. "agent
sessions" lists the sessions that it takes, for the same --provider, --worker
and --dir.

--permissions selects a standard permission preset, the same Smart or Bypass
setting that the composer menu offers, whatever the provider calls it:
  - smart: select the provider's safety-assisted approval policy.
  - bypass: skip routine approval prompts. Provider rules still apply.
  - default: start with the provider's own default permissions, ignoring any
    role or launch defaults setting.
The command fails with invalid_argument when the provider offers no such
preset, and when --permission-mode or --option sets one of the preset's
axes to another value. "agent providers" lists the presets each provider
registers. The agent's session determines which presets can apply.

Without explicit flags or a role setting, LeapMux applies your account
launch defaults ("leapmux agent defaults") for agent, model, effort, and
permissions.

--request-id makes a retry safe. A second run with the same request id and
the same arguments opens no second agent: it prints the agent that the first
run opened, and it queues the --message no second time. A run with the same
request id and other arguments fails with conflict. A retry must reach the
same Hub and Worker. A command in standalone no-Hub mode starts a temporary
Hub and closes it when the command exits, so no later command can check or
repeat its launch.`,
			Examples: []cli.Example{
				{Command: "leapmux agent open --scratch"},
				{Command: "leapmux agent open --dir /src/api --add-dir '/src/ui kit' --add-dir /src/docs"},
				{Comment: "Start an agent beside this tab and keep its id.", Command: `A=$(leapmux agent open --provider claude --message "Run the tests" -q)`},
				{Comment: "Start a Codex agent with the Bypass permission preset.", Command: "leapmux agent open --provider codex --permissions bypass"},
				{Comment: "Start with the provider's own default permissions.", Command: "leapmux agent open --permissions default"},
				{Comment: "Start an agent with a positional prompt.", Command: `leapmux agent open --provider claude "Review the diff"`},
				{Comment: "Start an agent in a new git worktree.", Command: "leapmux agent open --worktree fix-flaky-spec --base main"},
				{Comment: "Continue an earlier session that \"agent sessions\" lists.", Command: "leapmux agent open --provider claude --resume 4f6c1e0a-9b7d-4c2e-8f3a-2d5b6c7e8f90"},
				{Comment: "Open an agent that a retry of the same command does not open twice.", Command: `leapmux agent open --provider codex --message "Review the diff" --request-id nightly-review-2026-11-19`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("provider", "", `agent provider. When unset, uses your account launch defaults ("leapmux agent defaults"), the environment variable, or the sole provider on the Worker. Run "leapmux agent providers" to list providers`)
				cli.SetEnvDefault(fs, "provider", controlenv.AgentProviderVariable)
				fs.String("model", "", "model")
				fs.String("effort", "", "reasoning effort")
				fs.String("permission-mode", "", "permission mode")
				addLaunchPermissionsFlag(fs)
				fs.StringArray("option", nil, `provider option as key=value. Repeat this flag to set multiple options. Run "agent get --options" to list options`)
				fs.String("title", "", "tab title (default: the Worker picks one)")
				for _, name := range []string{"provider", "model", "effort", "permission-mode", permissionsFlag, "option", "title"} {
					cli.SetFlagGroup(fs, name, "Agent")
				}
				addRoleFlags(fs)
				fs.Int(roleAgentFlag, 0, "1-based index of the agent to start from the role's agent list; requires --role and excludes --provider")
				cli.SetFlagGroup(fs, roleAgentFlag, "Agent")
				fs.StringP("message", "m", "", `queue a first message with the agent creation ("-" reads stdin)`)
				fs.String("file", "", `read the first message from this file ("-" reads stdin)`)
				fs.StringArray("attach", nil, "attach this file to the first message; repeat it for more than one")
				fs.String("resume", "", `resume this earlier session of the provider; "agent sessions" lists them`)
				addRequestIDFlag(fs)
				addLaunchReplayHashFlag(fs)
				for _, name := range []string{"message", "file", "attach", "resume", "request-id"} {
					cli.SetFlagGroup(fs, name, "Session & Input")
				}
				fs.Bool("wait", false, "wait until the agent settles (and print its reply when a message was sent)")
				fs.Bool("all", false, "with --wait and a message, print every reply, not only the last one")
				fs.Duration("timeout", 0, "with --wait, stop waiting after this long, such as 90s or 30m; 0 waits without a limit")
				addOutputSchemaFlags(fs)
				for _, name := range []string{"wait", "all", "timeout", outputSchemaFlag, schemaRetriesFlag} {
					cli.SetFlagGroup(fs, name, "Wait")
				}
				addWorkingDirFlag(fs, "working directory of the agent")
				cli.SetFlagGroup(fs, "dir", "Git & Directory")
				addAgentDirectoryFlags(fs)
				addGitSetupFlags(fs)
				addPlacementFlags(fs)
			},
			// agent open has no target agent, so --model, --effort, and
			// --permission-mode intentionally register no option completer.
			FlagComplete: mergeFlagCompletions(
				map[string]cobra.CompletionFunc{"provider": completeProviderFlag, roleFlag: completeRoleFlag, roleAgentFlag: completeRoleAgentFlag},
				gitSetupFlagCompletions(),
				tabPositionFlagCompletions(),
			),
			Run: runAgentOpen,
		}), commandSshPolicy{ambientWorker: true, temporary: temporarySshRequireWait}), "Core"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "send <agent> [text]",
			Short:   "Send a message to an agent, and optionally wait for its reply",
			Mutates: true,
			Long: fmt.Sprintf(`Send a message to an agent.

The text is the second argument, "-" to read it from stdin, or --file. A
message that starts with "-" needs "--" before it, so that a misspelled flag
never reaches the agent as text.

The agent reads the message as soon as it can. An idle agent starts a turn
with it. A working agent gets it in the running turn, ahead of the messages
that wait for the turn to end. When the agent cannot take the message now,
the message waits in the agent's input queue and the command still succeeds.
"delivery" in the result says why it waits, and the text output also gives
the command that delivers it earlier. "agent queue list" shows the queue.

--queue keeps the message in the queue until the running turn and the
background tasks of the agent end. Use it for new work that must not change
the present work. --wait and --at also queue the message when you give no
delivery option, because a reply to a steered message is the end of work that
another message started.

--steer requires the delivery into the running turn. An idle agent starts a
turn with the message. The command fails with conflict when the running turn cannot
take the message, for example because the queue is paused, or because the
queue still delivers an earlier message. The message then stays in the queue
until the queue can deliver it. --steer never goes through a pause.

--preempt interrupts the running turn, and the agent reads the message next,
ahead of the messages that wait. The work that the turn did not finish is
lost. An idle agent starts a turn with the message. While the agent
compacts its context, --preempt does not interrupt the compaction: the command
says so on stderr, and the agent reads the message after the compaction. Like
--steer, --preempt never goes through a pause: the command then fails with
conflict, and the message stays in the queue. A subagent does not accept it.

A message that a process in an agent tab sends reaches the recipient as that
agent's message, not as the user's. The recipient reads it exactly as the
sender wrote it, so a slash command in it runs as a command, and LeapMux shows
the sender beside it. The Worker states the sender from the tab's own
credentials, so no flag sets or hides it. A message that an agent
sends to itself, such as a reminder that --at holds, reaches it as its own
message too. A terminal that an agent opened, or restarted with --command,
sends as that agent. A message from another terminal, or from outside LeapMux,
reaches the agent as the user's.

An agent cannot send a slash command of a provider to itself, or to an agent
that opened it, because such a command can change permissions. It can send
/clear and /compact.

--attach attaches a file, once for each file. A message with an attachment
needs no text. The CLI refuses a file that it cannot read, and a message
whose text and attachments hold more than %d MiB together. The Worker infers
the type of each file from its name and its content, and it refuses a file
that the agent's provider cannot read with invalid_argument. The error
states the file.

--at holds the message in the queue until a time:
  - An RFC 3339 time with its offset, such as 2026-11-20T09:00:00+09:00 or
    2026-11-20T00:00:00Z. The CLI assumes no time zone, so a time without an
    offset fails.
  - "+" and a duration from now, such as +10m or +1h30m.
A new schedule must lie in the future. The result states it in UTC.

--request-id makes a retry safe. A second run with the same request id, the
same agent and the same message queues nothing new, and with --wait it
prints the reply to the message of the first run. This holds also after
someone edited the message in the queue: the retry repeats the message that
the first run sent, and the queue keeps the edit. It holds also after
someone removed the message from the queue: for 7 days after the removal, a
retry queues nothing, and with --wait it fails with not_found and exits 6.
A run with the same request id and a message other than the first run's
fails with conflict, even when its message equals the edited one. A retry of
a scheduled message repeats its RFC 3339 timestamp, even after that time has
passed. A relative --at changes on each run and cannot use --request-id.

With --wait, a new message to an agent waiting for permission exits 5.
An explicit --request-id can still match an input the Worker recorded.
The command waits until the agent settles and prints the last reply as the
transcript shows it, or every reply with --all. It exits 6 if the agent
waits for permission or --timeout passes after the Worker acknowledges
the input. The output reports the last confirmed delivery state.
The timeout counts from the Worker's enqueue acknowledgment.`, contracts.MaxAgentInputItemBytes/(1024*1024)),
			Next: []string{
				`leapmux agent wait <agent>`,
				`leapmux agent messages <agent>`,
				`leapmux agent requests <agent>`,
			},
			Examples: []cli.Example{
				{Command: `leapmux agent send 87a19d5f "Run the tests"`},
				{Comment: "Give the agent new work after its present turn.", Command: `leapmux agent send 87a19d5f "Then update the changelog" --queue`},
				{Comment: "Send the contents of a file.", Command: "leapmux agent send 87a19d5f --file prompt.md"},
				{Comment: "Send a message that starts with a dash.", Command: `leapmux agent send 87a19d5f -- "-v is the verbose flag"`},
				{Comment: "Ask a question and print the answer.", Command: `leapmux agent send 87a19d5f "Which tests fail?" --wait --timeout 30m`},
				{Comment: "Attach a screenshot and a log.", Command: `leapmux agent send 87a19d5f "Why does the page look like this?" --attach screenshot.png --attach console.log`},
				{Comment: "Send the message in ten minutes.", Command: `leapmux agent send 87a19d5f "Check the deploy" --at +10m`},
				{Comment: "Send a message that a retry of the same command does not send twice.", Command: `leapmux agent send 87a19d5f "Run the release checklist" --request-id release-2026-11-19`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("file", "", `read the message from this file ("-" reads stdin)`)
				fs.StringArray("attach", nil, "attach this file; repeat it for more than one")
				fs.String("at", "", "hold the message until this time: an RFC 3339 time with its offset, or + and a duration from now, such as +10m")
				fs.Bool("queue", false, "deliver the message after the agent's running turn and its background tasks")
				fs.Bool("steer", false, "deliver the message into the agent's running turn, or fail when the turn cannot take it")
				fs.Bool("preempt", false, "interrupt the running turn so that the agent reads this message next")
				addRequestIDFlag(fs)
				fs.Bool(sendExactAttemptFlag, false, "retry an input on the original agent attempt")
				_ = fs.MarkHidden(sendExactAttemptFlag)
				for _, name := range []string{"file", "attach", "at", "queue", "steer", "preempt", "request-id"} {
					cli.SetFlagGroup(fs, name, "Message")
				}
				fs.Bool("wait", false, "wait until the agent settles after the message, then print its last reply")
				fs.Bool("all", false, "with --wait, print every reply after the message, not only the last one")
				fs.Duration("timeout", 0, "with --wait, stop waiting after this long, such as 90s or 30m; 0 waits without a limit")
				addOutputSchemaFlags(fs)
				for _, name := range []string{"wait", "all", "timeout", outputSchemaFlag, schemaRetriesFlag} {
					cli.SetFlagGroup(fs, name, "Wait")
				}
				addTargetWorkspaceFlag(fs)
				cli.SetFlagGroup(fs, "workspace", "Scope")
			},
			Complete: completeTargets,
			Run:      runAgentSend,
		}), "Core"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:   "wait <agent>...",
			Short: "Wait for agents to settle or ask for input",
			// The calling agent cannot settle while it waits, so the wait
			// refuses it, and the help offers no "self".
			Args: map[string]string{"agent": resolve.KindAgent.HelpWithoutSelf()},
			Long: `By default, wait until each agent settles or has a request ready for an answer.
Use --any to return on the first match. An explicit --until replaces both
defaults. Repeat --until to accept alternatives. Each agent can match a
different condition. The initial snapshot counts.

"settled" matches idle or waiting_for_user. An idle agent with an active
turn or input ready for dispatch still has work to do and does not match.
"request" matches both blocking and non-blocking requests. An unanswered
request matches again on the next wait.

STATE shows the last activity. REASON shows the first match for each agent.
A ready request takes precedence over activity in the same snapshot, even
when the agent is working or idle. Inspect the handles in REQUESTS with
"leapmux agent requests <agent>" before answering.

The command prints every target and exits 0 on success. It exits 6 if the
timeout expires or closed agents make the wait impossible.`,
			Examples: []cli.Example{
				{Command: "leapmux agent wait 87a19d5f"},
				{Comment: "Wait for activity alone, ignoring non-blocking questions.", Command: "leapmux agent wait 87a19d5f --until settled"},
				{Comment: "Wait for an agent to finish or ask for input.", Command: "leapmux agent wait 87a19d5f --until idle --until request"},
				{Comment: "Wait up to 10 minutes for a request from either agent.", Command: "leapmux agent wait 87a19d5f 5c2e0b91 --until request --any --timeout 10m"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArray("until", defaultWaitConditions(), "a condition to wait for. Repeat to accept alternatives")
				cli.SetEnum(fs, "until", waitUntilTokens()...)
				fs.Bool("any", false, "end the wait as soon as one agent matches")
				fs.Duration("timeout", 0, "stop waiting after this long, such as 90s or 10m; 0 waits without a limit")
				addTargetWorkspaceFlag(fs)
			},
			Complete: completeOtherAgents,
			Run:      runAgentWait,
		}), "Core"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "requests [agent]...",
			Aliases: []string{"req"},
			Short:   "List the permission prompts, plans and questions that agents wait on (default: every agent)",
			Args:    map[string]string{"agent": resolve.KindAgent.Help() + " Without one, the command lists the requests of every agent."},
			Long: `List the requests that agents wait on: permission prompts, plans to approve,
questions, MCP elicitation forms and extension dialogs.

Each request prints with its handle. "agent approve", "agent deny" and
"agent answer" take the agent and the handle, or a unique prefix of the
handle. A request that the agent replaces gets a new handle, so an answer
never reaches a request that you did not read.

The text form prints each request in full, with the numbers that --option
takes. For a call that changes files, it prints each file with its old and
its new lines in place of the arguments. It shows the Markdown of a request as plain text: the message and
the context of a question, and the message, the description and the field
descriptions of a form. A table shows in columns, and a code block or a
Mermaid diagram as its source between fences. --json prints each prompt as
data. It keeps the Markdown, and message_mime_type, context_mime_type,
description_mime_type and field_description_mime_type state
"text/markdown" beside the Markdown that they name.`,
			Next: []string{
				`leapmux agent approve <agent> [request]`,
				`leapmux agent deny <agent> [request]`,
				`leapmux agent answer <agent> [request] --option 1`,
			},
			Examples: []cli.Example{
				{Command: "leapmux agent requests"},
				{Comment: "List the requests of one agent, as JSON.", Command: "leapmux agent requests 87a19d5f --json"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addTargetWorkspaceFlagWithUsage(fs, `scope listing or target lookup to this workspace (an id, a prefix, "title:<title>" or "self")`)
			},
			Complete: completeTargets,
			Run:      runAgentRequests,
		}), "Prompts & Control"),
		cli.SetCommandGroup(newAgentWatchRequestsCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentDefaultsCommand(), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "approve <agent> [request]",
			Short:   "Approve a permission prompt or a plan, or confirm a dialog",
			Mutates: true,
			Args:    map[string]string{"agent": resolve.KindAgent.HelpWithoutSelf(), "request": requestArgHelp},
			Long: `Approve a pending request:

  - A permission prompt: its one-time approval. Choose another option, such
    as an approval for the session, with "agent answer --option". With
    --permissions, the agent then also gets that permission preset.
  - A plan: the approval. --permission-mode and --clear-context set how the
    agent implements it.
  - An MCP elicitation: the accept, with the form's default values. Fill a
    form with "agent answer --field".
  - A confirm dialog: the confirmation.

When [request] is omitted and the agent has exactly one pending request, it
approves that request automatically. A single globally unique request handle
also resolves its owning agent automatically.

An agent cannot answer its own requests, or those of an agent that opened it.`,
			Examples: []cli.Example{
				{Command: "leapmux agent approve 87a19d5f 3kQ9xZ1b"},
				{Comment: "Approve the agent's sole pending request.", Command: "leapmux agent approve 87a19d5f"},
				{Comment: "Approve a plan, and implement it in a fresh context.", Command: "leapmux agent approve 87a19d5f 3kQ9 --permission-mode acceptEdits --clear-context"},
				{Comment: "Approve a permission prompt, then switch the agent to its Smart permissions.", Command: "leapmux agent approve 87a19d5f 3kQ9 --permissions smart"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addPlanApprovalFlags(fs)
				addPermissionsFlag(fs)
				addTargetWorkspaceFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"permission-mode": completeAgentOptionFlag("permission-mode"),
			},
			Complete: completeOtherAgents,
			Run:      runAgentApprove,
		}), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "deny <agent> [request]",
			Short:   "Refuse a permission prompt, a plan, a question or a dialog",
			Mutates: true,
			Args:    map[string]string{"agent": resolve.KindAgent.HelpWithoutSelf(), "request": requestArgHelp},
			Long: fmt.Sprintf(`Refuse a pending request:

  - A permission prompt: its one-time refusal, with --message as the reason.
    Some agents end their turn after a refusal without a reason.
  - A plan: the refusal, with --message as what to change.
  - A question: the refusal to answer, with --message as the reason.
  - An MCP elicitation: the decline.
  - A dialog: the refusal of a confirm dialog, or the cancel of another.

--attach adds a file to the refusal of a permission prompt or of a plan,
once for each file, with or without --message. The Worker saves the files on
the machine of the agent and gives the agent their paths. The reason and the
files hold at most %d MiB together.

When [request] is omitted and the agent has exactly one pending request, it
refuses that request automatically. A single globally unique request handle
also resolves its owning agent automatically.

An agent cannot answer its own requests, or those of an agent that opened it.`, contracts.MaxAgentInputItemBytes/(1024*1024)),
			Examples: []cli.Example{
				{Command: `leapmux agent deny 87a19d5f 3kQ9xZ1b --message "Run the unit tests only"`},
				{Comment: "Refuse a plan, and attach the log that explains why.", Command: `leapmux agent deny 87a19d5f --message "The migration fails." --attach migrate.log`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringP("message", "m", "", "the reason of the refusal, which the agent reads")
				fs.StringArray("attach", nil, "attach this file to the refusal; repeat it for more than one")
				addTargetWorkspaceFlag(fs)
			},
			Complete: completeOtherAgents,
			Run:      runAgentDeny,
		}), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "answer <agent> [request] [text]...",
			Short:   "Answer a question, fill a form, or choose any offered option",
			Mutates: true,
			Args: map[string]string{
				"agent":   resolve.KindAgent.HelpWithoutSelf(),
				"request": requestArgHelp,
				"text":    `A typed answer, or "-" to read it from standard input. With several questions, write "<question>:<text>".`,
			},
			Long: fmt.Sprintf(`Answer a pending request with any answer that it offers. "agent requests"
numbers the options of each request. When [request] is omitted and the agent
has exactly one pending request, it answers that request automatically.

  - A question: --option chooses an option, and --text (or a text argument)
    gives a typed answer. Use --text when omitting [request] so the typed
    text is never parsed as a request handle. A multiple-choice question
    takes both: the answer then holds the chosen options and the text. With
    several questions, write each value as "<question>:<value>", such as
    --option 2:1 or --text "1:Use the cache". A question that no --option
    answers keeps the options that the agent selected for it, which "agent
    requests" shows as its default. But a text or a file replaces the
    default of a question that takes one answer. With no value at all, the
    command sends the defaults, which must answer every question that needs
    an answer.
  - A permission prompt: --option chooses any option, such as an approval
    for the session. --message gives the reason of a refusing option.
  - A plan: --option chooses one of its choices. --message gives what to
    change, and --permission-mode and --clear-context apply to an approval.
  - An MCP elicitation: --field fills the form, once for each field, or
    once for each value of a list field. A field that "agent requests"
    lists with a condition takes a value only when the condition holds,
    and a field that it does not list keeps its default. --option chooses
    an accept choice. The command asks for each secret field at a terminal
    prompt, and no --field takes it.
  - An input or editor dialog: --text or a text argument.
  - A secret dialog, such as a sudo password: the command asks for the
    secret at a terminal prompt that does not echo it. No argument takes
    it, because a shell history and a process listing keep each argument.

--attach adds a file to the answer of a question, or to the reason of a
refusing option or choice, once for each file. A file needs no text beside
it. With several questions, write "<question>:<path>", such as
--attach 2:err.log. The Worker saves the files on the machine of the agent and
gives the agent their paths. The texts and the files of one answer hold at
most %d MiB together.

An agent cannot answer its own requests, or those of an agent that opened it.`, contracts.MaxAgentInputItemBytes/(1024*1024)),
			Examples: []cli.Example{
				{Comment: "Choose the second option of a question.", Command: "leapmux agent answer 87a19d5f 3kQ9 --option 2"},
				{Comment: "Choose an option and add typed text without specifying the sole request handle.", Command: `leapmux agent answer 87a19d5f --option 1 --text "Also check metrics"`},
				{Comment: "Answer an agent's sole pending question or input dialog with typed text.", Command: `leapmux agent answer 87a19d5f --text "v2.4.0"`},
				{Comment: "Choose two options of a multiple-choice question, and type one more answer.", Command: `leapmux agent answer 87a19d5f 3kQ9 --option 1 --option 3 "Metrics"`},
				{Comment: "Answer two questions.", Command: `leapmux agent answer 87a19d5f 3kQ9 --option 1:2 "2:Use the staging database"`},
				{Comment: "Answer the second question with a file.", Command: "leapmux agent answer 87a19d5f 3kQ9 --option 1:2 --attach 2:schema.sql"},
				{Comment: "Approve a command for the rest of the session.", Command: "leapmux agent answer 87a19d5f 3kQ9 --option 2"},
				{Comment: "Fill an MCP form.", Command: "leapmux agent answer 87a19d5f 3kQ9 --field repository=leapmux --field private=true"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringArray("option", nil, `an option by its number, or "<question>:<number>" with several questions; repeat it for more than one`)
				fs.StringArray("text", nil, `a typed answer (or "-" to read stdin); repeat for more than one`)
				fs.StringArray("field", nil, "a form field as <name>=<value>; repeat it for more than one")
				fs.StringArray("attach", nil, `attach this file to the answer, as "<question>:<path>" with several questions; repeat it for more than one`)
				fs.StringP("message", "m", "", "the reason of a refusing option or choice, which the agent reads")
				for _, name := range []string{"option", "text", "field", "attach", "message"} {
					cli.SetFlagGroup(fs, name, "Answer")
				}
				addPlanApprovalFlags(fs)
				for _, name := range []string{"permission-mode", "clear-context"} {
					cli.SetFlagGroup(fs, name, "Plan Approval")
				}
				addTargetWorkspaceFlag(fs)
				cli.SetFlagGroup(fs, "workspace", "Scope")
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"permission-mode": completeAgentOptionFlag("permission-mode"),
			},
			Complete: completeOtherAgents,
			Run:      runAgentAnswer,
		}), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "interrupt <agent>...",
			Short:   "Stop the current turn of one or more agents",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux agent interrupt 87a19d5f"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("reason", "", "a reason that the agent's transcript records")
				addTargetWorkspaceFlag(fs)
			},
			Complete: completeTargets,
			Run:      runAgentInterrupt,
		}), "Prompts & Control"),
		cli.SetCommandGroup(newAgentRestartCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentClearCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentCompactCommand(), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "set <agent>",
			Short:   "Change an agent's model, effort, permission mode, role or another option",
			Mutates: true,
			Long: `Change an agent's model, effort, permission mode, role or another option.

A running agent gets the instructions and the entries of a new role with its next
input. The model and the other choices of the role count only at the start of an
agent. "--role none" removes the role.

An agent cannot change its own permissions, role or other options, or those of an
agent that opened it. It can change its own model and effort, and every setting
of another agent. A terminal that an agent opened has the same limits.`,
			Examples: []cli.Example{
				{Command: "leapmux agent set 87a19d5f --model opus --effort high"},
				{Comment: "Set an option that only one provider has.", Command: "leapmux agent set 87a19d5f --option permission_profile=:workspace"},
				{Comment: "Select the agent's Bypass permission preset.", Command: "leapmux agent set 87a19d5f --permissions bypass"},
				{Command: "leapmux agent set 87a19d5f --role Reviewer"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("model", "", "model id")
				fs.String("effort", "", "effort id")
				fs.String("permission-mode", "", "permission mode")
				addPermissionsFlag(fs)
				fs.StringArray("option", nil, `provider option as key=value. Repeat this flag to set multiple options. Run "agent get --options" to list options`)
				fs.String(roleFlag, "", `the role: its name, its id, or a unique prefix of its id; "none" removes the role`)
				addTargetWorkspaceFlag(fs)
			},
			FlagComplete: mergeFlagCompletions(agentOptionFlagCompletions(), map[string]cobra.CompletionFunc{roleFlag: completeRoleFlag}),
			Complete:     completeTargets,
			Run:          runAgentSet,
		}), "Prompts & Control"),
		cli.SetCommandGroup(cli.NewLeaf(cli.Leaf{
			Use:     "messages [agent]",
			Aliases: []string{"msg"},
			Short:   "Print an agent's messages, or follow new ones (default: this agent)",
			Long: `Print an agent's messages, or follow new ones.

A message that another agent sent prints its sender after its source, and
--json states the sender as sender.`,
			Examples: []cli.Example{
				{Command: "leapmux agent messages 87a19d5f"},
				{Comment: "Print new messages as they arrive, one JSON envelope per line.", Command: "leapmux agent messages 87a19d5f --follow --json"},
			},
			Flags: func(fs *pflag.FlagSet) {
				// A single page anchor mirrors MessagePageAnchor: latest (default),
				// oldest, before, or after. `before`/`after` page relative to
				// --cursor-seq; `latest`/`oldest` ignore it. One selector instead of
				// three mutually-exclusive flags -- you can't pick two pages at once.
				fs.String("anchor", "latest", "page to print")
				cli.SetEnum(fs, "anchor", "latest", "oldest", "before", "after")
				fs.Int64("cursor-seq", 0, "the seq that --anchor before or after starts from; the page excludes it")
				fs.Int64("around", 0, "center the page around this sequence number")
				fs.IntP("limit", "n", contracts.MessagePageLimit, "messages per page")
				fs.BoolP("follow", "f", false, "print new messages as they arrive, until interrupted")
				for _, name := range []string{"anchor", "cursor-seq", "around", "limit", "follow"} {
					cli.SetFlagGroup(fs, name, "Pagination")
				}
				fs.Bool("raw", false, "print raw provider JSON payloads in text mode")
				fs.Bool("full", false, "do not truncate long message lines in text mode")
				fs.Bool("markdown", false, "render messages as Markdown sections")
				fs.Bool("summary", false, "append current goal, todos, and active background tasks after the messages")
				for _, name := range []string{"raw", "full", "markdown", "summary"} {
					cli.SetFlagGroup(fs, name, "Display")
				}
				addTargetWorkspaceFlag(fs)
				fs.Bool("include-closed", false, "allow reading retained messages of a closed agent")
				fs.String("worker", "", "Worker hosting the agent (id, prefix, or name); helpful with --include-closed")
				for _, name := range []string{"workspace", "include-closed", "worker"} {
					cli.SetFlagGroup(fs, name, "Scope")
				}
			},
			Complete: completeTargets,
			Run:      runAgentMessages,
		}), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentQueueCommand(), "Queue & Goals"),
		cli.SetCommandGroup(newAgentGoalCommand(), "Queue & Goals"),
		cli.SetCommandGroup(newAgentTodosCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentTasksCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentUsageCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentTreeCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentOpenTabCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentStartupCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentRetryTurnCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentApproveReviewCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentMessageCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentSpanCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentLandmarksCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentExportCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentRecoveriesCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentRecoverCommand(), "Prompts & Control"),
		cli.SetCommandGroup(newAgentSearchCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentForkCommand(), "Core"),
		cli.SetCommandGroup(newAgentRequestStatusCommand(), "Transcript & Inspection"),
		cli.SetCommandGroup(newAgentLaunchStatusLeaf(), "Transcript & Inspection"),
		cli.SetCommandGroup(withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "providers [provider]",
			Short: "List providers, permission presets, options, and directory capabilities on a Worker",
			Args: map[string]string{
				"provider": "Optional provider name or alias to inspect (such as codex).",
			},
			Long: `List providers, permission presets, options, and directory capabilities on a Worker.

Pass --options to include each provider's models, efforts, and permission modes.
Pass --refresh with --options to probe each listed provider live before printing.

The table columns and corresponding structured output fields describe
additional directory support:

- EXTRA DIRS (supports_additional_dirs) applies to --add-dir on a fresh launch, including "agent fork --fresh".
- CHECK AT START (checks_additional_dirs_at_start) means the provider must confirm the grant during startup for a supported launch.
- RESUME DIRS (supports_additional_dirs_on_resume) applies to --add-dir with "agent open --resume".
- FORK DIRS (supports_additional_dirs_on_fork) applies to --add-dir when "agent fork" copies the session history.

The Worker refuses unsupported directory operations before publishing a tab.
A provider that refuses the grant during startup can leave a published agent ID
even though the command exits with an error. Inspect that ID with "agent get"
on the same Worker and use the status command from the receipt when it is present.
When the receipt includes a replay command, run it as printed to repeat the
exact request, including its directory order, on the same Hub and Worker.
Replaying an already published attempt keeps its original agent ID.`,
			Examples: []cli.Example{
				{Command: "leapmux agent providers"},
				{Command: "leapmux agent providers --worker name:build-box"},
				{Comment: "Show the models and options of one provider.", Command: "leapmux agent providers codex --options"},
				{Comment: "Probe live options from every installed provider.", Command: "leapmux agent providers --options --refresh"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addWorkerFlag(fs)
				fs.Bool("options", false, "include each provider's option groups and choices")
				fs.Bool("refresh", false, "probe live option groups for each listed provider (requires --options)")
			},
			Complete: func(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
				if spec.Name == "provider" {
					return completeProviderFlag(cmd, nil, word)
				}
				return nil, cobra.ShellCompDirectiveNoFileComp
			},
			Run: runAgentProviders,
		}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow}), "Discovery"),
		cli.SetCommandGroup(newAgentSessionsCommand(), "Discovery"),
		cli.SetCommandGroup(newTabCloseLeafFor(resolve.KindAgent), "Core"),
		cli.SetCommandGroup(newTabRenameLeafFor(resolve.KindAgent), "Core"),
		cli.SetCommandGroup(newTabRevealLeafFor(resolve.KindAgent), "Core"),
	), "ag")
	cmd.AddCommand(
		cli.SetCommandGroup(newAgentBtwCommand(), "Core"),
		cli.SetCommandGroup(newAgentFailoverCommand(), "Core"),
	)
	return cmd
}

// inputText reads the text of a message: the positional argument argName,
// "-" for stdin, or --file. Exactly one source applies, and the text must
// not be empty.
func inputText(inv *cli.Invocation, argName string) (string, error) {
	hasArg := inv.HasArg(argName)
	if inv.Changed("file") {
		if hasArg {
			return "", cli.Usagef("give the text as an argument or with --file, not both")
		}
		data, err := readFileOrStdin(inv.Stdin, stringFlag(inv, "file"), "--file")
		if err != nil {
			return "", err
		}
		return nonEmptyText(string(data))
	}
	if !hasArg {
		return "", cli.Usagef("missing <%s>", argName).
			WithHint(`give it as an argument, as "-" to read stdin, or with --file`)
	}
	text := inv.Arg(argName)
	if text == "-" {
		data, err := readStdinGuarded(inv.Stdin)
		if err != nil {
			return "", err
		}
		text = string(data)
	}
	return nonEmptyText(text)
}

func nonEmptyText(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", cli.Usagef("the text is empty")
	}
	return text, nil
}

// workerAgents are agents of one Worker, which one channel to that Worker
// serves.
type workerAgents struct {
	workerID string
	agentIDs []string
}

// groupAgentsByWorker groups the agents by Worker, in the order of the first
// agent of each, and lists the agents in the order of the arguments. An
// agent that two arguments give counts once, at its first place.
func groupAgentsByWorker(targets []tabTarget) (groups []workerAgents, agentIDs []string) {
	seen := map[string]bool{}
	for _, t := range targets {
		if seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		agentIDs = append(agentIDs, t.ID)
		i := slices.IndexFunc(groups, func(g workerAgents) bool { return g.workerID == t.WorkerID })
		if i < 0 {
			groups = append(groups, workerAgents{workerID: t.WorkerID})
			i = len(groups) - 1
		}
		groups[i].agentIDs = append(groups[i].agentIDs, t.ID)
	}
	return groups, agentIDs
}

// agentResult is the result of a command that acted on an agent and has
// nothing else to report.
type agentResult struct {
	ID string `json:"id"`
	// InputID is the id of the input that the agent queued.
	InputID string `json:"input_id,omitempty"`
	// RequestID is the explicit or auto-generated idempotency key for safe retry.
	RequestID string `json:"request_id,omitempty"`
	// ScheduledAt is the UTC time before which the agent does not read the
	// input, for a message that --at holds.
	ScheduledAt string `json:"scheduled_at,omitempty"`
	// Delivery says whether the agent has the input, or why the input waits.
	Delivery inputDeliveryState `json:"delivery,omitempty"`
}

// QuietLines prints the newly queued input ID when present (for agent send,
// clear, compact), otherwise the agent ID.
func (r agentResult) QuietLines() []string {
	if r.InputID != "" {
		return []string{r.InputID}
	}
	if r.ID == "" {
		return nil
	}
	return []string{r.ID}
}

// readSendDelivery reads the delivery options of `agent send`. Without one, the message steers.
// A wait and a schedule queue the message instead: the reply to a steered message is the end of a
// turn that other work started, and a scheduled message has its own time.
func readSendDelivery(inv *cli.Invocation, wait bool) (sendDeliveryMode, error) {
	queue, steer, preempt := boolFlag(inv, "queue"), boolFlag(inv, "steer"), boolFlag(inv, "preempt")
	if (queue && steer) || (queue && preempt) || (steer && preempt) {
		return 0, cli.Usagef("--queue, --steer, and --preempt exclude each other")
	}
	if (steer || preempt) && inv.Changed("at") {
		return 0, cli.Usagef("--steer and --preempt cannot be combined with --at")
	}
	switch {
	case steer:
		return sendDeliverySteer, nil
	case preempt:
		return sendDeliveryPreempt, nil
	case queue, wait, inv.Changed("at"):
		return sendDeliveryNormal, nil
	default:
		return sendDeliverySteerOrQueue, nil
	}
}

// runAgentSend forwards a user message to the agent. The Worker queues it. The
// command then asks the Worker to deliver it earlier, as the delivery options
// state (see readSendDelivery). With --wait, it waits for the agent's reply.
func runAgentSend(inv *cli.Invocation) (any, error) {
	wait := boolFlag(inv, "wait")
	delivery, err := readSendDelivery(inv, wait)
	if err != nil {
		return nil, err
	}
	if err := validateWaitDependentFlags(inv, wait); err != nil {
		return nil, err
	}
	timeout, err := waitTimeoutFlag(inv)
	if err != nil {
		return nil, err
	}
	spec, err := readSendSpec(inv, time.Now())
	if err != nil {
		return nil, err
	}
	promptUsedStdin := (inv.HasArg("text") && inv.Arg("text") == "-") || (inv.Changed("file") && stringFlag(inv, "file") == "-")
	schemaSpec, err := readOutputSchemaSpec(inv, wait, true, promptUsedStdin)
	if err != nil {
		return nil, err
	}
	// A wait runs until the agent settles, so only each call has a deadline.
	s, reqSession, closeAll, err := openWaitableSession(inv, wait)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	got, err := reqSession.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(reqSession.ctx, s.c, got.WorkerID); err != nil {
		return nil, err
	}
	originalAgentID := got.ID
	exactAttempt := boolFlag(inv, sendExactAttemptFlag)
	if exactAttempt {
		originalAgentID = resolve.ExplicitID(resolve.KindAgent, inv.Arg("agent"))
		if !spec.explicitRequestID || originalAgentID == "" {
			return nil, cli.Usagef("--%s requires a full agent ID and --request-id", sendExactAttemptFlag)
		}
	}
	inputID := requestScopedID(spec.requestID, requestScopeAgentSend, originalAgentID)
	receipt := retryReceipt{
		RequestID:             spec.requestID,
		Explicit:              spec.explicitRequestID,
		QueryCommand:          buildAgentRequestStatusCmd(originalAgentID, spec.requestID),
		RetryCommand:          buildAgentSendRetryCmd(inv, originalAgentID, spec.message.text, wait, spec.requestID),
		DisableUnchangedRetry: !exactAttempt,
	}
	if exactAttempt && got.ID != originalAgentID {
		receipt.RetryCommand = ""
		return nil, wrapRetryReceipt(sendAttemptReplaced(originalAgentID), retryStageBeforeSend, receipt)
	}
	if !wait {
		stage := retryStageBeforeSend
		result := agentResult{ID: got.ID, InputID: inputID, RequestID: spec.requestID, ScheduledAt: spec.message.scheduledAt}
		var hint string
		// settle asks for the early delivery of the queued message, and then says where the message is.
		settle := func(call workerCaller, agentID string, queue *leapmuxv1.AgentInputQueueSnapshot, acceptedSeq int64) error {
			if acceptedSeq > 0 || !delivery.asksFor(findQueuedInput(queue, inputID)) {
				result.Delivery, hint = inputDelivery(agentID, queue, acceptedSeq, inputID, time.Now())
				return nil
			}
			delivered, err := deliverQueuedInput(call, agentID, inputID, delivery, printerNotice(inv))
			if err != nil {
				return err
			}
			if delivered.accepted {
				result.Delivery = inputDelivered
				return nil
			}
			result.Delivery, hint = inputDelivery(agentID, delivered.queue, 0, inputID, time.Now())
			if delivered.comesNext {
				hint = ""
			}
			return nil
		}
		if err := withWorkerChannel(reqSession.ctx, s.c, got.WorkerID, func(w workerCall) error {
			request := spec.message.request(got.ID, inputID)
			request.MustReachAgent = delivery.mustReachAgent()
			request.ExactAttempt = exactAttempt
			stage = retryStageDuringSend
			var ack leapmuxv1.EnqueueAgentInputResponse
			if err := w.Call(reqSession.ctx, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, request, &ack); err != nil {
				return err
			}
			stage = retryStageDuringWait
			call := func(method string, in, out proto.Message) error { return w.Call(reqSession.ctx, method, in, out) }
			return settle(call, got.ID, ack.GetSnapshot(), ack.GetAcceptedSeq())
		}); err != nil {
			if stage != retryStageDuringSend || !ambiguousEnqueueReply(err) {
				return nil, wrapRetryReceipt(err, stage, receipt)
			}
			observation := recoverAgentSend(inv.Context, s.c, got, inputID)
			if observation.changedAttempt(got.ID) {
				receipt.RetryCommand = ""
				receipt.DisableUnchangedRetry = true
			}
			admitted, deliveryErr := observation.confirmEnqueue(inputID, spec.explicitRequestID, delivery)
			if !admitted {
				return nil, wrapRetryReceipt(err, stage, receipt)
			}
			if deliveryErr != nil {
				return nil, wrapRetryReceipt(deliveryErr, retryStageDuringWait, receipt)
			}
			result.ID = observation.agentID
			ctx, cancel := rpcDeadline(inv.Context)
			defer cancel()
			// The receipt proves that the queue has the message, so this sends nothing again. Only a steer needs
			// the Worker once more, so the channel opens at the call.
			call := func(method string, in, out proto.Message) error {
				return withWorkerChannel(ctx, s.c, got.WorkerID, func(w workerCall) error { return w.Call(ctx, method, in, out) })
			}
			if err := settle(call, result.ID, observation.observation.GetSnapshot(), inputAcceptedSeq(observation.observation)); err != nil {
				return nil, wrapRetryReceipt(err, retryStageDuringWait, receipt)
			}
		}
		noticeInputDelivery(inv, hint)
		return result, nil
	}
	result, outcome, stage, err := sendAndWait(s, sendAndWaitRequest{
		target:            got,
		message:           spec.message,
		requestID:         spec.requestID,
		explicitRequestID: spec.explicitRequestID,
		inputID:           inputID,
		delivery:          delivery,
		exactAttempt:      exactAttempt,
		all:               boolFlag(inv, "all"),
		timeout:           timeout,
		schema:            schemaSpec,
	})
	if err != nil {
		if result.replacementObserved {
			receipt.RetryCommand = ""
			receipt.DisableUnchangedRetry = true
		}
		return nil, wrapRetryReceipt(err, stage, receipt)
	}
	result.RequestID = spec.requestID
	if outcome == replyWaitSettled {
		return result, nil
	}
	return nil, agentReplyEnded(inv.Printer, result, outcome, timeout)
}

type agentBatchResult struct {
	Agents []agentResult `json:"agents"`
}

func (r agentBatchResult) QuietLines() []string {
	out := make([]string, 0, len(r.Agents))
	for _, a := range r.Agents {
		out = append(out, a.QuietLines()...)
	}
	return out
}

func runAgentInterrupt(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	targets, err := s.resolveVariadicTabs(resolve.KindAgent, inv.Variadic("agent"), resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	reason := stringFlag(inv, "reason")
	groups, orderedIDs := groupAgentsByWorker(targets)
	for _, grp := range groups {
		if err := maybePreflightWorker(s.ctx, s.c, grp.workerID); err != nil {
			return nil, err
		}
	}
	eg, gctx := errgroup.WithContext(s.ctx)
	eg.SetLimit(detailFanoutLimit)
	for _, grp := range groups {
		eg.Go(func() error {
			return withWorkerChannel(gctx, s.c, grp.workerID, func(w workerCall) error {
				for _, id := range grp.agentIDs {
					if err := w.Call(gctx, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: id, Reason: reason}, nil); err != nil {
						return err
					}
				}
				return nil
			})
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}
	if len(orderedIDs) == 1 {
		return agentResult{ID: orderedIDs[0]}, nil
	}
	rows := make([]agentResult, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		rows = append(rows, agentResult{ID: id})
	}
	return agentBatchResult{Agents: rows}, nil
}

// runAgentGet prints the Worker's record of one agent. It reuses
// ListAgents with a single tab id rather than a GetAgent RPC, since the
// Worker already filters by id.
func runAgentGet(inv *cli.Invocation) (any, error) {
	arg := strings.TrimSpace(inv.Arg("agent"))
	if (arg == "" || arg == resolve.SelfTarget) && (resolve.Listing{}).SelfTabID(resolve.KindAgent) == "" {
		return nil, cli.Usagef(`"self" selects your own agent, and this shell does not run inside a LeapMux agent tab`).
			WithHint("give the agent's id instead")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	got, err := s.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, got.WorkerID); err != nil {
		return nil, err
	}
	info, err := s.agentInfo(got)
	if err != nil {
		return nil, err
	}
	withOptions := boolFlag(inv, "options")
	rows := []agentRow{agentRowOf(info, withOptions)}
	s.nameRoles(rows)
	rows[0].Settings = additionalAgentSettings(info.GetOptionGroups())
	return rows[0], nil
}

// agentInfo reads the Worker's record of the agent t.
func (s *session) agentInfo(t tabTarget) (*leapmuxv1.AgentInfo, error) {
	return readAgentInfo(func(method string, in, out proto.Message) error {
		return callInnerRPC(s.ctx, s.c, t.WorkerID, method, in, out)
	}, t.ID)
}

// agentList is the result of `agent list`.
type agentList struct {
	Agents     []agentRow `json:"agents"`
	hideStatus bool
	wide       bool
}

func (l agentList) DefaultHiddenColumns() []string {
	var hidden []string
	if l.hideStatus {
		hidden = append(hidden, "status")
	}
	if !slices.ContainsFunc(l.Agents, func(r agentRow) bool { return r.Role != "" }) {
		hidden = append(hidden, "role")
	}
	if !l.wide {
		hidden = append(hidden, "working_dir", "additional_dirs", "scratch_id")
	}
	return hidden
}

func (l agentList) QuietLines() []string {
	out := make([]string, 0, len(l.Agents))
	for _, a := range l.Agents {
		out = append(out, a.ID)
	}
	return out
}

// runAgentList lists the agent tabs, each joined with the Worker's record:
// its title, its provider, its state and its model.
func runAgentList(inv *cli.Invocation) (any, error) {
	stateFilter := strings.TrimSpace(stringFlag(inv, "state"))
	if stateFilter != "" && !slices.Contains(enumTokens(leapmuxv1.AgentActivityState(0)), stateFilter) {
		return nil, cli.Usagef("--state must be one of %s; got %q", strings.Join(enumTokens(leapmuxv1.AgentActivityState(0)), ", "), stateFilter)
	}
	providerFilter, err := parseProviderFlag(stringFlag(inv, "provider"))
	if err != nil {
		return nil, err
	}
	if inv.Changed("parent") && strings.TrimSpace(stringFlag(inv, "parent")) == "" {
		return nil, cli.Usagef("--parent is empty")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tabs, err := s.listWorkspaceTabs(leapmuxv1.TabType_TAB_TYPE_AGENT)
	if err != nil {
		return nil, err
	}
	if s.hasActiveWorkerFilter() {
		wid, err := s.resolveFilterWorker()
		if err != nil {
			return nil, err
		}
		tabs = filterTabsByWorker(tabs, wid)
	}
	details, workerNames := fetchTabDetailsAndWorkers(s.ctx, s.c, tabs, true)
	parentID := ""
	if inv.Changed("parent") {
		parentInput := stringFlag(inv, "parent")
		base := s.listing()
		listing := resolve.Listing{
			Tabs: func(context.Context) ([]*leapmuxv1.WorkspaceTab, error) {
				return tabs, nil
			},
			TabTitles: func(_ context.Context, _ []*leapmuxv1.WorkspaceTab) map[string]string {
				titles := make(map[string]string, len(details))
				for id, d := range details {
					titles[id] = d.Title
				}
				return titles
			},
			ParentAgent: func(ctx context.Context, workerID, selfAgentID string) (string, error) {
				if d := details[selfAgentID]; d.Agent != nil {
					return parentOrSpawnerAgentID(d.Agent), nil
				}
				return base.ParentAgent(ctx, workerID, selfAgentID)
			},
		}
		target, err := resolve.Canonical(s.ctx, listing, resolve.KindAgent, parentInput)
		if err != nil && (inv.Changed("workspace") || s.hasActiveWorkerFilter()) && cli.FromError(err).Code == cli.CodeNotFound {
			p, fallbackErr := s.resolveTab(resolve.KindAgent, parentInput, resolve.Need{})
			if fallbackErr != nil {
				return nil, fallbackErr
			}
			target = resolve.Target{ID: p.ID}
			err = nil
		}
		if err != nil {
			return nil, err
		}
		parentID = target.ID
	}
	rows := make([]agentRow, 0, len(tabs))
	for _, t := range tabs {
		var row agentRow
		if d := details[t.GetTab().GetTabId()]; d.Agent != nil {
			if providerFilter != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && d.Agent.GetAgentProvider() != providerFilter {
				continue
			}
			row = agentRowOf(d.Agent, false)
		} else {
			if providerFilter != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
				continue
			}
			// The Worker did not answer: the hub's row is all there is.
			row = agentRow{ID: t.GetTab().GetTabId(), WorkerID: t.GetWorkerId()}
		}
		row.WorkspaceID = t.GetWorkspaceId()
		if name := workerNames[t.GetWorkerId()]; name != "" {
			row.Worker = name
		} else {
			row.Worker = cli.ShortID(t.GetWorkerId())
		}
		if stateFilter != "" && !strings.EqualFold(row.State, stateFilter) {
			continue
		}
		if parentID != "" && row.ParentAgentID != parentID && row.SpawnedByAgentID != parentID {
			continue
		}
		rows = append(rows, row)
	}
	showStatus := boolFlag(inv, "all")
	if !showStatus {
		for _, r := range rows {
			if r.Status != "" && r.Status != "active" {
				showStatus = true
				break
			}
		}
	}
	s.nameRoles(rows)
	return agentList{Agents: rows, hideStatus: !showStatus, wide: inv.Printer.Wide}, nil
}

// providerRow is one agent provider that a Worker offers.
type providerRow struct {
	SupportsAdditionalDirs         bool   `json:"supports_additional_dirs" table:"EXTRA DIRS"`
	ChecksAdditionalDirsAtStart    bool   `json:"checks_additional_dirs_at_start" table:"CHECK AT START"`
	SupportsAdditionalDirsOnResume bool   `json:"supports_additional_dirs_on_resume" table:"RESUME DIRS"`
	SupportsAdditionalDirsOnFork   bool   `json:"supports_additional_dirs_on_fork" table:"FORK DIRS"`
	Name                           string `json:"name" table:"NAME"`
	// Aliases lists every spelling that --provider accepts for the
	// provider, the canonical one first.
	Aliases []string `json:"aliases" table:"ALIASES"`
	// PermissionPresets lists the registered names before native discovery.
	PermissionPresets     []string      `json:"permission_presets" table:"PERMISSION PRESETS"`
	OptionGroupsUpdatedAt string        `json:"option_groups_updated_at,omitempty" table:"-"`
	OptionGroups          optionCatalog `json:"option_groups,omitempty" table:"-"`
	RefreshError          string        `json:"refresh_error,omitempty" table:"-"`

	providerEnum leapmuxv1.AgentProvider
}

// providerList is the result of `agent providers`.
type providerList struct {
	WorkerID  string        `json:"worker_id"`
	Providers []providerRow `json:"providers"`
}

func (l providerList) RenderTextWithOptions(w io.Writer, opts cli.TableOptions) error {
	return cli.WriteTableWithOptions(w, l.Providers, opts)
}

func (l providerList) QuietLines() []string {
	out := make([]string, 0, len(l.Providers))
	for _, p := range l.Providers {
		out = append(out, p.Name)
	}
	return out
}

// providerOptionsTextList renders `agent providers --options` in text mode with
// a heading per provider followed by its optionCatalog text layout.
type providerOptionsTextList struct {
	WorkerID  string        `json:"worker_id"`
	Providers []providerRow `json:"providers"`
}

func (l providerOptionsTextList) RenderText(w io.Writer) error {
	for i, row := range l.Providers {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		header := termsanitize.SingleLine(row.Name)
		if row.OptionGroupsUpdatedAt != "" {
			header += " (updated " + termsanitize.SingleLine(row.OptionGroupsUpdatedAt) + ")"
		}
		if _, err := fmt.Fprintln(w, header); err != nil {
			return err
		}
		if row.RefreshError != "" {
			if _, err := fmt.Fprintf(w, "  refresh error: %s\n", termsanitize.SingleLine(row.RefreshError)); err != nil {
				return err
			}
		}
		if len(row.OptionGroups) > 0 {
			text := termsanitize.Text(strings.TrimPrefix(row.OptionGroups.TextValue(), "\n"))
			if _, err := fmt.Fprintln(w, text); err != nil {
				return err
			}
		}
	}
	return nil
}

type providerOptionTSVRow struct {
	Worker   string `json:"worker" table:"WORKER"`
	Provider string `json:"provider" table:"PROVIDER"`
	Group    string `json:"group" table:"GROUP"`
	Model    string `json:"model" table:"MODEL"`
	Value    string `json:"value" table:"VALUE"`
	Name     string `json:"name" table:"NAME"`
	Vendor   string `json:"vendor" table:"VENDOR"`
	Context  string `json:"context" table:"CONTEXT"`
	Default  string `json:"default" table:"DEFAULT"`
}

type providerOptionTSVList struct {
	Options []providerOptionTSVRow `json:"options"`
}

func buildProviderOptionTSV(workerID string, rows []providerRow) providerOptionTSVList {
	out := make([]providerOptionTSVRow, 0)
	appendGroupRows := func(prov string, group optionGroup, modelID string) {
		for _, choice := range group.Choices {
			isDefault := choice.ID != "" && (choice.ID == group.Default || (group.Default == "" && choice.ID == group.Current))
			ctxStr := ""
			if choice.ContextWindow > 0 {
				ctxStr = strconv.FormatInt(choice.ContextWindow, 10)
			}
			out = append(out, providerOptionTSVRow{
				Worker:   workerID,
				Provider: prov,
				Group:    group.ID,
				Model:    modelID,
				Value:    choice.ID,
				Name:     choice.Name,
				Vendor:   choice.Vendor,
				Context:  ctxStr,
				Default:  strconv.FormatBool(isDefault),
			})
		}
	}
	for _, row := range rows {
		prov := agentlabels.CLIAlias(row.providerEnum)
		if prov == "" {
			prov = row.Name
		}
		for _, group := range row.OptionGroups {
			appendGroupRows(prov, group, "")
			if group.ID == optionids.Model {
				for _, choice := range group.Choices {
					for _, sub := range choice.SubGroups {
						appendGroupRows(prov, sub, choice.ID)
					}
				}
			}
		}
	}
	return providerOptionTSVList{Options: out}
}

func refreshProviderCatalogs(
	s *session,
	workerID string,
	available []*leapmuxv1.AvailableAgentProvider,
) ([]*leapmuxv1.AvailableAgentProvider, []string) {
	updated := slices.Clone(available)
	refreshErrors := make([]string, len(available))
	openErr := runWorkerProviderCalls(s, workerID, available, nil, func(callCtx context.Context, w workerCall, idx int, avail *leapmuxv1.AvailableAgentProvider) {
		refreshOneProviderCatalog(callCtx, w, avail.GetProvider(), updated, refreshErrors, idx)
	})
	if openErr != nil {
		for i := range refreshErrors {
			refreshErrors[i] = openErr.Error()
		}
	}
	return updated, refreshErrors
}

func refreshOneProviderCatalog(
	callCtx context.Context,
	w workerCall,
	provider leapmuxv1.AgentProvider,
	updated []*leapmuxv1.AvailableAgentProvider,
	refreshErrors []string,
	idx int,
) {
	var resp leapmuxv1.RefreshProviderOptionCatalogResponse
	err := w.Call(
		callCtx,
		leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: provider},
		&resp,
	)
	if err != nil {
		refreshErrors[idx] = err.Error()
		return
	}
	if resp.GetProvider() != nil {
		updated[idx] = resp.GetProvider()
	}
}

func filterAvailableProviders(
	availableList []*leapmuxv1.AvailableAgentProvider,
	filterProvider leapmuxv1.AgentProvider,
	workerID string,
) ([]*leapmuxv1.AvailableAgentProvider, error) {
	if filterProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return availableList, nil
	}
	for _, available := range availableList {
		if available.GetProvider() == filterProvider {
			return []*leapmuxv1.AvailableAgentProvider{available}, nil
		}
	}
	return nil, cli.Newf(cli.CodeNotFound, "%s is not available on Worker %s", agentProviderName(filterProvider), cli.ShortID(workerID)).
		WithHint("run `leapmux doctor --provider %s` to see why", agentlabels.CLIAlias(filterProvider))
}

// runAgentProviders lists the agent providers a worker supports.
func runAgentProviders(inv *cli.Invocation) (any, error) {
	showOptions := boolFlag(inv, "options")
	refresh := boolFlag(inv, "refresh")
	if refresh && !showOptions {
		return nil, cli.Usagef("--refresh requires --options")
	}

	var filterProvider leapmuxv1.AgentProvider
	if raw := strings.TrimSpace(inv.Arg("provider")); raw != "" {
		p, err := parseProviderFlag(raw)
		if err != nil {
			return nil, err
		}
		filterProvider = p
	}

	s, reqSession, closeAll, err := openWaitableSession(inv, refresh)
	if err != nil {
		return nil, err
	}
	defer closeAll()

	workerID, err := reqSession.workerScope()
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(reqSession.ctx, reqSession.c, workerID); err != nil {
		return nil, err
	}

	var (
		availableList []*leapmuxv1.AvailableAgentProvider
		refreshErrors []string
	)
	if refresh {
		// Share one E2EE worker channel across ListAvailableProviders and all
		// RefreshProviderOptionCatalog RPCs to avoid a redundant Noise handshake.
		openErr := withWorkerChannel(reqSession.ctx, reqSession.c, workerID, func(w workerCall) error {
			var resp leapmuxv1.ListAvailableProvidersResponse
			if err := w.Call(reqSession.ctx, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, &leapmuxv1.ListAvailableProvidersRequest{}, &resp); err != nil {
				return err
			}
			filtered, filterErr := filterAvailableProviders(resp.GetProviders(), filterProvider, workerID)
			if filterErr != nil {
				return filterErr
			}
			availableList = slices.Clone(filtered)
			if len(availableList) == 0 {
				return nil
			}
			refreshErrors = make([]string, len(availableList))
			untimedIPCLane(&w)
			return fanOutProviderCalls(s.ctx, w, availableList, func(callCtx context.Context, w workerCall, idx int, avail *leapmuxv1.AvailableAgentProvider) {
				refreshOneProviderCatalog(callCtx, w, avail.GetProvider(), availableList, refreshErrors, idx)
			})
		})
		if openErr != nil {
			return nil, openErr
		}
		for i, errMsg := range refreshErrors {
			if errMsg != "" && inv.Printer != nil {
				_ = inv.Printer.Notice("could not refresh %s: %s (keeping stored catalog)", agentProviderName(availableList[i].GetProvider()), errMsg)
			}
		}
	} else {
		var resp leapmuxv1.ListAvailableProvidersResponse
		if err := callInnerRPC(reqSession.ctx, reqSession.c, workerID, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, &leapmuxv1.ListAvailableProvidersRequest{}, &resp); err != nil {
			return nil, err
		}
		availableList, err = filterAvailableProviders(resp.GetProviders(), filterProvider, workerID)
		if err != nil {
			return nil, err
		}
	}

	rows := make([]providerRow, 0, len(availableList))
	for i, available := range availableList {
		provider := available.GetProvider()
		presets := make([]string, 0, len(available.GetPermissionPresets()))
		for _, preset := range available.GetPermissionPresets() {
			presets = append(presets, optionids.PermissionPresetName(preset.GetKind()))
		}
		row := providerRow{
			Name:                           agentProviderName(provider),
			Aliases:                        agentlabels.AliasesFor(provider),
			PermissionPresets:              presets,
			SupportsAdditionalDirs:         available.GetSupportsAdditionalDirs(),
			ChecksAdditionalDirsAtStart:    available.GetChecksAdditionalDirsAtStart(),
			SupportsAdditionalDirsOnResume: available.GetSupportsAdditionalDirsOnResume(),
			SupportsAdditionalDirsOnFork:   available.GetSupportsAdditionalDirsOnFork(),
			providerEnum:                   provider,
		}
		if showOptions {
			row.OptionGroupsUpdatedAt = available.GetOptionGroupsUpdatedAt()
			row.OptionGroups = optionGroupsOf(available.GetOptionGroups())
			if i < len(refreshErrors) && refreshErrors[i] != "" {
				row.RefreshError = refreshErrors[i]
			}
		}
		rows = append(rows, row)
	}

	if showOptions && inv.Printer != nil {
		switch inv.Printer.Format {
		case cli.FormatTSV:
			return buildProviderOptionTSV(workerID, rows), nil
		case cli.FormatText:
			return providerOptionsTextList{WorkerID: workerID, Providers: rows}, nil
		case cli.FormatJSON, cli.FormatNDJSON, cli.FormatQuiet:
			return providerList{WorkerID: workerID, Providers: rows}, nil
		}
	}
	return providerList{WorkerID: workerID, Providers: rows}, nil
}

// providerListerFn is the inner-RPC seam resolveProvider issues its one call
// through, so it can be unit-tested without standing up a real E2EE channel or
// local-IPC socket.
//
// It matches workerCall.Call rather than a free function: the worker and the
// transport are already bound by the caller, so this names only the method and
// its messages -- and there is no per-call workerID for a caller to pass
// inconsistently with the channel it is reusing.
type providerListerFn func(ctx context.Context, method string, in proto.Message, out proto.Message) error

// defaultProviderInput returns the trimmed provider selection from --provider,
// falling back when the flag is unset to $LEAPMUX_CONTROL_AGENT_PROVIDER and
// then the saved control context provider.
func defaultProviderInput(inv *cli.Invocation) string {
	if inv.Changed("provider") {
		return strings.TrimSpace(stringFlag(inv, "provider"))
	}
	if env := strings.TrimSpace(os.Getenv(controlenv.AgentProviderVariable)); env != "" {
		return env
	}
	if ctxCfg, err := control.LoadContext(); err == nil {
		return strings.TrimSpace(ctxCfg.Provider)
	}
	return ""
}

// parseProviderFlag trims raw and parses it into an AgentProvider enum.
// Empty or whitespace-only input returns AGENT_PROVIDER_UNSPECIFIED and nil.
func parseProviderFlag(raw string) (leapmuxv1.AgentProvider, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil
	}
	p, ok := agentlabels.ParseProvider(trimmed)
	if !ok {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, cli.Usagef("unknown --provider %q", trimmed).
			WithHint("accepted values: %s", strings.Join(agentlabels.AllAliases(), ", "))
	}
	return p, nil
}

// resolveProvider turns the user-supplied --provider value (possibly
// pre-filled from $LEAPMUX_CONTROL_AGENT_PROVIDER) into an
// AgentProvider enum, querying the worker's installed providers when
// the caller passed no value at all.
//
// Three rejection paths, each with a code a script can branch on:
//
//   - raw trimmed != "" and not a known alias → usage (lists every alias the
//     parser accepts; the typo is local, no need for an RPC).
//   - raw trimmed == "" and the worker reports zero installed providers →
//     conflict, with a fix-it hint.
//   - raw trimmed == "" and the worker reports more than one → usage, with the
//     display names of what's installed.
//
// The exactly-one case is the silent success path: a worker with a
// single provider needs no `--provider` flag at all, matching the
// frontend's first-launch UX where the picker auto-selects when only
// one option is available.
func resolveProvider(ctx context.Context, raw string, list providerListerFn) (leapmuxv1.AgentProvider, error) {
	p, err := parseProviderFlag(raw)
	if err != nil {
		return 0, err
	}
	if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return p, nil
	}
	providers, err := listAvailableProviders(ctx, list)
	if err != nil {
		return 0, err
	}
	return chooseDefaultProvider(providers)
}

func chooseDefaultProvider(providers []*leapmuxv1.AvailableAgentProvider) (leapmuxv1.AgentProvider, error) {
	switch len(providers) {
	case 0:
		return 0, cli.Newf(cli.CodeConflict, "the Worker has no agent provider installed").
			WithHint("install a provider on the Worker, or pass --provider")
	case 1:
		return providers[0].GetProvider(), nil
	default:
		names := make([]string, 0, len(providers))
		for _, p := range providers {
			names = append(names, agentlabels.DisplayName(p.GetProvider()))
		}
		return 0, cli.Usagef("the Worker offers more than one provider (%s)", strings.Join(names, ", ")).
			WithHint("pass --provider to choose one")
	}
}

func listAvailableProviders(ctx context.Context, list providerListerFn) ([]*leapmuxv1.AvailableAgentProvider, error) {
	var resp leapmuxv1.ListAvailableProvidersResponse
	err := list(ctx, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, &leapmuxv1.ListAvailableProvidersRequest{}, &resp)
	return resp.GetProviders(), err
}

// launchDefaultProviderFromStore picks the installed launch-default provider for the caller's
// context (opened_by_agents when running in an agent tab or an agent-opened terminal, new_tabs
// otherwise).
func launchDefaultProviderFromStore(
	store *leapmuxv1.GetAccountStoreResponse,
	agentTab bool,
	providers []*leapmuxv1.AvailableAgentProvider,
) leapmuxv1.AgentProvider {
	if store == nil || len(providers) == 0 {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	}
	ld := store.GetLevel().GetLaunchDefaults()
	def := ld.GetNewTabs()
	if agentTab || store.GetCallerIsAgent() {
		def = ld.GetOpenedByAgents()
	}
	p := def.GetProvider()
	if p == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	}
	if slices.ContainsFunc(providers, func(ap *leapmuxv1.AvailableAgentProvider) bool { return ap.GetProvider() == p }) {
		return p
	}
	return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
}

// resolveLaunchDefaultProvider returns the account launch default provider for the caller
// (opened_by_agents in agent tabs or agent-opened terminals, new_tabs otherwise) if installed
// among providers. Reuses cachedStore when non-nil and skips GetAccountStore when providers is empty.
// Any GetAccountStore RPC failure degrades gracefully to UNSPECIFIED without blocking launch.
func resolveLaunchDefaultProvider(
	ctx context.Context,
	list providerListerFn,
	agentTab bool,
	providers []*leapmuxv1.AvailableAgentProvider,
	cachedStore *leapmuxv1.GetAccountStoreResponse,
) leapmuxv1.AgentProvider {
	if len(providers) == 0 {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	}
	store := cachedStore
	if store == nil {
		var resp leapmuxv1.GetAccountStoreResponse
		if err := list(ctx, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: false}, &resp); err != nil {
			return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
		}
		store = &resp
	}
	return launchDefaultProviderFromStore(store, agentTab, providers)
}

type launchProviderRequest struct {
	provider        leapmuxv1.AgentProvider
	providerFlagSet bool
	rolePicks       bool
	resume          bool
	extraDirs       bool
	agentTab        bool
	cachedStore     *leapmuxv1.GetAccountStoreResponse
}

// resolveAgentLaunchProvider resolves the final AgentProvider for a CLI launch, combining
// explicit --provider, $LEAPMUX_CONTROL_AGENT_PROVIDER, account launch defaults, saved context
// provider, and Worker installed providers (including directory-capability validation when
// extraDirs is true). Passing --provider "" (providerFlagSet with provider == UNSPECIFIED) skips
// env/launch-default/context defaults and falls straight through to the Worker's sole provider.
func resolveAgentLaunchProvider(
	ctx context.Context,
	list providerListerFn,
	req launchProviderRequest,
) (leapmuxv1.AgentProvider, error) {
	provider := req.provider
	var (
		providers       []*leapmuxv1.AvailableAgentProvider
		providersLoaded bool
	)
	loadProviders := func() error {
		if providersLoaded {
			return nil
		}
		var err error
		providers, err = listAvailableProviders(ctx, list)
		if err != nil {
			return err
		}
		providersLoaded = true
		return nil
	}

	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !req.rolePicks && !req.providerFlagSet {
		env := strings.TrimSpace(os.Getenv(controlenv.AgentProviderVariable))
		if req.resume {
			if env != "" {
				var err error
				if provider, err = parseProviderFlag(env); err != nil {
					return 0, err
				}
			} else if ctxCfg, err := control.LoadContext(); err == nil && strings.TrimSpace(ctxCfg.Provider) != "" {
				if provider, err = parseProviderFlag(ctxCfg.Provider); err != nil {
					return 0, err
				}
			}
		} else {
			if !req.agentTab && env != "" {
				var err error
				if provider, err = parseProviderFlag(env); err != nil {
					return 0, err
				}
			} else {
				if err := loadProviders(); err != nil {
					return 0, err
				}
				if p := resolveLaunchDefaultProvider(ctx, list, req.agentTab, providers, req.cachedStore); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
					provider = p
				} else if req.agentTab && env != "" {
					var err error
					if provider, err = parseProviderFlag(env); err != nil {
						return 0, err
					}
				} else if ctxCfg, err := control.LoadContext(); err == nil && strings.TrimSpace(ctxCfg.Provider) != "" {
					if provider, err = parseProviderFlag(ctxCfg.Provider); err != nil {
						return 0, err
					}
				}
			}
		}
	}

	if (provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !req.rolePicks) ||
		(req.extraDirs && provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED) {
		if err := loadProviders(); err != nil {
			return 0, err
		}
		if req.extraDirs {
			return directoryProvider(providers, provider, req.resume, false)
		}
		return chooseDefaultProvider(providers)
	}
	return provider, nil
}

func directoryProvider(providers []*leapmuxv1.AvailableAgentProvider, provider leapmuxv1.AgentProvider, resume, fork bool) (leapmuxv1.AgentProvider, error) {
	if provider == 0 {
		var err error
		provider, err = chooseDefaultProvider(providers)
		if err != nil {
			return 0, err
		}
	}
	for _, p := range providers {
		if p.GetProvider() != provider {
			continue
		}
		allowed := p.GetSupportsAdditionalDirs()
		if resume {
			allowed = p.GetSupportsAdditionalDirsOnResume()
		}
		if fork {
			allowed = p.GetSupportsAdditionalDirsOnFork()
		}
		if allowed {
			return provider, nil
		}
		return 0, cli.Usagef("%s does not support additional directories for this launch", agentlabels.DisplayName(provider))
	}
	return 0, cli.Usagef("%s is unavailable on this Worker", agentlabels.DisplayName(provider))
}
