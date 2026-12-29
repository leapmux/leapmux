---
title: "Start an Agent"
description: "Start a coding agent in LeapMux: choose its folder, Git worktree, model, and permissions, and send the first message. You can also start several at once."
type: docs
weight: 1
---

Start a coding agent in a folder of your choice, with or without a first message.

## Before you begin

You need:

- The command-line program of the agent on the machine that runs it. Start the program once in a terminal and sign in. LeapMux uses that sign-in. The [agent pages](/agents/) show the setup of each agent.
- A folder for the agent, such as a Git repository. For a task without a project, use a [scratch folder](#work-without-a-project).

## Start one agent

{{< tip-of-the-day >}}
Press [[cmd:app.newAgent]] to open the launcher. It starts with the machine and the folder of the current tab.
{{< /tip-of-the-day >}}

{{< screenshot src="new-agent-dialog" alt="The launcher with the modes Agent, Terminal, and Browser, a row of buttons for the machine, the folder, the Git mode, and the options, a message box with a first task, and a footer with the agent, the effort, the permission mode, Keep Draft, and Send" caption="The launcher: where the agent runs is above the message box, and how it runs is below." >}}

1. Click **New Agent** in the tab bar. A narrow tile and a phone show one **+** button instead. In LeapMux Desktop, you can also press `⌘N` / `Ctrl+N`. The launcher opens. An empty tile that has the focus already shows it.
2. Look at the row of buttons above the message box. The first button shows the name of the machine that runs the agent. For your own computer, this is its host name. Click the button to choose another machine.
3. The second button shows [the folder of the current tab](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). To change it, click the button, and select a folder. Click one under **Pinned** or **Recent**, or find it in the tree and click **Use Folder**.
4. For a Git repository, the next button shows the branch and the Git mode, such as `main · Use Current State`. Click it, and choose where the agent works:
   - **Use Current State** works in the folder that you selected.
   - **Create New Worktree** makes a separate copy of the repository on a new branch. Use it when two agents work on one repository. [Worktrees and Branches](/docs/workspace/worktrees-and-branches/) explains all Git modes.
5. Below the message box, click the control that shows an agent and a model, such as `Claude Code · Sonnet`. Select the agent and its model.
6. Type the task, and click **Send**. To add files, click the paperclip button, or paste them into the box. To start the agent without a task, leave the box empty and click **Open Without Sending**.

The launcher becomes a chat. You see your message, and the agent starts to work.

If the list in step 5 does not hold your agent, install its program on that machine and click the refresh button beside the search field of the list. [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/) explains what else can hide an agent.

{{< screenshot src="launcher-model-picker" alt="The open list below the message box of the launcher. It has the field Search agent or model with a refresh button beside it, and one row for each agent. The row of Claude Code is open and shows five models, and a check mark shows that Sonnet is selected." caption="The button beside the search field looks for the agents on the machine again, and asks each agent which models it offers now." >}}

In step 3, the eye above the folder tree shows hidden files, and the house opens your home folder. On Windows, a menu beside the path selects the drive.

To start an agent at once with its default settings, open the arrow menu beside **New Agent** (**More Options**), and click the icon of the agent. It starts in the folder of the current tab too.

## Choose the model, the effort, and the permissions

The controls below the message box set how the agent runs. They depend on the agent and on the model:

- **Agent and model:** search in the list, or select a recent model at its top. If you set a default agent and model in [launch defaults](/docs/agents/permissions/#launch-defaults), a fresh launcher selects them automatically when installed on the target Worker.
- **Effort:** how much the model thinks before it answers. A new agent uses your launch default effort when set, or its own configuration otherwise. See [effort](/docs/agents/chat/#effort).
- **Mode:** how the agent works, for example a plan mode. For most agents, the mode also decides what the agent does without a question. A new agent starts with your [launch defaults](/docs/agents/permissions/#launch-defaults) permissions.
- **More Agent Options** (the **…** button): **Smart permissions**, **Bypass permissions**, and the other settings of the agent. In a narrow tile, and for some agents, the mode is here too.

The button **No Role**, above the message box, gives the agent a [role](/docs/workspace/shared-memory/#give-an-agent-a-role), such as "Reviewer", from your account or from `.leapmux/conf/roles.yaml` in the repository. The button appears when at least one role exists, or while the shared memory is on. A role has instructions for the agent and picks the first listed agent that works on the machine; click an entry under **Agents of** `<role>` in the role menu to choose another agent of the role.

You can change all of these later, except the agent itself. The role is in the menu of the tab, and the other settings are in the chat.

## Start several agents from one draft

{{< tip-of-the-day >}}
Turn on Keep Draft in the launcher to start several agents in the background, one after another, from the same folder and settings.
{{< /tip-of-the-day >}}

**Keep Draft** needs a workspace. The launcher that creates a workspace, with the heading **Start Working**, does not show it. The launcher of a [fork](/docs/agents/restart-and-fork/#fork-a-conversation) does not show it either.

1. Select **Keep Draft** before you send.
2. Type the first task, and click **Send**. The agent starts in a tab in the background. The launcher stays open with an empty message box, and it keeps the folder, the agent, and the settings.
3. Type the next task, and send it.

With **Create New Worktree**, the launcher suggests a new branch name for each agent, so each one gets its own worktree. To keep the draft for one launch only, press `⌥⌘Enter` / `Ctrl+Alt+Enter`.

## Give the agent more folders

{{< tip-of-the-day >}}
Click the + beside the folder in the launcher to let an agent work in a second repository too.
{{< /tip-of-the-day >}}

An agent can work in more than one folder, for example in an API and in its client.

1. Click the **+** beside the folder (**Add Folder**), select a second folder, and click **Use Folder**.
2. Check the full path in the new row. **Remove** takes the folder out again.

{{< screenshot src="agent-directories" alt="The launcher with the folder payments-api, and a second folder telemetry-store in a row below with the buttons Make Primary and Remove" caption="The folder in the first row is the primary folder. The rows below show the other folders." >}}

The folder in the first row is the primary folder. The agent starts in it, and the Git mode applies to it. **Make Primary** exchanges the two folders. You can add up to 32 folders.

The permissions of the agent still apply, so it can ask before it reads or changes a file in an added folder.

Hermes, Pi, and Grok Build work in one folder only. When you select Hermes or Pi after you added a folder, click **Use Primary Only**. Grok Build fails to start with more than one folder.

## Work without a project

{{< tip-of-the-day >}}
Click Scratch in the launcher to give an agent or a terminal a new folder for a quick experiment.
{{< /tip-of-the-day >}}

A scratch folder is a new folder that LeapMux creates for one agent or one terminal. Click **Scratch** beside the folder in the launcher. This clears the folders that you selected. If you had added folders or changed the Git mode, a message offers **Undo**. To use a folder of your own again, click **Scratch** a second time.

The files stay on that machine after you close the tab. To find them again, click **View Folders** in the message that appears when you close the tab, or choose **Previous Scratch Folders** in the folder list. The list shows the age of each folder.

For tabs that you open yourself, LeapMux deletes a scratch folder only when you ask for it. Click **Delete** beside the folder in **Previous Scratch Folders**, or select the checkbox when you [delete the workspace](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it). Both delete every file in the folder, and you cannot undo it. For a scratch folder created by an [Automation run](/docs/automations/runs/#cleanup-of-old-runs), automatic cleanup deletes the folder with the run unless you took over or pinned the tab.

The new folder contains a `.leapmux` folder. LeapMux uses it to recognize the scratch folder when you reopen it. If a tool needs an empty folder, create a subfolder for it.

**Keep `.leapmux` if you want to reopen the scratch folder.** Deleting it also removes any plans and uploads stored there. To clear temporary files, delete only `.leapmux/tmp`.

A scratch folder has no Git mode, and you cannot resume or fork a conversation into it.

## Set the title, or open the agent under another tab

Click **Options** in the row above the message box for the settings that most launches do not need:

- **Placement:** **Top-level**, or **Child tab** to open the agent under another tab.
- **Title:** the name of the tab. LeapMux suggests one.
- **Resume an existing session:** continue an earlier conversation. See [Resume an old session](/docs/agents/restart-and-fork/#resume-an-old-session).
- **Start without the memory of the workspace:** the agent gets neither the instructions nor the entries of this workspace. Use it for an independent opinion. The agent still gets those of the repository, of its role, and of the level **You**, and it can read the others with a command. The checkbox appears while the [shared memory](/docs/workspace/shared-memory/) is on, but not in the launcher of a new workspace.

Muse Code adds **Folder trust** here, which decides whether it loads the configuration of the project.

## Start an agent from the command line

To see which agents a machine offers together with their models, vendors, and option defaults, run:

```sh
leapmux agent providers --options
```

Pass a provider name (such as `leapmux agent providers claude --options`) to inspect one agent, or add `--refresh` to probe the agent live.

This command creates a worktree of the repository `~/src/shop` for the branch `fix-login`, starts Claude Code in it, and sends the first message:

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

Add `--role <role>` to give the agent a role, and `--role-agent <number>` to pick a specific agent from its list. `leapmux agent open --role <role>` prints a note on stderr with the program, model, effort, permissions, options, and machine that started. The result shows the ID of the agent. Other commands, such as `leapmux agent send`, take this ID. See [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open) for all flags.

## Related

- [Chat with an Agent](/docs/agents/chat/): what you can do when the agent runs.
- [Permissions and Approvals](/docs/agents/permissions/): what the agent does without a question.
- [Run Agents in Parallel](/docs/guides/parallel-agents/): split one task over several agents.
- [Open a Tab](/docs/workspace/open-a-tab/): drafts, child tabs, and a launch that did not finish.
