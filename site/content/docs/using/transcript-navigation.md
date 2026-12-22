---
title: "Transcript Navigation"
description: "Navigate long coding-agent transcripts with the two-lane scroll rail, clickable hover and scrub lens, searchable outline, keyboard shortcuts, and New since catch-up markers."
type: docs
weight: 3
---

Long coding-agent sessions can accumulate dozens of prompts, tool calls, diffs, and errors. LeapMux indexes transcript landmarks on the Worker across the entire session history — including older rows not yet loaded into the browser — so every navigation surface covers the full conversation from the first message.

{{< video-clip src="transcript-navigation" alt="Animated walkthrough of hovering the two-lane scroll rail to open the landmark lens, wheel-stepping across landmarks, clicking a row to jump, stepping between prompts with the episode header previous and next buttons, opening the docked Outline panel to expand episodes, filter Needs you, and search prompts, and returning with the episode header Back button" caption="Hover the scroll rail to open the landmark lens, step through prompts with the episode header pill, filter or search in the Outline, and jump back with the Back button." >}}

## Reading the scroll rail

{{< tip-of-the-day >}}
Scan the two-lane scroll rail quickly: agent events sit on the left lane and your prompts on the right.
{{< /tip-of-the-day >}}

Each overflowing agent tab shows a compact **scroll rail** along the right edge of the transcript. The rail fades out while idle and lights up as you scroll or move the pointer over it.

{{< screenshot src="transcript-scroll-rail-lens" alt="LeapMux chat pane showing the episode header, lit two-lane scroll rail on the right edge, and the floating landmark lens previewing earlier prompts and finished turns with timestamps" caption="The two-lane scroll rail mirrors the transcript: agent events appear on the left lane and your prompts appear on the right lane; hovering opens the landmark lens." >}}

| Visual element | What it marks |
| --- | --- |
| **Left lane** (semantic squares) | Agent events that need your attention, mirroring left-aligned agent rows: finished turns (green), interrupted turns (amber), and failed turns or agent errors (red). |
| **Right lane** (teal squares) | Your prompts and your answers to permission or question prompts, mirroring right-aligned user bubbles. |
| **Center density band** | Ambient shading for continued turns, subagent reports, compactions, and failed tool rows. |
| **Shaded thumb** | Your current viewport position within the full transcript. |
| **Teal horizontal line with dot** | Your last read position when new messages arrived while you were away (see [Catching up after time away](#catching-up-after-time-away-new-since)). |

## Jumping from the rail

{{< tip-of-the-day >}}
Press and scrub the scroll rail, then slide sideways for Fine steps to pick between dense transcript landmarks.
{{< /tip-of-the-day >}}

You can jump to any landmark without losing track of where you are in the transcript.

### Hover and click (mouse and trackpad)

{{< tip-of-the-day >}}
Hover the scroll rail to open the landmark lens, glide onto it, and turn the scroll wheel to step landmarks.
{{< /tip-of-the-day >}}

1. Move the pointer onto the scroll rail to open the floating **landmark lens** beside the cursor. The lens previews nearby landmarks with icons, short labels, and timestamps.
2. Glide straight onto the lens card — a brief hover bridge keeps the card open as you cross the gutter — and click any row to jump directly to it.
3. While the pointer is inside the lens, turn the scroll wheel to step one landmark per notch. The lens stays anchored while the rail caret tracks each step; click the highlighted row when you reach your target.

### Press and scrub (mouse and touch)

1. Press and hold anywhere on the rail track to open the lens without moving the transcript underneath.
2. Drag vertically along the rail to preview landmarks, then release to jump to the highlighted target.
3. For dense transcripts, slide horizontally away from the rail for **fine steps**: the lens lists every landmark and slows pointer movement automatically based on mark density so you can pick between closely packed rows.
4. On a mouse or trackpad, you can also turn the scroll wheel while holding a track press to step one landmark at a time, then release to commit the jump.
5. To cancel without jumping, drag back onto the viewport thumb (**Stay here**) and release.

{{< screenshot src="transcript-scroll-rail-scrub" alt="Cropped view of the LeapMux scroll rail during an active press-and-scrub showing the rail caret and the floating landmark lens in Fine steps mode" caption="Sliding horizontally away from the scroll rail while scrubbing engages Fine steps mode, pinning the rail caret and slowing movement through dense landmarks." >}}

### Dragging the thumb

Press and drag the shaded viewport thumb directly to scroll continuously to any position, independent of landmark marks.

## Episode header and Outline

{{< tip-of-the-day >}}
Click the episode header (or press [[cmd:chat.toggleOutline]]) to search prompts and filter by Needs you or Errors.
{{< /tip-of-the-day >}}

Once a conversation has at least one landmark, an **episode header** appears above the transcript. It displays the prompt that owns the rows currently in view, the turn progress (`turn N of M` for multi-turn episodes), and the timestamp.

On scrollable transcripts, a split navigation pill (`↩` | `↑` | `↓`) sits on the right side of the episode header, aligned directly with the docked Outline panel and landmark lens:

- **`↩` (Go Back in Chat):** Highlights in teal after any landmark jump. Click it (or press `⌥⌘B` / `Ctrl+Alt+B`) to return to your previous scroll position.
- **`↑` / `↓` (Previous / Next prompt):** Hop one prompt at a time; `↑` disables at the first prompt, and after the last prompt `↓` switches to **Jump to bottom** until you reach the bottom of the transcript. Tooltips show your active bindings. On touch screens, the pill scales up to `30×28px` targets inside a `38px` header bar.

{{< screenshot src="transcript-outline-panel" alt="LeapMux chat pane with the docked Outline panel open on the right showing prompt count, All, Needs you, Errors, and Reports filter tabs, prompt search input, an expanded episode with its nested turn entry, and the aligned episode header Back, Previous prompt, and Next prompt pill" caption="The Outline groups landmarks by prompt with filters, live prompt search, and expandable episode entries, aligned directly beneath the episode header Back and prompt-step pill." >}}

Click the episode header — or press `⌥⌘O` / `Ctrl+Alt+O` — to open the **Outline** (sorted newest first):

- **Filter tabs:** Switch between **All** (episodes grouped by prompt), **Needs you** (finished turns waiting for you, interrupted turns, failed turns, and agent errors), **Errors**, and **Reports** (subagent reports and compactions).
- **Prompt search:** Type in **Filter prompts** to narrow episodes by prompt text across the full session history.
- **Expandable episodes:** Under **All**, click the chevron beside any episode to inspect its individual turns, errors, subagent reports, and compactions along a vertical tree guide.

{{< screenshot src="transcript-outline-filtered" alt="Cropped view of the docked Outline panel filtered to Needs you showing newest-first finished, interrupted, and failed turns aligned beneath the episode header Back and prompt-step pill" caption="Filtering the Outline to Needs you narrows a long transcript to finished, interrupted, and failed turns in newest-first order." >}}

### Touch and mobile layout

On narrow panes and phones, the episode header scales its `[ ↩ | ↑ | ↓ ]` pill to `30×28px` touch targets inside a `38px` bar — matching the mobile tab bar chip height and the **New since** pill while leaving room for the prompt label.

{{< screenshot src="transcript-header-mobile" alt="Cropped mobile view showing the 38px touch episode header with the teal Back button and 30×28px Previous and Next prompt buttons above a scrolled transcript and lit scroll rail" caption="On touch screens, the episode header pill uses 30×28px targets with an active teal Back button after jumping to an earlier turn." >}}

Tapping the episode header drops the full-width **Outline** straight down beneath the header over a translucent backdrop scrim. Tap the scrim (or the header again) to close, or tap any episode to jump and dismiss the sheet automatically.

{{< screenshot src="transcript-outline-mobile" alt="Mobile view of LeapMux with the full-width Outline sheet dropped down directly below the episode header over a translucent backdrop scrim, listing prompts newest first" caption="On phones and narrow panes, the Outline drops down flush beneath the episode header over a tappable scrim." >}}

## Keyboard stepping and Back

{{< tip-of-the-day >}}
Step to the next error with [[cmd:chat.nextError]] and return to where you jumped with [[cmd:chat.navigateBack]].
{{< /tip-of-the-day >}}

Every landmark jump records your previous viewport position and activates the teal **`↩`** Back button inside the episode header's `[ ↩ | ↑ | ↓ ]` pill. Click **`↩`** (or press `⌥⌘B` / `Ctrl+Alt+B`) to return immediately to where you were reading.

| Action | macOS | Windows / Linux |
| --- | --- | --- |
| Previous prompt | `⌥⌘↑` | `Ctrl+Alt+↑` |
| Next prompt | `⌥⌘↓` | `Ctrl+Alt+↓` |
| Previous landmark that needs you | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` |
| Next landmark that needs you | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` |
| Next error (wraps around) | `⌥⌘E` | `Ctrl+Alt+E` |
| Toggle Chat Outline | `⌥⌘O` | `Ctrl+Alt+O` |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` |

The `[ ↩ | ↑ | ↓ ]` pill in the episode header invokes **Go Back in Chat**, **Previous prompt**, and **Next prompt** across both desktop and touch screens, showing active bindings in each button's tooltip. See [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/#chat--input-queue) to remap these bindings (including Windows `AltGr` keyboard notes).

## Catching up after time away ("New since")

{{< tip-of-the-day >}}
After 10+ minutes away, click the episode header’s New since pill to jump straight to the first unread message.
{{< /tip-of-the-day >}}

The Worker tracks how far you have read in each agent tab. When you return to a tab after 10 minutes or more away and new messages have arrived, LeapMux shows three linked markers:

{{< screenshot src="transcript-read-position" alt="LeapMux chat pane showing the New since split pill in the episode header, a teal horizontal read-position line with a leading dot on the scroll rail, and a full-bleed inline New since divider above the first unread prompt" caption="Returning after 10 minutes with unread messages shows the New since pill in the episode header, a teal read line on the scroll rail, and an inline divider above the first unread row." >}}

- **Episode header pill:** A **New since** split pill shows the time of your last read position. Click the pill to jump directly to the first unread row, or click its `×` button to clear the marker.
- **Scroll rail line:** A teal horizontal line with a leading dot marks the unread boundary on the rail.
- **Inline divider:** A full-bleed **New since** divider separates older read messages from newly arrived turns in the transcript and in the Outline.

Archived workspaces do not track or display read-position markers.

## Inspecting landmarks from the CLI

{{< tip-of-the-day >}}
Query an agent’s Worker-indexed prompts, turns, and errors from scripts with `leapmux agent landmarks`.
{{< /tip-of-the-day >}}

To find the message behind a saved artifact, open its tab and select **Message** (tooltip: **Back to Message**). See [Interactive Artifacts](/docs/using/interactive-artifacts/) for revision links and quoting a selection into Chat.

You can query the same Worker-indexed landmark list from scripts or agent workflows with `leapmux agent landmarks`. See [Control Command Reference — Agents](/docs/reference/commands/agents/#leapmux-agent-landmarks) for all flags and JSON output fields.
