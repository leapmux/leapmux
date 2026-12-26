---
title: "How LeapMux Works"
description: "Learn the three parts of LeapMux and the few words that the docs use: Hub, Worker, Frontend, workspace, tile, tab, and checkout, and where your data lives."
type: docs
weight: 4
---

This page explains the parts of LeapMux and the words that the rest of the docs use. You do not need it to start: on one computer, LeapMux runs all the parts for you.

## The three parts

Each LeapMux setup has the same three parts:

- **Frontend:** the app that you see. It is LeapMux Desktop, or a page in your web browser.
- **Worker:** the program that runs your agents and terminals. It runs on the computer that holds your code. One setup can have several Workers, one on each computer.
- **Hub:** the server between them. It signs you in, remembers your workspaces and layouts, and passes messages between the Frontend and the Workers.

```mermaid
flowchart LR
  FE["Frontend (desktop app or browser)"]
  Hub["Hub (sign-in, layouts, relay)"]
  W1["Worker on your laptop (agents, terminals, files)"]
  W2["Worker on a server (agents, terminals, files)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

Where the parts run depends on your setup:

- **Solo mode:** The Hub and one Worker run together on one computer. LeapMux Desktop works this way when you select **Solo**, and so does `leapmux up`. It has one account, for one person.
- **Distributed mode:** The Hub runs on a server, and each computer with code runs its own Worker. Several people can use one Hub.

You can also add more computers to a solo setup. [Choose a Setup](/docs/getting-started/choose-a-setup/) helps you decide.

## What you see in the window

{{< tip-of-the-day >}}
One workspace can hold tabs from several machines. Put an agent on your laptop beside a terminal on a server.
{{< /tip-of-the-day >}}

The window has three columns:

- **Left sidebar:** the sections **Workspaces**, **Archived**, **Workers**, and **Usage**.
- **Center:** the tabs of one workspace, arranged in tiles.
- **Right sidebar:** the sections **Files**, **Artifacts**, **Goals & To-dos**, and **Background tasks** for the tab that you use.

Four words describe how your work is organized:

| Word | What it is | What ends it |
| --- | --- | --- |
| Workspace | The container for one piece of work, with its own tabs and layout. The tabs can use any folder on any machine. | You archive or delete it. |
| Tile | An area of the center with its own tab bar. You split tiles to see several tabs. | You close it, and its tabs can move to another tile. |
| Tab | One agent, terminal, browser page, file, image, or artifact. The usage dashboard and the list of artifacts are tabs too. | You close it. |
| Checkout | A folder with a working copy of a repository: your own folder, or a git worktree. Each agent works in one checkout. | You delete the folder. Closing a tab keeps it, unless you choose to delete the worktree. |

Two more words describe parts of the window. The **launcher** is the form that opens a tab. The **composer** is the message box below a chat.

Agents, terminals, and files belong to one Worker, which you select when you open the tab. You can use them only while that Worker runs and is connected.

A workspace belongs to one account. Other people on the same Hub cannot open it, and no setting shares it.

## Where your data lives

- **On the Worker:** your repositories, the conversations with your agents, the output of your terminals, and your artifacts. Each Worker also holds the titles of all your workspaces and the [shared memory](/docs/workspace/shared-memory/) of your agents.
- **On the Hub:** accounts, layouts, and preferences.
- **In your browser or the desktop app:** a copy of messages that you viewed, and the last titles of your workspaces, so that they open fast.

When you use LeapMux on one computer, all of this stays there. [Encryption and Data](/docs/security/encryption-and-data/) lists every file and how LeapMux protects it.

## What encryption protects

The Frontend and the Worker encrypt everything that they send to each other. The Hub passes the encrypted messages on, so a Hub that only observes cannot read your chats, terminals, or files. It also cannot read the titles of your workspaces and your shared memory, which it passes from one Worker to the others. It still sees names and times, such as your username and the time of each message. The Hub also checks who you are, so encryption does not protect you from a Hub that an attacker controls. [Trust Model](/docs/security/trust-model/) states the exact limits.

## What survives a restart

After a restart of LeapMux, your workspaces, tabs, and conversations come back, and you continue with a new message. LeapMux does not repeat the turn that the restart interrupted. A terminal shows its last screen, but the program in it ended. Press Enter there to start a new shell. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) covers every other case, such as sleep and logout.

## Next steps

- [Choose a Setup](/docs/getting-started/choose-a-setup/): decide where the Hub and the Workers run.
- [Start an Agent](/docs/agents/start-an-agent/): learn each option of the form for a new agent.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): give each agent its own checkout, and push its work.
- [Glossary](/docs/reference/glossary/): look up any other term.
