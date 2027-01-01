---
title: "Chat with an Agent"
description: "Send messages and files to a coding agent, stop its turn, read its tool calls and diffs, follow its goals and subagents, and change its model or effort."
type: docs
weight: 2
---

This page shows how to send messages and files to an agent, how to stop it, how to read its work, and how to change its settings.

{{< screenshot src="coding-agent-chat" alt="An agent tab with a diff of a Go file, a test command below it, an approval prompt with the buttons Deny and Allow above the composer, and the status bar with the branch, the model, the effort, and the mode" caption="An agent changed a file and now asks before it runs the tests." >}}

## Send a message

{{< tip-of-the-day >}}
Paste a screenshot or drag files into the composer, and send with [[key:$mod+Enter]].
{{< /tip-of-the-day >}}

The composer is the message box below the chat. Type your message, and press `⌘Enter` / `Ctrl+Enter` or click **Send**. The agent starts a turn: the work from your message to its last reply.

- The composer formats Markdown while you type, such as `**bold**`, lists, and code blocks. `Enter` starts a new line. Commands and code, such as `cp ~/a ~/b` or `*.ts`, stay as you type them, and the agent receives exactly these characters.
- To send with `Enter` alone, open the **+** menu of the composer and turn off **Send with ⌘⏎** (**Send with Ctrl+⏎** on Windows and Linux). [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) lists all keys of the composer.
- A message that starts with `/` runs a command of the agent. Two commands work in every agent: `/clear` starts a new session in the same tab with an empty context, and `/compact` asks the agent to summarize the conversation to free context. The chat keeps the earlier messages.
- Type `/`, `$` (for agents that use it, such as Codex), `@`, `:`, or `&` in the composer to open autocompletion for skills, workspace entities and files, emoji shortcodes, and Unicode characters. You can also press `⇧⌘P` / `Ctrl+Shift+P` and type `/` to find and prepare or run a skill from the command palette.
- `@` finds a tab, a workspace, or a file by its name. After at least two characters, it also [searches](/docs/workspace/search/) the content of the artifacts, the shared memory, and the Automations on the Worker of the agent.
- To insert an emoji, press `⇧⌘.` / `Ctrl+Shift+.` or choose **Insert Emoji** in the Command Palette. For a Unicode character, press `⌥⌘.` / `Ctrl+Alt+.` or choose **Insert Unicode Character**.
- In a chat or agent draft, you can also select `/emoji` or `/unicode` from slash completion. If the agent supplies a skill with the same name, the skill takes precedence. Use the shortcut or the Command Palette command to open the picker.
- Switch between **Emoji** and **Unicode** in the picker. Browse a category or search by name. For Unicode, you can also enter a code point such as `U+2192` or an entity such as `&middot;`. Click a result or press `Enter` to insert it at the cursor or replace the selection. The picker and emoji shortcode suggestions share your skin tone.
- Typing a complete emoji shortcode such as `:laugh:` or a visible HTML character entity such as `&middot;` replaces it with the character automatically. Press `Backspace` once right after to restore the text you typed. You can turn this off in **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes**.

You can also send a message while the agent works. [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/) explains when the agent reads it.

## Ask in a side chat

A side chat answers a question without a change to the conversation. The agent continues its turn, and your question and the answer stay out of its chat history and its input queue.

1. Select something that you do not understand: text in a chat, lines of a file or a diff, a part of an artifact, or output in a terminal.
2. Click **Ask in Side Chat…** in the small toolbar that appears. A card opens above the selected text, or below it when there is not enough room. In a file or a diff, the card opens below the selected lines.
3. Write your question, and click **Ask**. Below the answer, you can ask a follow-up.

To ask about the work of an agent without a selection, type `/btw <question>` in its composer and send it, or click **/btw** below the composer. The card then opens above the composer. The menu of a message, the menu of a session goal, and the box of a [picked page element](/docs/workspace/browser/#ask-about-an-element) also have **Ask in Side Chat…**.

{{< screenshot src="side-chat" alt="A side chat above the composer of an agent. It shows the question, the answer, and the buttons to copy the answer and to paste it into the chat, while the agent works." >}}

Below each answer, you find these buttons:

- **Copy** puts the answer on your clipboard.
- **Paste into Chat** adds the answer to your draft message in the composer.
- **Add as Comment** starts a [draft comment](/docs/guides/review-a-change/) on the text that you selected. You can change the comment before you save it. A side chat without a selection, such as one from `/btw`, does not have this button.

While the side chat works, the card shows what it does now, such as the file that it reads. A button above the answer gives the number of steps, such as **3 steps**. Click it to see the thoughts, the remarks, and each file that the side chat read. After very many steps, the Worker saves no more of them, and the card tells you so. The steps stay with the side chat for as long as the answer. The buttons below the answer use only the answer.

A click outside the card does not close it. A reload of the page closes every card, and a new `/btw` replaces the card above the composer. You find these side chats again in the **Side Chats** tab. Drag the title of a floating card to move it, or an edge or a corner to resize it. Scroll with the mouse wheel on the title to make the card transparent, down to 20% opacity. The answer continues when you close the card, switch tabs, or reload the page.

### Find a side chat again

Click the arrow beside the buttons for a new tab in the tab bar, and choose **Side Chats**. The tab lists the side chats of this workspace from all online Workers, with the newest question first. To see the side chats of every workspace, choose **All**. Select a side chat to read it, to ask a follow-up, or to delete it. **Show in File**, **Show in Chat**, **Show Artifact**, or **Show Terminal** goes to the place that the question is about.

{{< screenshot src="side-chats-tab" alt="The Side Chats tab. The list on the left shows one question with its file and lines. The right side shows the conversation, the Show in File button, and the field for a follow-up." >}}

The Worker keeps a side chat for 30 days after its last question, and then deletes it. An open card in a file belongs to one version of the file. When you look at another version, the bar below the file shows **1 side chat in another version**. Click **Show** there to go back.

### Who answers

LeapMux starts a separate, read-only session for each question, and your agent does not notice it. **About:** in the card shows the agent that the question is about. Above a composer, it is always the agent of that composer. The session works in the folder of that agent and gets its recent messages. When you selected text, it also gets the text and the lines around it. It uses the strongest read-only setting that exists for it, and the Worker denies every approval prompt of it.

The two menus beside **About:** choose the model and the effort of the session. A new side chat starts with the settings of your agent, and a follow-up starts with those of the last answer. The model can also come from another coding agent, such as Codex for a question about a Claude Code agent. The question then uses the plan or the credit of that coding agent. The line below each answer shows the model and the effort that it used. The settings of your agent never change.

- You can choose another agent in **About:**. A follow-up needs an agent on the Worker that keeps the side chat.
- An agent on another Worker than the file gets the selected text, but not the lines around it.
- Hermes cannot answer, because it runs in a shared gateway and not in a session of its own. For a question about a Hermes agent, LeapMux chooses another coding agent on the same machine.
- One side chat can have at most 50 questions, and one Worker answers at most four questions at the same time.

On the command line, the Worker owner can run `leapmux agent btw <agent> "<question>"`. `--provider`, `--model`, and `--effort` choose the coding agent, the model, and the effort for the answer.

## Attach files

Use one of these ways:

- Open the **+** menu, and choose **Attach File…**.
- Paste an image or a file into the composer.
- Drag files onto the chat.

The text and the files of one message can have at most 10 MiB together, and at most 100 files. An agent can have a smaller limit. LeapMux tells you when the agent cannot read a type of file. The [feature matrix](/docs/reference/agent-feature-matrix/) shows which agents read text files, images, PDFs, and other files.

When you [answer a question](/docs/agents/permissions/#answer-a-question), or refuse an action or a plan, you can attach files of every type.

### How an agent reads a PDF

Some agents, such as Codex, cannot receive a PDF. For these agents, LeapMux saves the PDF on the machine of the agent and gives the agent the path. The agent then opens the file with its own tools, and it can ask for your permission.

LeapMux also saves each file that you attach to an answer or to a refusal, for every agent, and gives the agent the path.

LeapMux saves the file in `.leapmux/uploads/` at the root of the Git worktree. Outside Git, it uses the working directory of the agent.

- Other programs of the same operating system account can read the file.
- LeapMux tries to exclude the folder from Git. Check what you stage before you commit.
- The file stays after you close the tab. Delete it when no session needs it. An earlier message that points at a deleted file no longer works.

## Stop the agent

Click **Interrupt** in the composer. The agent stops its turn, and the chat and the changed files stay as they are. While the agent waits for your approval, the same action is the square button in the corner of the approval prompt.

An interrupt also pauses the queue of the agent, so that no waiting message starts a new turn. The **Send** button then reads **Queue**, and a new message waits too. Click **Resume** above the composer to send the waiting messages.

If the agent continues, click **Interrupt** again. If that does not help, [restart the agent](/docs/agents/restart-and-fork/). [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) compares an interrupt with the other ways to stop an agent.

## Read what the agent does

The chat shows each message of the agent, and each tool call with its result: commands, changed files, searches, and web pages. A changed file shows as a diff, which you can switch between a unified and a split view.

Point at a message or a tool call to see its buttons, or right-click it to open a menu:

- **Expand** shows all of a long output, which is folded at first.
- **Quote** puts the text into the composer, so that you can answer it.
- **Copy Markdown** copies the text of a message.
- **Copy Raw JSON** copies the original data of the agent.

Mention links (`@` files, tabs, branches, memory entries, artifacts, and skills) render as interactive chips in messages. Hover a chip to see its details, or click it to open that file, tab, memory entry, or skill details.

To jump to a prompt or an error, see [Find a Place in a Long Chat](/docs/agents/transcript-navigation/).

### Images and diagrams

Click an image in the chat to expand it. Use the zoom controls or pinch to zoom. Drag to move the image. Press `Esc` to return to the chat. If the image is a link, clicking it follows the link.

**Copy Image** copies the image as a PNG. For an animation, it copies one frame. **Download Image** saves the image, including all frames of an animated tool result. Both buttons appear in the header of the expanded viewer and in file and image tabs.

Click **Open in Tab** in the expanded viewer to keep an image beside the chat. This works for images in tool results and for image files on the agent’s machine. If the tool gives the full path to a file, the tab shows the file on disk.

If an image in a tool result exceeds 5.25 MiB, LeapMux shows a placeholder. LeapMux does not load an image from a web address. It shows a link.

On a Mermaid diagram, click **Expand Diagram**. In the header, use **Copy Source** for the diagram text or **Download SVG** for the drawing. **Open in Tab** opens the diagram from the conversation. To save a version, click **Turn into Artifact** in the chat. See [Artifacts](/docs/workspace/artifacts/) to manage saved versions.

## Follow goals, to-dos, and subagents

{{< tip-of-the-day >}}
Set a session goal in the Goals & To-dos section, and the agent checks it after each turn until the goal is met.
{{< /tip-of-the-day >}}

Two sections of the right sidebar show the work of the active agent. Each one appears when it has something to show. While the agent works, the end of the chat also shows counters, such as `2 background tasks`. Click one to see the same list.

{{< screenshot src="agent-goals-subagents" alt="The Goals & To-dos section with the button Set a Goal, one to-do in progress, one open to-do, and one completed to-do" caption="Goals & To-dos shows the plan of the agent while it works." >}}

**Goals & To-dos** holds two things:

- **The to-do list:** the steps that the agent wrote for itself.
- **The session goal:** an objective that the agent checks after each turn, and works on until it is met. Click **Set a Goal**. The menu of the goal offers **Pause**, **Resume**, **Replace Goal…**, and **Clear Goal**, when the agent supports them. Not every agent has goals.

**Background tasks** lists the subagents, the background commands, and the workflows of the agent. It also lists the other agents that are child tabs of this tab. Click a subagent to read its chat in its own tab. You can close that tab and open it again from the list.

Some agents accept messages in the tab of a subagent. For the others, the tab is read-only. [The feature matrix](/docs/reference/agent-feature-matrix/) shows which agents do.

## Change the settings during a session

{{< screenshot src="composer-plus-menu" alt="The open plus menu of the composer with Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, the branch, Agent Info, Restart Agent, Smart permissions, Bypass permissions, and the switches Send with, Send and Steer, and Show Status Bar" caption="The + menu holds every setting of the agent." >}}

The status bar below the composer shows the branch, the model, the effort, and the mode of the agent. Click one of them to change it. The **+** menu holds the same settings and all others, and it also works when **Show Status Bar** is off.

You can also change a setting from the keyboard, in the composer of a chat or of an agent draft:

- **Type the value.** `/opus`, `/xhigh`, or `/bypass` finds the option with this name. Press `Enter` to apply it.
- **Type the setting first.** Type `/model`, `/effort`, or `/permissions`, and press `Enter` to open the list of its options. Continue to type to search the list, such as `/model opus`.
- **Turn plan mode on or off** with `/plan`.

The popup shows only the settings that the agent has. Some agents have other settings too, such as `/mode`. LeapMux removes the typed command and sends no message, and a prompt after the command stays. If the agent has its own command with the name of a setting that you can change, such as `/model`, LeapMux shows the setting instead.

The [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) finds the same settings.

Most changes apply at once. For a few settings, LeapMux restarts the program of the agent, and the conversation continues.

**Agent Info** in the **+** menu shows the session and how full the context is. With Claude Code, 100% is the size at which it compacts the context, and not the whole context window. When the agent reports them, **Agent Info** also shows the usage limits and the cost of the session.

[Permissions and Approvals](/docs/agents/permissions/) explains the mode, **Smart permissions**, and **Bypass permissions**.

### Effort

The effort sets how much the model thinks before it answers. A new agent uses the level of its own configuration. The status bar then shows, for example, **Low (configured)**, or **Configured** when the agent does not report a level. When you change that configuration, the agent follows it.

When you choose a level, that level stays. **Auto** is also a choice: it uses the default effort of the model, and not the level of your configuration. Pi and Oh My Pi give **Auto** their own meaning, which their [agent pages](/agents/) explain. If you change to a model that does not have your level, the configuration of the agent decides again.

## Use the command line

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` shows the agents and their IDs. See [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) and [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set).

## Related

- [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/): send messages while the agent works.
- [Permissions and Approvals](/docs/agents/permissions/): answer the prompts of the agent.
- [Review a Change and Send Comments](/docs/guides/review-a-change/): read a diff and send your notes to the agent.
