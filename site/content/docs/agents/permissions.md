---
title: "Permissions and Approvals"
description: "Learn what a new agent does without asking you, make it ask more or less often, and answer its approval prompts, its questions, and its plans."
type: docs
weight: 4
---

An agent asks you before it does something that its permission mode does not allow. This page explains what a new agent does without a question, how to change that, and how to answer the agent.

{{< callout type="warning" >}}
A worktree separates files. It is not a sandbox. An agent runs with your operating system account. When it does not ask, and has no sandbox of its own, it can read, change, and send everything that you can.
{{< /callout >}}

## What a new agent can do

A new agent starts in one of these modes, unless you choose another one. LeapMux never selects **Bypass permissions** by itself. Two agents still work without asking: Pi always, and OpenCode until you set **Permissions** to **Ask Before Changes** or write rules that ask.

{{< agent-start-modes >}}

If your installation of Claude Code or GitHub Copilot refuses the mode in this table, the agent starts with **Default** or **Manual**, which ask you more often. A [resumed session](/docs/agents/restart-and-fork/#resume-an-old-session) can also start in another mode.

## Choose how much the agent asks

{{< tip-of-the-day >}}
Press `Shift+Tab` in the composer to turn Plan mode on, and again to turn it off.
{{< /tip-of-the-day >}}

Each agent has its own names for its modes. LeapMux adds two shortcuts with the same name for every agent that has such a mode: **Smart permissions** and **Bypass permissions**.

| Choice | What runs without a question | Use it when |
| --- | --- | --- |
| A mode that asks, such as **Default** or **Manual** | What the rules of the agent allow | You want to see each risky action. |
| **Smart permissions** | What a safety check of the agent finds safe | You want fewer prompts. |
| **Bypass permissions** | Everything | The agent works in a container or on a machine that you can lose. |
| Plan mode | Reading files, and writing a plan | You want to see the plan before the agent changes files. |

- Not every agent has **Smart permissions**. The [feature matrix](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut) shows which ones do. The check is a part of the agent. It often uses a model, which can make a mistake and can use tokens.
- **Bypass permissions** is available for every agent except Pi. Some agents still apply their own deny rules.
- Plan mode is not available for Muse Code and Oh My Pi. In Antigravity CLI, it does not block file changes.

{{< callout type="warning" >}}
**Bypass permissions** stays on until you leave it. The agent can then delete files and run any command without a question.
{{< /callout >}}

### Change the mode

- **Before the start:** select the mode below the message box of the launcher. If you see no mode there, open **More Agent Options** (**…**). This menu also holds **Smart permissions** and **Bypass permissions**.
- **During a session:** select the mode in the status bar below the composer, or open the **+** menu.
- **Plan mode:** select it like the other modes, or press `Shift+Tab` in the composer. The key does not work for Qoder CLI, Hermes, and Pi. For Hermes, type `/plan` and the task. Pi needs an [extension](/agents/pi/) for its `/plan` command.

For some agents, the mode states only how the agent works, and a second setting decides when it asks. The [table of the start modes](#what-a-new-agent-can-do) shows this setting after the mode, such as **Approvals** for Grok Build. You find it under **…** in the launcher, and in the **+** menu during a session. The status bar shows only the mode, so it does not tell you when **Bypass permissions** is on for such an agent.

To leave **Bypass permissions**, change the setting that decides when the agent asks. For most agents, this is the mode. For an agent with a second setting, a change of the mode alone is not enough: change the second setting. In Codex, change **Approval Policy** and also **Permissions**.

## Answer an approval prompt

{{< tip-of-the-day >}}
Type a reason into the composer before you deny an approval prompt, and the agent reads why.
{{< /tip-of-the-day >}}

The prompt **Permission required** appears above the composer, with the command or the change that the agent wants to make. The agent waits for you.

- To allow the action, click **Allow**. If the prompt offers **Once**, **Session**, or a longer time, select first how long your approval holds. The agent can save a longer approval as a rule in its own configuration.
- To refuse the action, click **Deny**. The agent continues without it.
- To refuse it and say why, type the reason into the composer, and click **Send Feedback**.
- To stop the turn instead, click the square **Interrupt** button in the corner of the prompt.

While the [shared memory](/docs/workspace/shared-memory/) is on, LeapMux itself allows the commands with which an agent reads the memory and changes its entries, such as `leapmux memory create`. You see no prompt for them, as long as the command stands alone, without a pipe, a variable, the flag `--file`, or a second command. For an agent on a Windows machine, you still see each prompt. The rules of the memory still decide which changes need you.

Beside these buttons, many prompts show a minus sign, **Smart**, and **Bypass**. **Smart** and **Bypass** change the mode of the session together with your approval. The minus sign (**Unchanged**) keeps the mode.

If an agent offers no way to refuse an action, LeapMux shows **Cancel**. It refuses the action and ends the turn.

### Answer from the sidebar

{{< tip-of-the-day >}}
Answer an approval prompt of another workspace in the list below Workspaces. The chat that you read stays where it is.
{{< /tip-of-the-day >}}

The [list below **Workspaces**](/docs/workspace/attention/) shows the prompts of all your agents, each with its command or its file. You do not need to open the tab.

- **Allow** allows this one action. It never gives an approval that holds longer.
- The arrow beside **Allow** opens a menu with **Allow and Use Smart Permissions** and **Allow and Use Bypass Permissions**. Both allow the action, and then change the mode of the session. The menu shows only the modes that the agent has and does not use yet.
- **Deny** refuses the action. When the refusal also ends the turn, the button is **Cancel**.

A button is off when the prompt offers no such answer, or when you must read the whole prompt to choose. Click the item then, and answer in the chat.

## Answer a question

{{< screenshot src="question-prompt-banner" alt="An agent question with three options, a field with the text Type a custom answer, and the buttons Stop, Use Recommended, and Submit" caption="Select an option, or type your own answer." >}}

Select an option or type an answer into the composer, and click **Submit**. If a question takes one option only, your text replaces the option. If it takes several options, the agent gets your text together with them.

- **Use Recommended** answers each open question with "Go with the recommended option." If a question accepts no text, the button selects the options that the agent marked as recommended. If the agent marked none, the button is off.
- **Stop** refuses to answer.

Some questions do not stop the agent. A line above the composer then says that the agent asked a question. Click **Answer** when you are ready. **Skip** closes the question without an answer.

## Approve a plan

In Plan mode, the agent writes a plan and asks for your approval with **Plan ready for review**.

1. Read the plan in the chat.
2. Select the permissions beside the buttons. They apply to the work after your approval:
   - **Smart** is already selected when the agent offers it. The session then continues with **Smart permissions**.
   - **Bypass** runs everything without a question.
   - The minus sign (**Unchanged**) selects the mode that the agent uses after a plan:
     - Claude Code returns to the mode from before the plan, also when this is **Bypass permissions**. If it started in Plan mode, it returns to **Default**, which asks you.
     - Codex and GitHub Copilot keep the permissions that they have now, also when these are **Bypass permissions**.
     - Qoder CLI uses **Accept Edits**, which changes files without a question.
   - Grok Build, DeepSeek Harness, and Pi show no such choice. They continue with the permissions that they have now.
3. To start the work with an empty context that holds only the plan, turn on **Clear Context**. The number beside it shows how full the context is now.
4. Click **Approve**. To change the plan, type what is wrong into the composer, and click **Send Feedback**. **Reject** refuses the plan without a reason. In both cases, the agent stays in Plan mode.

OpenCode, Command Code, and Hermes write a plan and do not ask for approval. In OpenCode and Command Code, change the mode yourself to start the work.

## Give an agent a password or a key

Some agents can ask for a secret, such as the `sudo` password that Hermes needs for a command. The field hides the value until you click **Show Value**.

- Your browser keeps the value only until you send it or reload the page.
- LeapMux sends the value to the agent once and does not store it. The chat shows **Secret sent**.
- LeapMux does not control what the agent does with the value.

Never send a password as a normal message. The chat keeps every message.

OpenCode stores the secrets that you give it. To see and remove them, open the **+** menu, and choose **Stored Secrets…**.

## Use the command line

Start an agent with a preset, or change the preset of an agent that runs:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` fails when the agent does not have the preset. `--prefer-permissions smart` of `leapmux agent open` starts the agent in its normal mode in that case. `leapmux agent providers` lists the presets of each agent.

Answer an agent from a terminal or from a script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

To allow an action and change the mode of the session afterwards, add the preset:

```sh
leapmux agent approve <agent> --permissions smart
```

An agent cannot approve its own requests or change its own permissions. A terminal or an agent that it opened cannot do this for it either. But an agent can do both for another agent that did not open it. It can also open an agent with wider permissions than its own, and [Trust Model](/docs/security/trust-model/#what-an-agent-can-reach) explains how you refuse that. For questions and for secrets, use [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer). It asks for a secret at a prompt that hides it, and it refuses a secret in the command.

## If something goes wrong

- **LeapMux does not send your approval with Clear Context:** it could not read the plan of the agent, and a new context would not contain the plan. Turn off **Clear Context**, and approve the plan again.
- **Smart permissions is missing:** your agent does not offer it, or your account or its administrator does not allow it.
- **The agent does not continue, and you see no prompt:** another agent or a subagent can wait for you. The sidebar lists the tabs that need you. See [Tabs That Need You](/docs/workspace/attention/).
- **macOS asks for access to a folder:** this question comes from macOS and not from the agent. [Install LeapMux](/docs/getting-started/installation/) explains how to answer it once.

## Related

- [Chat with an Agent](/docs/agents/chat/): stop an agent and change its other settings.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): give each agent its own copy of the files.
- [Feature matrix](/docs/reference/agent-feature-matrix/): approvals, questions, and plan mode for each agent.
