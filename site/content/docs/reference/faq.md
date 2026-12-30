---
title: "FAQ"
description: "Short answers to common questions about LeapMux: cost, subscriptions, telemetry, supported computers and agents, worktrees, phones, other machines, and data."
type: docs
weight: 5
---

This page gives short answers to common questions. Each answer links to the page with the details.

## Cost, license, and privacy

### Does LeapMux use my Claude or ChatGPT subscription?

Yes. LeapMux runs the agent program that you installed and signed in to, so a subscription or an API key works as before. LeapMux itself has no subscription and sells no tokens. [Start an Agent](/docs/agents/start-an-agent/) shows what you need.

### Is LeapMux free, and what is its license?

LeapMux is free, also for work inside your company. Its license, FSL-1.1-ALv2, is source-available and not open source. You may not offer LeapMux to others in a commercial product that competes with it. Each version becomes Apache 2.0 after two years. [Legal](/docs/reference/legal/) explains the license.

### Does LeapMux send telemetry?

No. The software sends no usage reports, no analytics, and no crash reports to the project. [Privacy](/privacy/) lists the few requests that some features make to other companies.

### Can the Hub read my code or my chats?

The Hub is the server that passes the messages between your app and the machine of the agent. A Hub that only observes these messages cannot read them, because they are end-to-end encrypted. A Hub that somebody took over can act as you, and the [Trust Model](/docs/security/trust-model/) explains why.

## Install and set up

### Do I need a server?

No. LeapMux Desktop runs everything on one computer. A server helps when several people use LeapMux, or when you must use a machine without SSH access while your own computer is off: see [Choose a Setup](/docs/getting-started/choose-a-setup/).

### Which computers can run LeapMux?

LeapMux runs on Macs with Apple silicon, on Windows, and on Linux. There is no download for a Mac with an Intel processor. [Install LeapMux](/docs/getting-started/installation/) lists the systems and the processors.

### Should I use the desktop app or a browser?

Both show the same interface. The desktop app needs no sign-in on your own computer, and a browser works on any device. If somebody else runs your Hub, the desktop app is safer, because [it runs no code from that Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

### How does LeapMux compare with tmux and other tools?

`tmux` shows the terminal of each agent. LeapMux shows a chat with the diff of each edit, and it can give each agent its own Git worktree. [Compare](/compare/) covers six tools, and states when each one is the better choice.

### Which coding agents work with LeapMux?

LeapMux has a chat view for {{< agent-provider-count >}} agents. Any other agent runs in a terminal tab. The [Agent Feature Matrix](/docs/reference/agent-feature-matrix/) shows which features work for each agent.

{{< agent-logos >}}

### How do I install an agent and sign in?

Install the program of the agent on the machine that runs it. Start it once in a terminal, and sign in there; LeapMux uses that sign-in. [Supported agents](/agents/) has a page for each agent.

### Why does my agent not appear in the launcher?

LeapMux did not find the program of the agent on the machine that you selected. Check that its command, such as `claude`, works in a new terminal there (on Windows, in PowerShell and not in WSL), and then click the refresh button beside the search field of the agent list. [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) explains the other causes.

### Where do I put an API key or another environment variable?

Put it in the startup file of your shell, such as `~/.zshrc`, on the machine that runs the agent. LeapMux starts each agent through your shell, so a new agent gets the variable, and a running agent gets it after **Restart Agent…**. If it does not, see [Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent).

### Can I use two accounts or another API endpoint for one agent?

LeapMux has no setting for this, because each agent uses the account and the endpoint of its own program. Set another endpoint in the configuration of that program, or with a variable in the startup file of your shell. For a second account at the same time, run the agent on a [second machine](/docs/machines/ssh-hosts/).

### How do I update or remove LeapMux?

LeapMux Desktop does not update itself. Install the new version over the old one, or run `brew upgrade` if you installed it with Homebrew. [Install LeapMux](/docs/getting-started/installation/) has the steps for each system, also for the removal.

## Work with agents

### What can an agent do without asking me?

It depends on the agent and on its mode, which the launcher shows before you start. LeapMux never turns approvals off by itself, but some agents, such as Pi, have no approvals. [Permissions and Approvals](/docs/agents/permissions/) explains the modes.

### Do my agents overwrite each other's files?

They can, when they work in the same folder. Choose **Create New Worktree** in the launcher to give an agent its own files and its own branch. [Worktrees and Branches](/docs/workspace/worktrees-and-branches/) shows how.

### Why does my new worktree have no `.env` and no `node_modules`?

A new worktree holds only the files that you committed, and LeapMux does not copy the ignored ones. Ask the agent to copy `.env` and to install the dependencies first. [Prepare a new worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) has a message that you can paste.

### How do I send comments on a change to the agent?

Open the diff, select the lines, click **Comment**, and write your comment. One button sends all your comments to the agent. [Review a Change and Send Comments](/docs/guides/review-a-change/) shows each step.

### How do I show the agent a broken button?

Open the page in a browser tab of LeapMux, point at the button, and send it to the agent with a note. [Point at a Page Element to Fix It](/docs/guides/fix-a-page-element/) shows each step.

### How do I open a pull request?

LeapMux has no pull request feature. Ask the agent to open it, or run a tool such as `gh pr create` in a terminal tab. [Review a Change and Send Comments](/docs/guides/review-a-change/) shows the way from the diff to the pull request.

### How do I know that an agent needs me?

The left sidebar lists each tab that waits for you, and `⇧⌘A` / `Ctrl+Shift+A` takes you to the next one. LeapMux also plays a sound when an agent finishes or asks you something. It sends no push message to a phone. See [Tabs That Need You](/docs/workspace/attention/).

### How do I remove old worktrees that fill my disk?

In a LeapMux terminal, `leapmux worktree list` prints the worktrees of a repository, and `leapmux worktree remove <path>` deletes one together with its branch. The command refuses to delete uncommitted changes, and commits that exist nowhere else. [Clean up old worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees) shows how to do it in the app.

## Other devices, machines, and people

### Do my agents keep running when I close LeapMux or when my laptop sleeps?

When you close the window of LeapMux Desktop, its agents stop, unless you turn on **Tray icon** (**Menu bar icon** on a Mac). When the computer that runs an agent sleeps, the agent waits until it wakes. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) covers every case.

### What comes back after I restart the computer?

{{< tip-of-the-day >}}
After a restart, press `Enter` in a terminal tab that ended. A new shell starts in the same folder, and the old output stays above it.
{{< /tip-of-the-day >}}

Your workspaces, tabs, and chats come back, and each agent continues its conversation. A shell and the programs in it end with the restart, but the tab keeps the last screen. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) has the details.

### Can I use LeapMux from my phone?

Yes, in the web browser of the phone. The phone must be able to reach the computer that runs LeapMux, and you set a password first. [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/) has the steps.

### Can I use a machine behind NAT or a firewall?

Yes. The machine connects out to a Hub that you host, so you open no port on it. [Add a Machine without SSH Access](/docs/machines/outbound-worker/) has the steps.

### Can other people use my LeapMux?

LeapMux Desktop and `leapmux up` have one account, for one person. For several people, run a Hub and create an account for each of them. They cannot see the workspaces of each other: see [Host a Hub on Your Server](/docs/guides/host-a-hub/).

## Data and problems

### Where does LeapMux keep my data?

On your own machines, in `~/.local/share/leapmux` on macOS and Linux, and in `%LOCALAPPDATA%\leapmux\data` on Windows. The machine that runs your agents holds the chats and the terminal output. [Encryption and Data](/docs/security/encryption-and-data/) lists what is where.

### Is LeapMux ready for daily work?

LeapMux is pre-release software, and a new version can change commands and settings. Back up your data before you update. [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) shows how.

### What do I do when something does not work?

Look for the symptom in [Troubleshooting](/docs/troubleshooting/), which also says where the logs are. If the page does not help, report the bug in [GitHub Issues](https://github.com/leapmux/leapmux/issues), or ask a question in [GitHub Discussions](https://github.com/leapmux/leapmux/discussions).
