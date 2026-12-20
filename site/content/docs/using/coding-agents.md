---
title: "Coding Agents"
description: "Run coding-agent CLIs in LeapMux: open agents, manage the input queue, steer or preempt turns, review tool calls, approve permissions, and switch models mid-session."
type: docs
weight: 2
---

Coding agents are the core of LeapMux. Each agent tab runs a real coding-agent CLI on a Worker and streams its conversation, tool calls, diffs, and approval prompts into your browser or desktop app over an end-to-end encrypted (E2EE) channel.

For provider-by-provider capabilities — including approvals, native context resume, session fork, inline images, goals, and plan mode — see **[Supported Agents & Feature Matrix](/docs/reference/supported-agents/)**. For workspace placement and tiling, see [Tabs & Layout](/docs/using/tabs-and-layout/); for git branch isolation, see [Worktrees & Branches](/docs/using/worktrees-and-branches/).

## Supported providers

{{< tip-of-the-day >}}
Update coding-agent CLIs between sessions; LeapMux disables built-in self-updaters while a conversation runs.
{{< /tip-of-the-day >}}

LeapMux integrates {{< agent-provider-count >}} coding-agent providers and detects installed CLIs on each Worker automatically.

{{< agent-logos >}}

Every provider supports live chat and streamed tool calls. LeapMux disables built-in CLI self-updaters during active sessions so a binary is never replaced while a conversation is running; update CLIs with your normal package manager between sessions. Check the **[Supported Agents & Feature Matrix](/docs/reference/supported-agents/)** to compare approval prompts, session resume, images, goals, and permission modes across providers.

## Opening an agent

{{< tip-of-the-day >}}
Press [[cmd:app.newAgent]] to open the Agent launcher in the active folder.
{{< /tip-of-the-day >}}

Click **+** or press `⌘N` / `Ctrl+N`. The focused tile of an empty workspace — and the welcome screen when no workspace exists — already shows the launcher. Type your opening prompt into the Markdown composer, or attach images and files by clicking the attach button, pasting from the clipboard, or dropping files onto the editor.

{{< screenshot src="new-agent-dialog" alt="Agent launcher with a prompt-first Markdown composer, provider/model and option chips, and Worker/folder context bar" caption="Write a first message, tune model and permission options before launch, or open an agent with an empty prompt." >}}

Use the composer footer to pick a **provider and model** across installed providers, set **reasoning effort**, **mode**, and **permission presets** before launch, or check **Keep draft** (also triggered per launch by `⌥⌘Enter` / `Ctrl+Alt+Enter`) to launch multiple agents in the background while keeping the draft open. **Send** (or `⌘Enter` / `Ctrl+Enter`) starts the agent with your prompt and attachments; leave both empty to choose **Open without sending**. For an instant launch with a specific provider in the active tab's directory, click its provider button in the tab bar.

{{< screenshot src="launcher-model-picker" alt="Searchable cross-provider model picker popover open from the Agent launcher composer footer" caption="Switch providers and models before launch from one searchable picker in the composer footer." >}}

Above the composer, use the context chip bar to pick an online **Worker**, a **folder** (from Pinned and Recent suggestions, the directory browser, **Use Scratch folder**, or **`+`** to add another folder), and [Git options](/docs/using/worktrees-and-branches/). Review the suggested path, especially after switching Workers. Expand **Options** to set a custom title, choose a parent tab, adjust provider startup options (such as workspace trust), or resume an existing session.

### Working folders

{{< tip-of-the-day >}}
Use Add folder in the agent launcher to add extra directories, and Make primary to swap the main working directory.
{{< /tip-of-the-day >}}

Choose **`+`** (**Add folder**) next to the folder chip to request access to another directory. One folder is always **Primary**. It determines the working directory, Git actions, session list and sidebar row. **Make primary** exchanges two roles. Make another folder primary before removing the current primary.

{{< screenshot src="agent-directories" alt="Primary and additional folders with Make primary and Remove controls" caption="Check the full path of every folder before giving it to an agent." >}}

Support can differ for a new session, a resumed session and a fork. Some providers check support at startup. If a provider cannot accept the folders, choose another provider or **Use primary only**. Permissions still apply. A provider can ask before reading an additional folder or refuse a write.

### Scratch folders

{{< tip-of-the-day >}}
Pick Scratch in the launcher for a new folder on a Worker, and reopen its files later via Previous Scratch folders.
{{< /tip-of-the-day >}}

Open the folder picker and choose **Use Scratch folder** to start in a new folder on this Worker. Switching to Scratch clears the selected folders after confirmation. You cannot combine it with Git setup, resume or a history fork. Files stay on the Worker after you close the agent or delete its workspace. Use **View folders** in the close notice or **Previous Scratch folders** in the folder picker to reopen a folder. Use **Files** to save a copy elsewhere.

### Resuming sessions

The **Resume an existing session** menu merges LeapMux's own agent history with the CLI's native session store on that Worker, so conversations started in a plain terminal appear too. Sessions already open in another tab are excluded to avoid corrupting a native store. Changing the Worker, provider, or directory clears any selected session.

Most resumption happens automatically: tabs and transcripts survive Hub restarts, Worker restarts, and browser reconnects. When LeapMux respawns a process, it reconnects through the provider's native resume mechanism. If native resume fails, LeapMux reports the error and keeps the saved transcript instead of replacing it with an empty session; send `/clear` to begin fresh.

### Restarting an agent

After changing a CLI, login or MCP configuration, choose **Restart Agent…** to replace the process in its existing tab. Open the tab menu in the strip or workspace sidebar, use the composer **[+]** menu, or use the button in a startup error. A provider-managed subagent shares its parent's process. Choose the root agent instead.

1. Review **This Tab**, the default. The dialog keeps the tab you chose even if another workspace is active.
2. To restart more agents of the same provider, choose **This Worker** or **All Workers**. Counts include eligible roots across writable workspaces. You can select healthy roots, including after a CLI or MCP change. If some checks fail, manual restart can proceed with the verified subset. Review the exclusions.
3. Expand **View affected tabs** to exclude individual tabs. If another tab becomes unavailable, uncheck it to continue with the remaining tabs. Choose **Retry checks** to include it again. Check the selected count and active work. Restart can interrupt turns, prompts, background work and subagents, including work that starts before shutdown.
4. Choose **Restart Tab**, the button showing the selected count, or **Stop Work and Restart**. If the provider requests instructions, use **Review instructions**. For a group, use **View Results**.

The tab keeps its placement, directories, settings, draft, transcript and queue. LeapMux asks the provider to resume the saved conversation. Some providers verify it only on your next message. A tab whose state changed can be skipped. **Review Again** starts a fresh check. A confirmed failure on one tab leaves the others eligible to proceed. If a reply is lost, check that tab first. Later tabs are **Not attempted** and reconnecting does not restart them.

A saved transcript can remain readable even if the provider cannot resume the session. For example, Claude Code can allocate an ID before it writes the first turn. Fix the login or configuration and choose **Restart Agent…** in the error banner to retry. To deliberately start fresh, send `/clear`. If delivery is paused, check the queue order and choose **Resume** when ready. A manual pause survives restart. Check any child queues listed in the result before resuming them. A provider such as Copilot may be unable to confirm a route to a child.

For a Hermes root, the Worker owner sees **Restart Hermes Gateway…** in those same four places. **This Worker** and **All Workers** affect whole services. There is no individual tab restart. A Hermes tab can identify a gateway only when its current instance and profile match those of the verified service. If the tab is unattached or the match fails, the Worker owner can use the Worker shortcut to review the service directly. The collapsed **View affected gateways** list shows profiles and allows whole-gateway exclusions. One confirmation covers the selected services and disclosed cleanup. Other clients can lose work. [Check the gateway and its clients](/docs/admin/managing-workers/#restarting-a-hermes-gateway) separately after restart.

### Forking sessions

{{< tip-of-the-day >}}
Choose Fork agent… on an agent’s menu to branch its history and prompt cache, or Settings only for a fresh session.
{{< /tip-of-the-day >}}

Open the source agent's menu and choose **Fork agent…**. **Conversation history** requires a supported, idle source on the same Worker. **Settings only** starts a fresh session. Select any additional directories explicitly. A fork cannot also resume another session. Choose the parent separately.

Run `leapmux agent fork <agent>` to branch a conversation into a new agent tab. On providers that support native session forking (see [Supported Agents & Feature Matrix](/docs/reference/supported-agents/)), LeapMux clones both the provider's native session history and the Worker transcript so the new tab keeps the conversation context and prompt cache.

Pass `--fresh` to copy only the provider, model, startup options, and working directory into a clean empty session instead of cloning history. Because `--fresh` does not clone native session state, it works across Workers (`--worker`) and while the source agent is mid-turn.

For every CLI flag, including `--worktree`, `--add-dir` and `--message`, see [Control Command Reference — Agents](/docs/reference/commands/agents/).

## Chatting with an agent

{{< tip-of-the-day >}}
Paste or drag files straight into the Markdown composer, and send with [[key:$mod+Enter]] by default.
{{< /tip-of-the-day >}}

Ask for a visual directly in Chat. LeapMux detects supported diagrams, carousels, and tables in the reply. See [Interactive Artifacts](/docs/using/interactive-artifacts/) to open a revision, quote a selection, or publish a complete report.

{{< screenshot src="coding-agent-chat" alt="LeapMux coding agent pane with Claude Code, Antigravity, and Codex tabs, an inline diff edit card, a permission prompt banner, and composer chips" caption="An active coding agent pane displaying inline edit diffs, a permission prompt banner, and composer setting chips." >}}

The composer below the transcript is a single-box Markdown editor. It starts one line tall and expands automatically for multi-line messages. Standard Markdown shortcuts format as you type (`**bold**`, `` `code` ``, `# heading`, `- list`, code fences, and links; click any link to edit its URL).

- **Sending:** Press `⌘Enter` / `Ctrl+Enter` (default) or click **Send**. You can switch to plain `Enter` sends from the composer **[+]** menu or **Preferences → Chat & Composer**; see [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/#chat-editor-keys) for all editor keys.
- To add **attachments**, use **[+] → Attach file...**, paste from the clipboard, or drag files onto the editor. The message text and all attachments share a 10 MiB limit. Providers can impose smaller limits. Check the [Supported Agents & Feature Matrix](/docs/reference/supported-agents/) for file types and how each agent receives PDFs. For example, ZCode rejects images when the selected model accepts only text.

  For agents that use saved PDFs, the Worker saves each file when it tries to deliver the message. It pairs a display name with the absolute path in the prompt. The transcript keeps the original filename. The agent decides whether to open the file with its tools. It may ask for permission.

  The Worker saves these PDFs under `.leapmux/uploads/pdfs/` at the root of the Git worktree, even when the agent runs in a subdirectory. Outside Git, it uses the agent's working directory. Other agents and processes with the same filesystem permissions can read these files. LeapMux tries to exclude uploads from Git. Check what you stage before committing sensitive files.

  Files can remain after a failed delivery. They survive tab closure and Worker restarts. When no session needs a PDF, delete its file from the uploads directory on the Worker. Moving the project or removing a file can break paths in earlier conversations.
- **Interrupting a turn:** While the agent works with no pending approval prompt, click the square **Interrupt** button to stop the turn cleanly via the provider's native interrupt signal. When a permission or question prompt is active, answer or reject the prompt instead.

## Input queue, scheduling, and steering

{{< tip-of-the-day >}}
During a turn with an empty composer, press [[cmd:chat.advanceInputQueue]] to resume the queue and steer the first item.
{{< /tip-of-the-day >}}

{{< screenshot src="input-queue" alt="LeapMux agent input queue stacked above the composer while a turn runs, showing immediate queued rows with reorder, edit, delete, and Steer buttons, a scheduled row with local timestamp, and Pause Queue" caption="Messages sent during a turn stack in the Worker-backed input queue with Steer or Preempt, reorder, edit, schedule, and Pause Queue controls." >}}

Every input you submit — messages, attachments, `/clear`, plan approvals, and prompt answers — enters a durable **input queue** stored on the Worker. The queue survives page refreshes, Worker restarts, and multi-device switching.

```mermaid
flowchart LR
  Compose["Compose message or schedule (--at)"] --> Queue["Worker Input Queue"]
  Queue --> Order{"Priority order"}
  Order -->|"1. Immediate items"| Ready{"Queue state"}
  Order -->|"2. Scheduled items (by time)"| Ready
  Ready -->|"Ordinary pause"| Hold["Resume Queue when ready"]
  Ready -->|"Login required"| Review["Review affected tabs"]
  Review -->|"Recover login"| Check["Recheck login and any separate pause"]
  Ready -->|"Running turn"| Dispatch{"Head action"}
  Dispatch -->|"Wait"| Next["Deliver when turn ends"]
  Dispatch -->|"Steer"| Inject["Inject into active turn"]
  Dispatch -->|"Preempt"| Cut["Interrupt turn and deliver next"]
```

Immediate items always deliver ahead of scheduled items, and scheduled items deliver in timestamp order. Click the calendar button beside **Send** to hold a message until a chosen local date and time; once that time arrives, the row promotes to the immediate group automatically. Providers such as Claude Code and Codex also schedule visible **Auto-retry (usage limit)** and **Auto-retry (server error)** rows in the same queue, which you can pause or cancel like your own messages.

{{< screenshot src="schedule-send-popover" alt="LeapMux schedule send popover showing a local date and time picker with Clear schedule, Cancel, and Schedule buttons" caption="Click the calendar button beside Send to schedule a queued message for a specific local date and time." >}}

{{< video-clip src="input-queue-steering" alt="Animated walkthrough of pausing and resuming the agent input queue, opening Schedule send, queueing a follow-up prompt while a turn runs, moving it up the queue, and editing it" caption="Pause and resume the input queue, inspect Schedule send, and queue, reorder, and edit follow-up prompts without interrupting an active turn." >}}

### Queue controls

{{< tip-of-the-day >}}
Click Pause Queue to hold pending prompts, drag rows to reorder them, or click Edit to revise text or schedule.
{{< /tip-of-the-day >}}

| Control | What it does |
| --- | --- |
| **Move up** / **Move down** (or drag grip) | Reorders waiting items within the same group (immediate items, or scheduled items sharing one timestamp). |
| **Edit** / **Take Over** | Loads a queued item back into the composer to change its text or schedule. Shows **Take Over** if another device is editing it. |
| **Delete** | Removes a waiting item (requires a second confirmation click). |
| **Retry** | Retries a failed input after any required login recovery. Confirm uncertain delivery separately because a retry can duplicate an input. |
| **Steer** | Injects the item into a running turn on providers that support mid-turn steering. The item moves ahead of the items that wait for the turn to end, and those items still follow when the turn ends. |
| **Preempt** | Interrupts the active turn and dispatches the item next, ahead of the other waiting items, on providers that support preemption instead of steering. |
| **Pause Queue** / **Resume Queue** | Holds or resumes delivery. While paused, the Send button reads **Queue**. |
| **Recover login** | Opens the review from the warning above the queue, even when the queue is empty. |

When Codex needs a new login, sign in on the indicated Worker. Choose **Recover login** in the warning. The same review starts on **This Tab** and includes only captured login issues. Healthy tabs and issues that appear later stay out. An incomplete check blocks the affected wider scope. Use a narrower verified scope or **Retry checks**.

Approval uses each Worker's current login and can interrupt work. Check the results, then choose **Done**. Unsent input can continue unless a separate pause holds it. Failed and uncertain inputs still require a deliberate retry. The warning clears only when the Worker reports that the issue has cleared. If sign-in is still required, sign in and reopen the warning for a fresh approval. If no replacement survived, the queue remains paused and **Resume** is available.

With an empty composer, `⌘Enter` / `Ctrl+Enter` takes an offered queue action first. An ordinary pause can resume. If login blocks progress, the shortcut opens the review without approving recovery. A login pause without current process details waits for a refresh.

With **Send and steer** on (the default, in the composer's **+** menu), the send key steers a new message straight into the running turn, and the send key with `⌥` / `Alt` added sends it to the queue; see [Send keys and Send and steer](/docs/using/keyboard-shortcuts/#send-keys-and-send-and-steer). If a provider drops a steered item before reading it (for example, after an interrupt), LeapMux re-queues it automatically and notes that in the transcript.

ZCode and Hermes take text during a running turn. The Worker saves each steered image under `.leapmux/uploads/steer-images/` (inside the workspace's `$LEAPMUX_DIR` directory at the Git worktree root, or the working directory outside Git) and adds its path to the text. LeapMux tries to exclude these uploads from Git. Dirac can also receive saved PDF paths during a turn. On ZCode, CodeBuddy, Kiro, and Hermes, an item with a PDF waits for the next turn. ZCode, CodeBuddy, and Hermes receive the contents of text files. On Kiro and Dirac, an item with a text file waits for the next turn. On all five providers, an item with any other attachment that cannot be steered also waits for the next turn.

### Messages from other agents

When another agent sends a message via `leapmux agent send`, the Worker derives sender identity from the calling tab's credentials. The recipient reads the message exactly as the sender wrote it, so a slash command in it runs as a command, and the transcript and queue display the sender's icon and tab title beside it. **Edit** is disabled on agent-sent queue rows, while reordering, deletion, and steering work normally.

## Reading tool calls, goals, and subagents

{{< tip-of-the-day >}}
Click any subagent in the Background tasks sidebar to inspect its live transcript without interrupting it.
{{< /tip-of-the-day >}}

While an agent writes a message, the progress indicator shows the available token and byte counts. Each completed thought or assistant message appears in the transcript as soon as the provider delivers it. A single turn can produce several rows before it ends.

The transcript also shows paired tool calls and results for file reads, inline diffs (with a **split / unified** toggle), shell commands, searches, web fetches, and Model Context Protocol (MCP) tools. Long outputs collapse behind **Expand**, and row headers offer **Copy**, **Quote** (inserts a quoted reply into the composer), **Copy Markdown**, and **Copy Raw JSON**.

### Images in tool results

{{< tip-of-the-day >}}
Click an inline image in any agent tool result to open it in a zoomable image tab or at full source resolution.
{{< /tip-of-the-day >}}

When a tool returns an image (such as a browser screenshot or image file read), LeapMux renders it inline and lets you click it to open a zoomable image tab (or the source file at full resolution when known). Images larger than 5.25 MiB (`5,505,024` bytes) show a placeholder (matching the [file viewer image limit](/docs/using/file-browser/#viewing-files)), and external image URLs render as clickable links rather than auto-fetching remote hosts.

### Goals & To-dos sidebar

{{< tip-of-the-day >}}
Open Goals & To-dos (or the thinking chip) to track live checklists and set, pause, or clear a Session goal.
{{< /tip-of-the-day >}}

{{< screenshot src="agent-goals-subagents" alt="LeapMux Goals and To-dos right sidebar section displaying the Session Goal card and completed, in-progress, and pending checklist items" caption="The Goals & To-dos sidebar tracks the session goal and live agent checklist items in the right sidebar." >}}

When an agent reports a to-do list or a session goal, the **Goals & To-dos** sidebar section appears (also accessible from the to-do count chip on the thinking indicator):

- **Session goal** — a standing objective the agent checks after each turn and keeps pursuing until satisfied. Set, update, pause, resume, or clear goals from the card menu on providers that support goal controls.
- **To-do list** — tracks pending, in-progress, and completed items reported by the agent's tools, synced from the Worker across reconnects.

### Subagents and Background tasks

When a provider spawns child subagents or background shell tasks, LeapMux lists their live statuses in the **Background tasks** sidebar section and on the thinking-indicator chip. Dynamic workflows group their child subagents under one workflow row. Click any subagent with a transcript in the sidebar to open it in its own tab. When a launch card in the transcript lists the subagent by name, you can also click that name. Closing that tab leaves the subagent's transcript intact so you can reopen it later.

The panel also lists direct child agent tabs of the active Agent or Terminal
tab. These rows are labeled **Child tab** and show the child's own activity and
prompts. Click a row to focus the same open tab in its tile.

## Permission and approval prompts

{{< tip-of-the-day >}}
Type feedback into the composer before denying an approval prompt to send your reason straight to the agent.
{{< /tip-of-the-day >}}

When an agent needs approval to run a command, edit a file, execute a plan, or ask a question, a **control request** banner appears directly above the composer. The provider supplies the available choices (such as one-time approval, session-wide approval, or saved rules). Typing into the composer while denying sends your text as the rejection reason.

- **Agent Client Protocol (ACP) fallbacks:** If an ACP provider exposes no refusal option, LeapMux adds **Cancel** to refuse the call and end the turn.
- **Permission preset on approval:** Where supported, approval banners include a **Permissions** selector (**Unchanged**, **Smart**, or **Bypass**) that updates the session's permission preset alongside your approval.
- **Questions:** Single-select prompts use radio buttons (typed text replaces the selection); multi-select prompts use checkboxes (typed text joins the checked options). Multi-question prompts show **Question N of M** and submit together. MCP input requests render as structured forms or native questions.
  - LeapMux supports Oh My Pi through RPC v2. We verified grouped forms with Oh My Pi 19.6.0. If your version sends each question as a separate dialog, LeapMux shows each dialog as it arrives.
- **Plan approvals:** Review the proposed plan and choose **Approve**, **Reject** (staying in plan mode with your feedback), or **Clear Context** (start implementation in a fresh session, where supported).
- **Secrets:** An agent can ask for a password, an API key, or a one-time code, such as the sudo password that Hermes needs for a command. The banner masks the field until you choose **Show value**. The browser keeps a typed secret in memory only, so a reload clears it. The Worker sends the value to the agent once and stores a placeholder in its place, so the transcript states **Secret sent** and no export holds the value. `leapmux agent answer` asks for the secret at a terminal prompt and refuses a secret as a command-line argument.
  - If OpenCode saves a secret but the form still needs a reply, LeapMux shows **Confirm saved secret** with the saved scope. Choose **Approve** to retry the reply without entering the secret again. Rejecting or cancelling the request leaves the secret in OpenCode.

{{< screenshot src="question-prompt-banner" alt="LeapMux agent question control banner displaying radio-button choices above a custom answer composer input" caption="Structured agent questions display selectable choices above a custom-answer input box." >}}

LeapMux deduplicates prompts across reconnects and discards stale answers if the agent replaces a prompt before you submit. Answered prompts remain in the transcript with a consistent summary of your decision and any feedback you sent.

## Changing settings mid-session

{{< tip-of-the-day >}}
Press `Shift+Tab` inside the composer to toggle plan mode, or click status chips to change model and effort live.
{{< /tip-of-the-day >}}

{{< screenshot src="composer-plus-menu" alt="LeapMux composer plus menu open above the status bar chips, showing Attach file, Model, Effort, Permission Mode, git branch, Agent info, Restart Agent, Smart and Bypass permissions, and Enter-key send toggles" caption="Use the composer [+] menu to review an agent restart or change settings mid-session." >}}

The status bar beneath the composer displays chips for the current git branch, model, reasoning effort, and mode. Click any chip — or open the **[+]** menu — to change settings, inspect context usage and rate limits under **Agent info**, or toggle **Show status bar**. Pickers with more than seven options switch to a searchable list automatically.

Most setting changes apply live. When a change requires a different CLI launch flag, such as a permission-mode change for some providers, LeapMux restarts the provider cleanly in place.

- **Permission shortcuts:** Where supported, **Smart permissions** enables the provider's safety-assisted reviewer (logging automated decisions in the transcript, with an **Approve** override for denied main-agent calls), and **Bypass permissions** disables prompts for trusted directories.
  - **Codex notes:** Clicking **Approve** on a Codex Smart-permissions denial records authorization in the thread's original context without executing the action or enforcing a one-use limit. Enabling **Bypass permissions** in Codex also retroactively approves pending requests queued before the switch and records the approved count in the transcript.
  - **Discover presets before opening a tab.** Run `leapmux agent providers --worker "$WORKER" --json` to read each provider's registered `permission_presets`. The session's live catalog determines which presets it can apply. Inspect that catalog with `leapmux agent get <agent> --options`.
  - **Choose a preset from the CLI.** Pass `--permissions smart` or `--permissions bypass` to `leapmux agent open`, `leapmux agent fork`, or `leapmux agent set` when the preset is required. On `leapmux agent open`, `--prefer-permissions smart` uses the ordinary launch settings if the provider cannot apply the complete Smart preset.
  - **Check a preset change.** For `agent set`, `permission_preset_status` reports whether the provider confirmed the preset as a whole. A stopped agent keeps the selection pending. Its next start validates the preset before accepting input.
  - **Hermes approvals.** A Hermes tab has two modes: **Ask**, which follows the approval mode of your Hermes profile, and **YOLO**, which runs every command of that tab. The smart approval mode of Hermes is a setting of the whole profile, so LeapMux offers no Smart shortcut. An approval prompt can offer a rule for **every Hermes chat**. Hermes saves that rule in your profile, and it also holds outside LeapMux.
  - **Antigravity Auto.** Startup checks the account and terminal sandbox before opening the working conversation. Native permission changes apply to new inputs. To stop work already running under Auto, interrupt the turn.
- **Reasoning effort:** A new agent runs the effort level that the provider's own configuration sets. The Effort chip shows that level, such as **Low (configured)**, or **Configured** when the provider reports no level. LeapMux stores no level until you choose one, so the agent follows later changes of that configuration.
  - **Auto** runs the model's own default effort and ignores the level in the provider's configuration. It applies live where the provider allows it, and it stays selected after a model switch and after a restart.
  - A switch to a model that does not offer the chosen level clears the choice, and the provider's configuration decides the level again.
  - Some providers give **Auto** their own meaning:
    - Pi runs its built-in level, Medium.
    - Oh My Pi runs its own `auto` level, which chooses a level for each prompt.
  - **Claude Code notes:** A new agent runs the `effortLevel` from the Claude Code settings files, such as `~/.claude/settings.json`.
- **Plan mode:** Press `Shift+Tab` inside the composer to toggle plan mode on supported providers.

{{< callout type="warning" >}}
**Bypass permissions** stays enabled until you turn it off. Use it only in directories and tasks you trust.
{{< /callout >}}

## Navigating a long transcript

Each agent tab indexes prompts, finished turns, errors, subagent reports, and compactions across the entire session history on the Worker. Use the **two-lane scroll rail** and its clickable **landmark lens** (with wheel-stepping and fine steps), the searchable **Outline** panel or mobile sheet (`⌥⌘O` / `Ctrl+Alt+O`), the episode header navigation pill (`↩` | `↑` | `↓`) and keyboard step commands, and **New since** read-position catch-up markers to move through long conversations without losing your place.

See **[Transcript Navigation](/docs/using/transcript-navigation/)** for the full walkthrough, gesture guide, and keyboard bindings.

## Driving agents from the CLI

Use `leapmux agent restart 87a19d5f 54cba291` for two independent agents. Check their session IDs and settings with `leapmux agent get <agent> --options`. Use `leapmux agent recoveries` and `leapmux agent recover <agent>` for login recovery. The Hermes service action is available to the Worker owner in the app. See [CLI Guide](/docs/using/cli-guide/) for authentication, targets, and automation patterns, and [Control Command Reference — Agents](/docs/reference/commands/agents/) for every command and flag.
