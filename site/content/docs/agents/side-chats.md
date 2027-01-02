---
title: "Ask in a Side Chat"
description: "Ask a coding agent a question beside its conversation, see how it found the answer, choose the model that answers, and find the question again."
type: docs
weight: 3
---

A side chat answers a question without a change to the conversation. The agent continues its turn, and your question and the answer stay out of its chat history and its input queue.

## Ask a question

1. Select something that you do not understand: text in a chat, lines of a file or a diff, a part of an artifact, or output in a terminal.
2. Click **Ask in Side Chat…** in the small toolbar that appears. A card opens above or below the selected text, where it has enough room. In a file or a diff, the card opens below the selected lines.
3. Write your question, and click **Ask**. Below the answer, you can ask a follow-up.

{{< screenshot src="side-chat-selection" alt="Selected text in the answer of an agent. The label of the last button in the small toolbar above it says Ask in Side Chat and gives the name of the agent." >}}

To ask about the work of an agent without a selection, type `/btw <question>` in its composer and send it, or click **/btw** below the composer. The card then opens above the composer. The menu of a message, the menu of a session goal, and the box of a [picked page element](/docs/workspace/browser/#ask-about-an-element) also have **Ask in Side Chat…**.

On a [Computer tab](/docs/workspace/computer/#ask-about-an-element), use **Point & Ask** to click an element or select a region. Click **Ask in Side Chat…** to open the card beside it. The card includes your note and the description of the element or the recognized text of the region. A side chat receives no picture. It cannot take control, capture the screen, or record the desktop, even when the agent has control.

{{< screenshot src="side-chat" alt="A side chat above the composer of an agent. It shows the question, the answer, and the buttons to copy the answer and to paste it into the chat, while the agent works." >}}

## Read the answer

Below each answer, you find these buttons:

- **Copy** puts the answer on your clipboard.
- **Paste into Chat** adds the answer to your draft message in the composer.
- **Add as Comment** starts a [draft comment](/docs/guides/review-a-change/) on the text that you selected. You can change the comment before you save it. A side chat without a selection, such as one from `/btw`, does not have this button.

While the side chat works, the card shows what it does now, such as the file that it reads. A button above the answer gives the number of steps, such as **3 steps**. Click it to see the thoughts, the remarks, and each file that the side chat read. After very many steps, the Worker saves no more of them, and the card tells you so. The steps stay with the side chat for as long as the answer. The buttons below the answer use only the answer.

{{< screenshot src="side-chat-steps" alt="A floating side chat above the message that it quotes. Its open steps show a thought, a remark, and a file that the side chat read. The answer is below the steps, and the card covers neither the message nor the composer." >}}

A click outside the card does not close it. A reload of the page closes every card, and a new `/btw` replaces the card above the composer. You find these side chats again in the **Side Chats** tab. To open the side chat of a card there, click **Open in Side Chats** in the title of the card. A floating card then closes, and the tab keeps the text that you did not send.

Drag the title of a floating card to move it, or an edge or a corner to resize it. Scroll with the mouse wheel on the title to make the card transparent, down to 20% opacity.

The answer continues when you close the card, switch tabs, or reload the page. The answer stops when LeapMux stops on the machine of the agent, or when LeapMux deletes the folder of the agent, such as its worktree. Click **Retry** to ask the question again. LeapMux Desktop [asks before it quits](/docs/machines/keep-agents-running/#the-window-the-app-and-the-computer) while a side chat still answers.

## Find a side chat again

Click the arrow beside the buttons for a new tab in the tab bar, and choose **Side Chats**. The tab lists the side chats of this workspace from all online Workers, with the newest question first. To see the side chats of every workspace, choose **All**. Select a side chat to read it, to ask a follow-up, or to delete it. **Show in File**, **Show in Chat**, **Show Artifact**, or **Show Terminal** goes to the place that the question is about.

{{< screenshot src="side-chats-tab" alt="The Side Chats tab. The list on the left shows four questions: one about lines of a file, one about a chat message, one about terminal output, and one asked with /btw. The right side shows the conversation about the file, the Show in File button, and the field for a follow-up." >}}

The Worker keeps a side chat for 30 days after its last question, and then deletes it. An open card in a file shows in each view that includes the version of its lines, for example in a diff and in the file on disk. In a view without that version, the bar below the file shows **1 side chat in another version**. Click **Show** there to go to the card. When the lines of a card no longer hold the text that you selected, for example after an edit by the agent, the card stays at its line and shows **Anchor moved** and the selected text.

## Who answers

LeapMux starts a separate, read-only session for each question, and your agent does not notice it. **About:** in the card shows the agent that the question is about. Above a composer, it is always the agent of that composer. The session works in the folder of that agent and gets its recent messages. When you selected text, it also gets the text and the lines around it. It uses the strongest read-only setting that exists for it, and the Worker denies every approval prompt of it.

The two menus beside **About:** choose the model and the effort of the session. A new side chat starts with the settings of your agent, and a follow-up starts with those of the last answer. The model can also come from another coding agent, such as Codex for a question about a Claude Code agent. The question then uses the plan or the credit of that coding agent. The line below each answer shows the model and the effort that it used. The settings of your agent never change.

{{< screenshot src="side-chat-models" alt="The model menu in a side chat. It lists the coding agents. Below Claude Code, it shows the models, with a check mark beside Sonnet." >}}

- You can choose another agent in **About:**. A follow-up needs an agent on the Worker that keeps the side chat.
- An agent on another Worker than the file gets the selected text, but not the lines around it.
- Hermes cannot answer, because it runs in a shared gateway and not in a session of its own. For a question about a Hermes agent, the app chooses another coding agent on the same machine. On the command line, choose one with `--provider`.
- One side chat can have at most 50 questions, and one Worker answers at most four questions at the same time.

On the command line, the Worker owner can run `leapmux agent btw <agent> "<question>"`. `--provider`, `--model`, and `--effort` choose the coding agent, the model, and the effort for the answer.

## Related

- [Chat with an Agent](/docs/agents/chat/): send messages and files, and read what the agent does.
- [Review a Change and Send Comments](/docs/guides/review-a-change/): read a diff and send your notes to the agent.
