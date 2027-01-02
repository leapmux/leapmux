---
title: "Agent Skills"
description: "Teach your coding agents to use LeapMux: split a task over several agents, ask for a second opinion, hand work over, and publish artifacts. Install and update."
type: docs
weight: 7
---

With the Agent Skills, one agent can do in LeapMux what you do by hand: start other agents, wait for them, answer their questions, and combine their work. A skill is a text file with instructions that a coding agent reads when it needs them. LeapMux contains eight of them.

## What you can ask for

{{< tip-of-the-day >}}
Hand your task to an agent of another company with `/leapmux-handoff`. The new agent gets the goal, the decisions, and the open points.
{{< /tip-of-the-day >}}

[Install the skills](#install-the-skills) first. Then send a message such as these to an agent in LeapMux:

| I want to | Say this | What happens |
| --- | --- | --- |
| Finish a large task faster | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | Each agent gets its own worktree and opens as a child tab. Your agent reviews and tests the combined result. |
| Get a second opinion | `/leapmux-review --role Reviewer Review the change on this branch against main` | One or more agents read the change from a [role](/docs/workspace/shared-memory/#give-an-agent-a-role) or from contrasting model vendors (pass `--role <role>`, `--reviewers 2`, or `--provider`). Your agent merges and checks each reported problem. |
| Decide a difficult question | `/leapmux-council --role Architect Why does this test fail only on Linux?` | Two or more agents (the providers you state, every ready agent of a role up to `--members <n>`, or contrasting candidates) look at the question at the same time. Your agent compares their answers with the code. |
| Continue with another agent | `/leapmux-handoff --provider codex Finish the tests` | A new agent opens with a summary of the work, and your agent stops. |
| Keep a plan, a report, or a mockup | `/leapmux-artifacts Write a migration plan` | The result opens as an [artifact](/docs/workspace/artifacts/) with versions. |
| Run work on a schedule or when a check fails | `/leapmux-automations Fix CI when main breaks` | Your agent writes a YAML Automation, tests its check command, and saves it on the Worker. |
| Learn or repair something in LeapMux | `/leapmux-help Why is my machine offline?` | Your agent reads these docs and makes checks that change nothing. |

When agents work together, each can show its activity in the [status beside its tab title](/docs/cli/inside-a-tab/#tell-the-user-what-happens). The built-in skills clear these temporary updates at the end of each turn. A count on the coordinating agent's tab covers only the current phase. For example, `2/3 reviews` means that two reviewers have submitted reports. The coordinating agent still needs to check the findings.

The eighth skill, `leapmux`, explains the `leapmux` command. The others use it, and an agent also reads it when you ask for something else, such as "Open a terminal and start the dev server".

- If your agent does not know a message that starts with `/`, use normal words: "Use the leapmux-delegate skill to split this task."
- The agents that a skill starts follow your [launch defaults](/docs/agents/permissions/#launch-defaults) for **Agents that an agent opens** (**Smart** permissions by default), unless a chosen role or explicit flag sets them.
- When you state neither `--provider` nor `--role`, `/leapmux-review` and `/leapmux-council` check the **When to use it** text of your roles before falling back to contrasting candidates.
- The skills use the `leapmux` command. They do not work in the `.AppImage` of LeapMux Desktop, which does not contain it.

[Run Agents in Parallel](/docs/guides/parallel-agents/) and [Get a Second Opinion](/docs/guides/second-opinion-review/) show complete examples.

## Show milestones in your own skills

Give your agent the milestones for the task. The [tab status guide](/skills/leapmux/references/tab-status.md) explains how to report them, including when a skill calls another skill or waits for approval. The CLI includes the guide even if you have never installed the skills.

You can put this rule in your agent instructions, such as `AGENTS.md`.

> When a runbook or assignment gives tab milestones and `LEAPMUX_CONTROL_SOCK` is set and nonempty, run `leapmux guide tab-status` and follow the milestone rules. Only the agent running the assignment in its own tab reports progress.

Then give the agent milestones in a skill or a task description. This example covers a release.

> Report as `release`. Show `Preparing` at 0%, `Verifying` from 20% to 80% by completed check, and `Publishing` at 80%. Show `Released` at 100% only after publication succeeds.

The agent runs the status commands. The final result stays visible on the tab until someone replaces or clears the entry, the tab closes, or its Worker stops.

## Install the skills

Turn on the switch **Coding agents** in **Preferences → Developer Tools** for each machine that runs agents. [Set Up Developer Tools](/docs/cli/developer-tools/) shows the steps, and how to repair or remove the skills. Then start a new agent, because an agent that runs already does not always read new skills.

{{< screenshot src="preferences-agent-skills" alt="The page Developer Tools in Preferences, with the switches Terminal and Coding agents for one machine" caption="The switch Coding agents installs all skills on this machine." >}}

### Install only some of them

`leapmux skill install` gives you more control:

```sh
# Two skills, for all your projects
leapmux skill install leapmux-review leapmux

# All skills, for the repository in the current folder only
leapmux skill install --all --scope project

# All skills on another machine, with updates
leapmux skill install --all --worker name:build-box --auto-sync
```

LeapMux updates the copies in your home folder at its start when the switch **Coding agents** is on for the machine, or when you installed them with `--worker` and `--auto-sync`. In all other cases, and always for a repository, run the command again after you update LeapMux. `leapmux skill status` shows which copies are old.

### Where the skills go

| `--target` | Folder | Used without `--target` |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | Always |
| `claude` | `~/.claude/skills`, or `skills` in `CLAUDE_CONFIG_DIR` | If `~/.claude` exists |
| `codex` | `~/.codex/skills` | If the folder exists |
| `antigravity` | `~/.gemini/config/skills` | If the folder exists |
| `hermes` | `~/.hermes/skills`, or `skills` in `HERMES_HOME` | If the folder exists |
| `dir:<path>` | A folder that you choose, on your own computer | Never |

With `--scope project`, the folders are in the repository, such as `.agents/skills` and `.claude/skills`. Commit them to share the skills with your team.

### Install without LeapMux

`npx skills add leapmux/leapmux` installs the skills from the GitHub repository. They are the newest version there and can describe features that your LeapMux does not have.

## Change a skill

You can edit the installed files. LeapMux does not replace a file that you changed, so it also does not update it.

- To compare your copy with the original, run `leapmux skill diff leapmux-review`. In the app, open the row of the machine in **Developer Tools**, and choose **View Diff**.
- To go back to the original, choose **Reset to Bundled** in the app, or run `leapmux skill install leapmux-review --force`. The app saves a backup of your copy first.
- To remove a skill, run `leapmux skill uninstall leapmux-review`. Add `--dry-run` to see first what the command removes.

## Read a skill

`leapmux skill show leapmux-review` prints a skill in a shell. `leapmux guide` prints the `leapmux` skill, or one section of it. You can also read every skill here:

| Skill | More pages of the skill |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [Choosing agents](/skills/leapmux/references/choose-agents.md), [Tab status](/skills/leapmux/references/tab-status.md), [Supervising agents](/skills/leapmux/references/supervise-agents.md), [Worktrees](/skills/leapmux/references/worktree-coordination.md), [checks of combined work](/skills/leapmux/references/integration-verification.md), [remote commands](/skills/leapmux/references/remote-execution.md), [browser commands](/skills/leapmux/references/browser.md), [shared memory](/skills/leapmux/references/memory.md), [command details](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [Formats and limits](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [Check commands and complete files](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [Schemas for a review](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [Cross-examination](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## Give an agent these docs

{{< tip-of-the-day >}}
Does an agent need to know something about LeapMux? Give it the address `https://leapmux.dev/llms.txt`. It lists all pages of the documentation as Markdown.
{{< /tip-of-the-day >}}

An agent without the skills can read the documentation as Markdown. [llms.txt](/llms.txt) lists every page and every skill.

## Related

- [Use the Command Line](/docs/cli/cli-guide/): the command that the skills use.
- [Commands Inside a Tab](/docs/cli/inside-a-tab/): what an agent in a tab can and cannot do.
- [Commands for skills](/docs/reference/commands/devtools/): every flag of `leapmux skill`.
