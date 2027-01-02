---
title: "Restart, Resume, and Fork"
description: "Restart an agent in its tab after an update or a new login, resume an old session in a new tab, fork a conversation, and fix an agent that does not start."
type: docs
weight: 6
---

This page shows how to load a new version of an agent, how to continue an old conversation, and how to try a second direction from the same conversation.

| You want to | Do this | Result |
| --- | --- | --- |
| Load a new version, a new login, or a changed MCP configuration | [Restart](#restart-an-agent) | The same tab and the same conversation |
| Continue a conversation that has no tab now | [Resume](#resume-an-old-session) | A new tab with the old conversation |
| Try another direction and keep the first one | [Fork](#fork-a-conversation) | A new tab with a copy of the conversation |
| Forget the conversation and start again | Send `/clear` | The same tab with an empty context |

LeapMux also resumes agents by itself. When it starts again after a stop, each agent tab shows its chat, and the agent continues its conversation with your next message — except for the agent of an ended [Automation run](/docs/automations/runs/), which LeapMux does not resume automatically. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) explains what stops an agent.

## Restart an agent

{{< tip-of-the-day >}}
After you update an agent or change its MCP servers, choose Restart Agent… in its tab menu to load the change in the same tab.
{{< /tip-of-the-day >}}

A restart ends the program of the agent and starts it again in the same tab. This stops the turn and the background work of the agent. The tab keeps its place, its folders, its settings, its chat, its draft, and its queue.

1. Right-click the tab, or open the **+** menu of the composer, and choose **Restart Agent…**. A dialog opens with **This tab** selected.
2. Click **Restart Tab**. If the agent is busy, the dialog says so, and the button is **Stop Work and Restart**. Click **Cancel** to let the agent finish first.

LeapMux asks the agent to resume its conversation. Some agents check this only when you send the next message.

A Hermes tab shows **Restart Hermes Gateway…** instead, because all Hermes tabs use one background service. See [Restart the Hermes Gateway](/docs/agents/hermes-gateway/).

Update an agent while it is idle, because an update can replace a program that a conversation uses. LeapMux turns off the automatic updates of some agents while they run, and the [page of the agent](/agents/) says so. The other agents can update themselves at any time.

### Restart several agents

In the dialog, choose **This Worker** for all tabs of the same agent on this machine, or **All Workers** for all your machines. A Worker is the program that runs your agents on a machine. Then:

1. Open **View Affected Tabs**, and clear the check box of each tab that you want to leave alone.
2. Click the button with the number of tabs, such as **Restart 3 Tabs**, or **Stop Work and Restart**.
3. When a message offers **View Results**, click it to see the result of each tab.

The dialog lists only agents of the same type. It leaves out archived workspaces and machines that are offline. It also leaves out a subagent, because a subagent runs inside the program of its main agent.

On the command line, list the agents that you want to restart:

```sh
leapmux agent restart <agent> <agent>
```

The command refuses a busy agent, unless you add `--allow-busy`. It restarts one agent after another, and it stops at the first failure. The error then states which agents restarted and which ones did not.

## Switch agents with failover

Open the agent tab’s menu and choose **Failover to Another Agent…**. Choose the replacement agent, add a handoff note if needed, and click **Fail Over**. A failed turn also offers **Failover…** above the composer.

LeapMux starts the replacement before it stops the previous agent. The replacement keeps the tile, worktree, role, and portable queued messages. Inputs tied to a native approval or question stay with the previous attempt. LeapMux reports those inputs as undelivered.

Open **Info** and click **Previous Attempt** to read the earlier transcript. Click **Open in Tab** to put the read-only transcript beside the replacement. Closing the transcript leaves the replacement running. A live lookup of the earlier agent ID leads to the replacement while LeapMux retains the link. A fork creates a separate tab with its own session.

{{< screenshot src="agent-failover" alt="The Failover to Another Agent dialog with the current tab, replacement choices, handoff note, and Fail Over button." >}}

To switch from the command line, run `leapmux agent failover <agent> --provider codex`.

## Resume an old session

{{< tip-of-the-day >}}
A conversation that you started in a normal terminal can continue in LeapMux: pick it under Resume an existing session.
{{< /tip-of-the-day >}}

A session is one conversation in the files of the agent. You can continue a session that you closed in LeapMux, and also one that you started in a terminal.

1. [Open the launcher](/docs/agents/start-an-agent/), and choose the machine, the folder, and the agent of the old session.
2. Click **Options** above the message box.
3. Under **Resume an existing session**, select the session. The list shows the title and the age of the last sessions in this folder.
4. Type a message and click **Send**, or click **Open Without Sending**.

If the session comes from a terminal, end the agent there before you resume it. Two programs on one session can damage it. The new chat can start without the old messages, but the agent remembers them.

The list holds at most the 50 newest sessions, and it leaves out a session that an open tab uses. For another session, choose **Enter a session ID…**. When LeapMux finds no session, it shows a field for the ID and no list. For an agent that keeps a session in a file, such as Pi, you can also enter the path of the file.

A resumed session does not always start in the mode of a new agent. Claude Code starts in **Default**, which asks you more often than **Auto Mode**. Check the mode below the composer.

## Fork a conversation

{{< tip-of-the-day >}}
Choose Fork Agent… in the tab menu to try a second solution without losing the first one.
{{< /tip-of-the-day >}}

A fork opens a second agent that knows the same conversation. After that, the two agents are independent.

1. Wait until the agent finishes its turn.
2. Right-click its tab, and choose **Fork Agent…**. The launcher opens with the settings of the agent.
3. Choose what to copy:
   - **Conversation history** copies the conversation and the settings. The fork runs on the same machine.
   - **Settings only** copies the agent, the model, the options, and the folder, and starts an empty conversation. You can choose this also while the agent is busy, and for another machine.
4. To give the fork its own files, click the button with the Git mode, and choose **Create New Worktree**.
5. Type the first message, and send it.

The fork keeps the context and the [role](/docs/workspace/shared-memory/#give-an-agent-a-role) of the agent, and it can use the prompt cache of its model service. It does not take over the folders that you added to the first agent. Add them again in the launcher.

Some agents can copy a conversation only into the same folder. The launcher says so when you choose another folder or a new worktree. To start there, choose **Settings only**.

From the command line:

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

The first command copies the conversation into a new worktree. `--fresh` copies the settings only. See [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork).

## If something goes wrong

### The agent does not start

The tab shows the name of the agent and "failed to start", with the error.

1. Read the error. It often says that the program is missing, or that the agent needs a login.
2. Correct the problem on the machine that runs the agent.
3. Click **Restart Agent…** below the error.

If the agent cannot resume its conversation, LeapMux keeps the chat and does not replace it with an empty session. Send `/clear` when you want to start a new session in the same tab. [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/) helps when you cannot find the cause.

If the tab shows **Review Instructions**, the agent needs an answer from you before it starts.

### The agent runs, but it does not read your messages

A failed start pauses the queue. Check the messages that wait, and click **Resume** above the composer. A pause that you set yourself also survives a restart. When the result of a restart says that the input of a subagent stays paused, open that tab and click **Resume** there. See [Pause and resume the queue](/docs/agents/input-queue/#pause-and-resume-the-queue).

### The restart did not reach every tab

| Result | What to do |
| --- | --- |
| **Skipped** | The tab changed after the check. Start the restart again. |
| **Refused** | LeapMux did not restart this tab, for example because it could not reach the machine. The text below the result gives the reason. |
| **Failed** | Open the tab, and read the error. |
| **Unconfirmed** | LeapMux does not know the result, for example because the connection ended. Check that tab first, because the restart can still happen. |
| **Not attempted** | LeapMux stopped after an unconfirmed result. Start the restart again for these tabs. |

In the dialog, **Retry Checks** looks again for tabs that LeapMux could not check. You can also restart the others without them.

## Related

- [Start an Agent](/docs/agents/start-an-agent/): the launcher and its options.
- [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/): what happens to the messages that wait.
- [Your Machines (Workers)](/docs/machines/workers/): restart everything on a machine and not only one agent.
