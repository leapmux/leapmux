---
title: "Permissions and Approvals"
description: "Learn what a new agent does without asking you, make it ask more or less often, and answer its approval prompts, its questions, and its plans."
type: docs
weight: 5
---

An agent asks you before it does something that its permission mode does not allow. This page explains what a new agent does without a question, how to change that, and how to answer the agent.

{{< callout type="warning" >}}
A worktree separates files. It is not a sandbox. An agent runs with your operating system account. When it does not ask, and has no sandbox of its own, it can read, change, and send everything that you can.
{{< /callout >}}

## Launch defaults

Open **Preferences → Agents** to choose the default agent, model, effort, and permissions for new agents across your machines under **Launch defaults**:

| Row | Default | Applies to |
| --- | --- | --- |
| **New agent tabs** | **Smart** permissions | Agents that you open in the launcher or with `leapmux agent open` |
| **Agents that an agent opens** | **Smart** permissions | Child agents and reviewers that another agent opens |
| **New automations** | **Smart** permissions | The starting selection in the **New Automation** form. Existing Automations keep their own settings. |

When two or more Workers are online, **Models from** lets you inspect another Worker's installed agents and models without leaving Preferences. Each row lets you choose an optional agent and model (leave on **Not set** to keep your most recently used agent), an optional effort once an agent is chosen, and permissions (**Agent’s Default**, **Smart**, or **Bypass**).

When LeapMux opens a new agent, it resolves each setting in this order:

1. An explicit choice that you make in the launcher, in the Automation form, or on the command line (`--provider`, `--model`, `--effort`, or `--permissions`).
2. The settings of the selected agent in the [role](/docs/workspace/shared-memory/#give-an-agent-a-role), if that agent sets them.
3. The matching row of **Launch defaults**. If the default agent is not installed on the target Worker, LeapMux uses another available agent and keeps the row's permissions. If a saved model or effort is absent on that Worker, LeapMux skips it cleanly.
4. The agent's own default model, effort, and mode, including when **Smart** is chosen for an agent that has no **Smart** mode.

LeapMux never selects **Bypass permissions** by itself. It starts an agent with **Bypass permissions** only when you select **Bypass** in **Launch defaults**, in a role (including one in `.leapmux/conf/roles.yaml`; see [Trust Model](/docs/security/trust-model/#content-that-you-did-not-write)), in the launcher, or in a command. An agent can change **Launch defaults** with `leapmux agent defaults`. The change applies right away and posts a **Changed Launch Defaults** card in [Tabs That Need You](/docs/workspace/attention/) where you can inspect the diff, restore any earlier version for {{< duration account-store-retention >}}, or dismiss the card. Cards that select **Bypass** or an agent that works without asking show an amber warning in the sidebar and in **Review…**.

## What a new agent can do

With **Smart** selected (the default), each agent that offers a **Smart** mode starts in that mode. With **Agent’s Default**, or when an agent has no **Smart** mode, it starts in its own default mode. Two agents still work without asking: Pi always, and OpenCode until you set **Permissions** to **Ask Before Changes** or write rules that ask.

{{< agent-start-modes >}}

If your installation of Claude Code, Antigravity CLI, or GitHub Copilot refuses **Smart** mode, the agent falls back to its own default mode, which asks you more often. A [resumed session](/docs/agents/restart-and-fork/#resume-an-old-session) can also start in another mode.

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
- Plan mode is not available for Muse Code. In Antigravity CLI, it does not block file changes.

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
- To refuse the action, click **Deny**. Most agents continue without it. GitHub Copilot, Grok Build, and OpenCode end their turn instead.
- To refuse it and say why, type the reason into the composer or attach a file, and click **Send Feedback**. The agent reads the reason and continues.
- To stop the turn instead, click the square **Interrupt** button in the corner of the prompt.

While the [shared memory](/docs/workspace/shared-memory/) is on, LeapMux itself allows the commands with which an agent reads the memory and changes its entries, such as `leapmux memory create`. For a [memory-tidying Automation](/docs/workspace/shared-memory/#tidy-up-regularly) or when you run them yourself, LeapMux also allows `leapmux memory check` and `leapmux memory tidy-next`. You see no prompt for them, as long as the command stands alone, without a pipe, a variable, the flag `--file`, or a second command. Commands that change roles, instructions, memory settings, or launch defaults are not auto-approved, so an agent in **Smart** mode still asks for shell permission first. For an agent on a Windows machine, you still see each prompt.

Beside these buttons, many prompts show a minus sign, **Smart**, and **Bypass**. **Smart** and **Bypass** change the mode of the session together with your approval. The minus sign (**Unchanged**) keeps the mode.

If an agent offers no way to refuse an action, LeapMux shows **Cancel**. It refuses the action and ends the turn.

LeapMux [saves each file](/docs/agents/chat/#how-an-agent-reads-a-pdf) of a refusal or an answer on the machine of the agent, and gives the agent the path.

### Answer from the sidebar

{{< tip-of-the-day >}}
Answer an approval prompt of another workspace in the list below Workspaces. The chat that you read stays where it is.
{{< /tip-of-the-day >}}

The [list below **Workspaces**](/docs/workspace/attention/) shows the prompts of all your agents, each with its command or its file. Below a command or a file, the list also shows the other arguments of the request, such as a timeout, and the folder of the request when this is not the folder of the agent. Hermes sends the reason of its request. When the reason says something about the command, the list shows it as a sentence below the command. Otherwise, only the dialog of **Review…** shows it. You do not need to open the tab.

- **Allow** allows this one action, and never gives one of the lasting permissions that the chat offers. Some approvals still hold longer than their request. For example, an agent remembers a folder that you trust, and Codex keeps an extra permission until the end of its turn. The text above the button then says so, for example "Allow holds for this turn."
- The arrow beside **Allow** opens a menu with **Allow and Use Smart Permissions** and **Allow and Use Bypass Permissions**. Both allow the action, and then change the mode of the session. The menu shows only the modes that the agent has and does not use yet.
- **Review…** stands in the place of **Allow** when you must see more before you decide. It opens a dialog with everything, and with **Deny** and **Allow** below it. This happens in three cases:
  - The list cannot show the whole text. With this button, you never allow a command of which you saw only a part. In a wider sidebar, longer commands fit.
  - The agent wants to change a file. The list shows only the path and the number of changed lines, and the dialog shows the change itself.
  - LeapMux does not know every argument of the request. The dialog then says so, and **Open Chat** leads to the chat.
- **Deny** refuses the action. When the refusal also ends the turn, the button is **Deny & Stop**. If you want the agent to continue, click the item, and refuse with a reason in the chat.

The list and the dialog show each invisible character as a sign, such as `\u{200b}`. In a command, a path, an argument, and the text of a file with code, this also holds for a space that a shell does not take for a space, such as a no-break space (`\u{a0}`).

The dialog shows a change as the agent sent it. The file on the disk can be different by now. Some tools send only the path of the file. The dialog then says that LeapMux cannot show the change. In the chat, you see what the agent did before.

A button is off when the prompt offers no such answer, or when you must read the whole prompt to choose. Click the item then, and answer in the chat.
## Answer a question

{{< screenshot src="question-prompt-banner" alt="An agent question with three options, a field with the text Type a custom answer, and the buttons Stop, Use Recommended, and Submit" caption="Select an option, or type your own answer." >}}

Select an option, type an answer into the composer, or attach a file, and click **Submit**. If a question takes one option only, your text or your file replaces the option. If it takes several options, the agent gets your text and your files together with them.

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
     - Codex, GitHub Copilot, and Oh My Pi keep the permissions that they have now, also when these are **Bypass permissions**.
     - Antigravity CLI uses **Default**, which asks before file changes and commands.
     - Devin uses **Code**, which changes files in the folder and asks before commands or changes outside it.
     - ZCode uses **Build**, which changes files and runs commands and asks before risky actions.
     - Qoder CLI uses **Accept Edits**, which changes files without a question.
   - Grok Build, DeepSeek Harness, and Pi show no such choice. They continue with the permissions that they have now.
3. To start the work with an empty context that holds only the plan, turn on **Clear Context**. The number beside it shows how full the context is now.
4. Click **Approve**. To change the plan, type what is wrong into the composer or attach a file, and click **Send Feedback**. **Reject** refuses the plan without a reason. In both cases, the agent stays in Plan mode.

OpenCode, Command Code, and Hermes write a plan and do not ask for approval. In OpenCode and Command Code, change the mode yourself to start the work.

## Give an agent a password or a key

Some agents can ask for a secret, such as the `sudo` password that Hermes needs for a command. The field hides the value until you click **Show Value**.

- Your browser keeps the value only until you send it or reload the page.
- LeapMux sends the value to the agent once and does not store it. The chat shows **Secret sent**.
- LeapMux does not control what the agent does with the value.

Never send a password as a normal message. The chat keeps every message.

## Use the command line

Start an agent with a preset, or change the preset of an agent that runs:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` fails when the agent does not have the preset, and `--permissions default` uses the agent's own default mode. Without `--provider`, `--model`, `--effort`, or `--permissions`, `leapmux agent open` uses your launch defaults (`leapmux agent defaults`). `leapmux agent providers` lists the presets of each agent.

Answer an agent from a terminal or from a script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` prints each request completely, also a long command and the change of a file.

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
