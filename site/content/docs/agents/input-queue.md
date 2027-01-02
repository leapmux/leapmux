---
title: "Queue, Schedule, and Steer Messages"
description: "Send messages while an agent works: put them into its running turn, queue them for the next turn, schedule them, pause the queue, and fix a failed one."
type: docs
weight: 4
---

You can send messages to an agent while it works. This page explains when the agent reads them, and how to change that.

| You want the agent to read the message | Do this |
| --- | --- |
| Now, during the turn that runs | Press `⌘Enter` / `Ctrl+Enter`, or click **Send** |
| After the turn ends | Press `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| At a certain time | Click the calendar button beside **Send** |
| Not before you allow it | Click **Pause Queue** |

These are the default keys. [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) shows which keys apply after you change the settings of the composer.

## Send a message while the agent works

{{< video-clip src="input-queue-steering" alt="A follow-up message goes into the queue while the agent works, moves up, gets an edit, and then goes into the running turn with Steer" caption="Queue a message, move it up, edit it, and steer it into the running turn." >}}

To *steer* the agent is to put a message into the turn that runs. The agent reads it at its next step and does not lose its work. Steer the agent to correct it or to add a detail.

The *input queue* is the list of messages that wait. The first message starts a new turn when the turn before it ended and no background task of the agent runs. Use the queue for the next task.

1. Type your message while the agent works.
2. To steer the agent, press `⌘Enter` / `Ctrl+Enter`. The message appears in the chat.
3. To queue the message instead, press `⌥⌘Enter` / `Ctrl+Alt+Enter`. The message appears in the list above the composer, with the note **Queued**.

**Send and Steer** in the **+** menu of the composer exchanges the two keys. When you turn it off, `⌘Enter` / `Ctrl+Enter` queues the message, and the key with `⌥` / `Alt` steers.

LeapMux keeps the queue on the machine of the agent. The messages stay when you reload the page, open LeapMux on another device, or restart LeapMux.

On the command line, `leapmux agent send` puts the message into the running turn, as `⌘Enter` / `Ctrl+Enter` does in the app by default. If the agent cannot take the message now, the message waits in the queue. The output then says why, and which command brings the message to the agent earlier.

These options change the delivery:

- `--queue` puts the message into the queue, so the agent reads it after the running turn.
- `--at +10m` schedules the message.
- `--steer` fails if the running turn cannot take the message. The message then waits in the queue.
- `--preempt` interrupts the running turn and sends the message next. It works for every agent, and the work that the turn did not finish is lost.

With `--wait`, the command waits for the reply to your message. Such a message goes into the queue, unless you add `--steer` or `--preempt`.

## Change the messages that wait

{{< tip-of-the-day >}}
With an empty composer, press [[cmd:chat.advanceInputQueue]] to resume a paused queue and steer the first message.
{{< /tip-of-the-day >}}

{{< screenshot src="input-queue" alt="Three queued messages above the composer. Two have the buttons Move Up, Move Down, Edit, Delete, and Steer. The third is scheduled and shows its date and time. The composer shows Pause Queue, Interrupt, the calendar button, and Send" caption="The input queue above the composer. The last message has a schedule." >}}

Each message in the queue has these controls:

| Control | What it does |
| --- | --- |
| **Steer** | Puts the message into the running turn. |
| **Move Up**, **Move Down** | Changes the order. You can also drag the message. |
| **Edit** | Puts the message back into the composer, where you change its text or its time. |
| **Take Over** | Replaces **Edit** while a message of the queue is already in a composer, for example on another device. |
| **Delete** | Removes the message. Click it twice. |

With an empty composer, `⌘Enter` / `Ctrl+Enter` steers the first message that the agent can take. When the queue is paused, the key resumes it first. When the message shows **Preempt** and not **Steer**, the key does the same as **Preempt**. See [The message shows Preempt and not Steer](#the-message-shows-preempt-and-not-steer).

If an agent drops a steered message before it reads it, for example after an interrupt, LeapMux puts the message back into the queue and says so in the chat.

## Schedule a message

1. Type the message, and click the calendar button beside **Send** (**Schedule Send**).
2. Choose a date and a time, and click **Schedule**.
3. Click **Send**.

{{< screenshot src="schedule-send-popover" alt="A popup with the field Send not earlier than, a date and a time, and the buttons Clear Schedule, Cancel, and Schedule" caption="The time uses the time zone of your browser." >}}

The message waits in the queue until that time. Then it joins the other messages that wait, so a turn that still runs ends first. The machine of the agent must be on. If it is off at that time, the message goes out when LeapMux runs there again.

## Pause and resume the queue

Click **Pause Queue** when you want to prepare messages without sending them. The running turn continues, the **Send** button reads **Queue**, and all new messages wait. **Resume Queue** starts the queue again.

LeapMux pauses the queue by itself in these cases, and a note above the composer gives the reason:

- You or another agent interrupted the agent.
- The agent stopped.
- LeapMux restarted while the agent worked, for example for an update.
- A message did not reach the agent, or possibly did not reach it.
- The agent needs a new login. See [Recover a login](#recover-a-login).
- An [Automation run](/docs/automations/runs/) ended. A message from another agent waits there until you resume the queue yourself.

Read the reason, check the messages that wait, and click **Resume** in the note.

## Automatic retries

LeapMux can ask an agent to continue after an error. You see this as a scheduled message in the queue:

- **Auto-retry (usage limit):** the agent reached the limit of your plan and reported when the limit resets. The message goes out shortly after that time.
- **Auto-retry (server error):** a temporary error of the model service ended the turn. The message goes out after about 10 seconds. After more errors, LeapMux waits longer, up to about 3 minutes.

You can edit or delete such a message like your own. A turn that succeeds removes it. LeapMux does not limit the number of retries. Delete the message when you do not want the agent to continue.

## Messages from other agents

Another agent can send a message with `leapmux agent send`. The chat and the queue show the icon and the title of the tab that sent it. You can move, steer, and delete such a message, but you cannot edit it. A message that starts with `/` runs as a command, as your own message does.

## If something goes wrong

### A message did not reach the agent

The message shows **Failed** or **Delivery uncertain**, and the messages behind it wait. Read the error in the message. Then click **Retry** (the circular arrow), or delete the message.

**Delivery uncertain** means that the agent possibly received the message. Look at the chat first, because a retry can send the message a second time. LeapMux asks you to confirm such a retry.

### A message with a file waits, although you steered it

These agents take only some types of files during a turn. A message with another file waits for the next turn.

- Claude Code, Grok Build, ZCode, and Hermes take text files and images.
- Command Code takes text files only.

For ZCode and Hermes, LeapMux saves a steered image in `.leapmux/uploads/`. This folder is at the root of the Git worktree or, outside Git, in the working directory. The agent then reads the file.

### The message shows Preempt and not Steer

The agent cannot take a message during its turn at this moment, for example while GitHub Copilot compacts its context. Your message waits in the queue. **Preempt** makes it the next message that the agent reads:

- **During a turn:** LeapMux interrupts the turn. The work that the turn did not finish is lost.
- **While the agent compacts its context:** LeapMux does not interrupt the compaction. The message shows **Next, waiting for the compaction to end**. When the compaction ends and the turn continues, LeapMux interrupts the turn.

To cancel a preemption that waits, edit or delete the message, or pause the queue. When you preempt with another message, that message takes the place of the first one. If the agent did not read a steered message yet, it can read that message first.

Two keys do the same as **Preempt**:

- **With an empty composer:** `⌘Enter` / `Ctrl+Enter`. It acts on the first message that shows **Preempt**.
- **With text in the composer:** `⌥⌘Enter` / `Ctrl+Alt+Enter`, but only while **Send and Steer** is off. It sends your text and preempts with it.

### Recover a login

When Codex needs a new login, its queue stops, and a note above the composer offers **Recover Login**.

1. Sign in to Codex again on the machine that runs the agent.
2. Click **Recover Login** in the note. A dialog opens with **This tab** selected. To include every Codex tab on this machine that needs the new login, select **This Worker**. For all your machines, select **All Workers**.
3. Click **Recover Login** in the dialog. This stops the work that still runs in these tabs, and restarts the agent with the new login.

The queue then continues, except when you paused it yourself. A message that failed before waits until you click **Retry**.

### The queue takes no more messages

A queue holds at most 100 messages and 100 MiB of files. Delete a message, or wait until the agent reads one.

## Related

- [Chat with an Agent](/docs/agents/chat/): attach files and stop a turn.
- [Restart, Resume, and Fork](/docs/agents/restart-and-fork/): what a restart does with the queue.
- [Wait for an agent in a script](/docs/cli/waits-and-events/): send a message and read the reply from the command line.
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue): read and change the queue from the command line.
