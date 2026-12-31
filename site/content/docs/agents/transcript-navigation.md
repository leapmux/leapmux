---
title: "Find a Place in a Long Chat"
description: "Find your prompts, the errors, and the first new message in a long agent chat with the header, the outline, the scroll rail, and keyboard shortcuts."
type: docs
weight: 6
---

This page shows how to find a place in a long chat: one of your prompts, an error, or the first message that is new to you. All of it works for the whole chat, also for old messages that the browser did not load yet.

LeapMux marks the important places of a chat. A marked place is a *landmark*: your prompts and answers, the end of each turn, errors, reports of subagents, and compactions of the context.

{{< video-clip src="transcript-navigation" alt="The pointer moves over the scroll rail and opens a list of the places near it, clicks one to jump there, moves between prompts with the arrow buttons of the header, opens the outline, filters it to Needs you, and returns with the Back button" caption="Jump with the scroll rail, move between prompts with the header, filter the outline, and go back." >}}

## Move between your prompts

{{< tip-of-the-day >}}
Move between your prompts with [[cmd:chat.previousPrompt]] and [[cmd:chat.nextPrompt]], and return to where you were with [[cmd:chat.navigateBack]].
{{< /tip-of-the-day >}}

The header above the chat shows the prompt that belongs to the messages on the screen. When several turns followed one prompt, it also shows the turn, such as `turn 2 of 3`. Three buttons are at its right end:

- **Previous Prompt** (up arrow) and **Next Prompt** (down arrow) move by one prompt. The keys are `⌥⌘↑` / `Ctrl+Alt+↑` and `⌥⌘↓` / `Ctrl+Alt+↓`. After the last prompt, the down arrow goes to the end of the chat.
- **Go Back in Chat** (curved arrow, `⌥⌘B` / `Ctrl+Alt+B`) returns to where you were before you started jumping through the chat, while global **Go Back** (`⌘[` / `Alt+←`) steps back one jump at a time. **Go Back in Chat** is teal when there is a place to return to.

With `⌥⌘E` / `Ctrl+Alt+E`, you jump to the next error. [Keyboard Shortcuts](/docs/preferences/keyboard-shortcuts/) lists all keys for a chat, and explains how to change them.

## Search and filter with the outline

{{< tip-of-the-day >}}
Press [[cmd:chat.toggleOutline]] to open the outline, and choose Needs you to see only the turns that wait for you or failed.
{{< /tip-of-the-day >}}

Click the header, or press `⌥⌘O` / `Ctrl+Alt+O`, to open the **Outline**. It lists your prompts with the newest first. Click a row to jump there.

{{< screenshot src="transcript-outline-panel" alt="The outline over the right part of a chat, with 21 prompts, the filters All, Needs you, Errors, and Reports, the field Filter prompts, and a list of prompts with their time, duration, and number of turns" caption="The outline lists each prompt with its time, its duration, and its turns." >}}

- To find a prompt by its text, type into **Filter prompts**.
- To see what happened after a prompt, click the arrow beside it.
- To see only some landmarks, choose a filter:
  - **Needs you** shows finished, interrupted, and failed turns, and errors of the agent.
  - **Errors** shows what failed: turns, single steps, and errors of the agent.
  - **Reports** shows the reports of subagents.

A compaction of the context appears under **All**, below the prompt that it followed.

On a phone and in a narrow tile, the outline opens over the full width of the chat. Tap outside it to close it.

## Jump between headings in a message

A long Markdown message, plan, report, or inline Markdown artifact with two or more headings shows a floating **Show Table of Contents** button at its top right. Click it to open the **Contents** panel, track the active heading as you scroll through that message, and jump directly to any section. Click **Minimize Table of Contents** or press `Escape` to collapse it again.

## Jump with the scroll rail

{{< tip-of-the-day >}}
Move the pointer onto the right edge of a long chat to see the prompts and results near that place, and click one to jump.
{{< /tip-of-the-day >}}

The scroll rail is the right edge of a chat that is longer than the tile. LeapMux hides the rail while the chat does not move. It appears when you scroll the chat, or when you move the pointer onto the right edge. The rail shows the whole chat with small marks:

| Mark | What it shows |
| --- | --- |
| Squares on the right (teal) | Your prompts and your answers. |
| Squares on the left | Turns that finished (green), that were interrupted (amber), or that failed (red), and errors of the agent (red). |
| Shade in the middle | Other events, such as reports of subagents and failed steps. |
| Short line | A new day starts here. |
| Teal line with a dot | The place where you stopped reading. |
| Gray block | The part of the chat that is on the screen. |

{{< screenshot src="transcript-scroll-rail-lens" alt="A long chat with marks along its right edge, and a list beside the pointer that shows two prompts and two finished turns with their times" caption="A list of the landmarks near the pointer opens beside the scroll rail." >}}

With a mouse:

1. Move the pointer onto the right edge of the chat. The scroll rail appears, and a list shows the landmarks near the pointer.
2. Click a row of the list to jump there. While the pointer is on the list, the scroll wheel moves through it one row at a time.

On a touch screen, or with the mouse button held down:

1. On a touch screen, scroll the chat a little. The scroll rail then appears for about one second.
2. Press the rail, and move up or down. The chat does not move yet.
3. When many landmarks are close together, move sideways away from the rail. The list then shows **Fine steps**, and each movement goes a shorter way.
4. Release to jump to the selected row. To stay where you are, release on **Stay here**.

Drag the gray block to scroll as with a normal scroll bar.

## Continue where you stopped reading

{{< tip-of-the-day >}}
When you return to a chat after 10 minutes or more, click New since in the header to jump to the first message that you did not see.
{{< /tip-of-the-day >}}

LeapMux remembers how far you read in each agent tab. When you come back after 10 minutes or more, and new messages arrived, the header shows **New since** with the time. Click it to jump to the first new message. The **×** beside it removes the mark.

{{< screenshot src="transcript-read-position" alt="A chat with a button in the header that shows New since and a time, a teal line on the scroll rail, and a divider with the same text above the first new prompt" caption="The same mark is in the header, in the chat, and on the scroll rail." >}}

A line with the same text divides the old messages from the new ones in the chat and in the outline. An archived workspace does not show these marks.

## Use the command line

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) lists the same landmarks for a script. [`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) searches the text of the chats.

## Related

- [Chat with an Agent](/docs/agents/chat/): tool calls, images, and subagents in the chat.
- [Artifacts](/docs/workspace/artifacts/): go from a saved artifact back to its message.
- [Tabs That Need You](/docs/workspace/attention/): find the agent that waits in any workspace.
