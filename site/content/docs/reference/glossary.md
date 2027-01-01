---
title: "Glossary"
description: "What the words in LeapMux and its documentation mean, from agent to worktree. Each entry has a short definition and a link to the page that explains it."
type: docs
weight: 6
---

This page defines the words that LeapMux and its documentation use. Each entry links to the page with the details.

## A

### Active client

The one window or browser tab that you used last, on any of your devices. Only the active client plays the sound when an agent finishes a turn. See [Hear when a turn ends](/docs/workspace/attention/#hear-when-a-turn-ends).

### Agent

A program that writes code and runs commands for you, such as Claude Code or Codex. LeapMux runs {{< agent-provider-count >}} different agents, each in its own agent tab, and uses the command that you installed on the machine. See [Chat with an Agent](/docs/agents/chat/).

### Agent Skill

A file of instructions that teaches an agent one task, such as how to split work over several agents. LeapMux includes a set of Agent Skills. See [Agent Skills](/docs/cli/agent-skills/).

### App

A program that asks for access to your LeapMux account, such as the `leapmux` command or a tool that you wrote. You allow or refuse its permissions on a [consent page](#consent-page). See [Account and Connected Apps](/docs/preferences/account/).

### App registration

The entry on a Hub that describes an [app](#app): its name, the addresses to which it may return, and the permissions that it may ask for. An app of your own is visible only to you, and a Hub-wide app of an administrator is visible to everybody. See [App Authorization](/docs/self-hosting/app-authorization/).

### Approval prompt

The message above the composer in which an agent asks whether it may do something, such as run a command. The agent waits until you answer. See [Permissions and Approvals](/docs/agents/permissions/#answer-an-approval-prompt).

### Artifact

A document that an agent or a script saves in LeapMux, such as a report, a diagram, a table, an image, or a web page. Each change makes a new version. See [Artifacts](/docs/workspace/artifacts/).

### Artifact group

A folder of related [artifacts](#artifact), such as the screenshots and the report of one test run. It can hold subgroups, and each artifact in it keeps its own versions. See [Artifact Groups](/docs/workspace/artifact-groups/).

### Automation

A recurring task on one of your Workers that starts a coding agent on a schedule or when a check command fails. Each Automation has its own workspace and keeps a list of its runs. See [Automations](/docs/automations/).

## B

### Branch prefix

The fixed start of the branch names that an [Automation](#automation) generates for each run when using **Create New Worktree** or **Create New Branch**, such as `automation/ci`. See [Create an Automation](/docs/automations/create-an-automation/).

### Browser tab

A tab that shows a web page. The browser runs on one of your machines, so the page can come from the `localhost` of that machine, and both you and an agent can use it. See [Browser Tabs](/docs/workspace/browser/).

## C

### Channel

The encrypted connection between your app and one Worker. The Hub passes its data on but cannot read it. See [Cryptography](/docs/security/cryptography/).

### Checkout

A directory with a working copy of a Git repository. It is either the main checkout, which `git clone` made, or a linked [worktree](#worktree). See [Worktrees and Branches](/docs/workspace/worktrees-and-branches/).

### Child tab

A tab that belongs to another tab, for example a second agent that the first agent opened. The sidebar shows it below its parent, and closing the parent also closes the child. See [Open a Tab](/docs/workspace/open-a-tab/#open-a-child-tab).

### Composer

The message box below a chat, with its **+** menu, its **Send** button, and the status bar. See [Chat with an Agent](/docs/agents/chat/).

### Condition

An optional **Only if** shell command on an [Automation](#automation) that runs before each scheduled or check-triggered run. Exit code `0` allows the run, `1` skips it, and `2` or higher is an error. See [Checks and Conditions](/docs/automations/checks/).

### Connected app

An [app](#app) that you allowed to use your account. It holds a separate credential for each machine on which it runs, so you can end the access of one machine alone. See [Account and Connected Apps](/docs/preferences/account/#connected-apps).

### Consent page

The page on which your Hub shows what an [app](#app) asks for, with the buttons **Deny** and **Allow**. See [Account and Connected Apps](/docs/preferences/account/#decide-whether-to-allow-an-app).

## D

### Delegation token

The credential with which the `leapmux` command works in the tabs of a Worker without a sign-in. The Worker holds one for all its agents and terminals. It acts as you on all your Workers and workspaces, but it cannot change your account or administer the Hub or a Worker. It ends when the last agent or terminal on the Worker closes. See [Sign-in and Elevation](/docs/security/authentication/).

### Distributed mode

The way to run LeapMux with a Hub on one computer and Workers on others. The opposite is [solo mode](#solo-mode). See [Choose a Setup](/docs/getting-started/choose-a-setup/).

### Draft

A new tab that you did not start yet. LeapMux keeps its text and its choices in this browser, for up to 30 days. See [Open a Tab](/docs/workspace/open-a-tab/#drafts).

## E

### Effort

The setting for how much an agent thinks before it acts. The possible levels depend on the model. See [Chat with an Agent](/docs/agents/chat/#effort).

### Elevation

The {{< duration elevation-window >}} after you confirm your identity, in which LeapMux allows sensitive changes such as a new password. You confirm with your password or your passkey. An account that has neither signs in again at its linked provider. The confirmation is also called a step-up. See [Sign-in and Elevation](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

### End-to-end encryption

Encryption from your app to your Worker, so that the Hub between them cannot read your chats, terminals, and files. It uses algorithms that also resist quantum computers. See [Trust Model](/docs/security/trust-model/).

### Event

A schedule or a check command under **Starts on** that starts a [run](#run) of an [Automation](#automation). Several events on one Automation act as OR. See [Create an Automation](/docs/automations/create-an-automation/).

## F

### Floating window

A window inside LeapMux that lies over the tiles and that you can move and resize. It holds tabs and can have its own tiles. See [Tiles and Floating Windows](/docs/workspace/layout/#float-a-tab-above-the-tiles).

### Frontend

The part of LeapMux that you see: the web page in your browser, or the window of LeapMux Desktop. See [How LeapMux Works](/docs/getting-started/how-it-works/).

## G

### Gateway Worker

The Worker that opens the SSH connection to another machine. It uses the SSH keys and the SSH configuration of its own computer. See [Add a Machine over SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

### Git mode

The choice in the launcher that decides where a new tab works: in the folder that you selected, on another branch, or in a [worktree](#worktree). **Use Current State** is the default. See [Worktrees and Branches](/docs/workspace/worktrees-and-branches/#the-five-git-modes).

### Grid

A tile that is divided into rows and columns, up to 20 by 20. See [Tiles and Floating Windows](/docs/workspace/layout/#make-a-grid).

## H

### Hub

The server that connects your browsers with your Workers. It holds the accounts, the workspaces, and the layout. It sees your chats, your files, the titles of your workspaces, and the shared memory only in encrypted form. See [How LeapMux Works](/docs/getting-started/how-it-works/).

## I

### Input queue

The list of messages that wait for an agent. You can change their order, edit them, schedule them, and pause the queue. See [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/).

## L

### Landmark

A place in a chat to which you can jump, such as one of your messages, an error, or the end of a turn. See [Find a Place in a Long Chat](/docs/agents/transcript-navigation/).

### Launch defaults

Your account-wide starting agent, model, effort, and permission settings in **Preferences → Agents** for new agent tabs, agents opened by other agents, and new Automations. See [Launch defaults](/docs/agents/permissions/#launch-defaults).

### Launcher

The form that opens an agent, a terminal, or a browser tab. You choose the machine, the folder, and the options in it. See [Start an Agent](/docs/agents/start-an-agent/).

### `leapmux` command

The command line of LeapMux. It does in a shell what you do in the app, and `lmx` is its short name. A tab in LeapMux already has it, except with the `.AppImage` file of LeapMux Desktop. See [Use the Command Line](/docs/cli/cli-guide/).

### LeapMux Desktop

The app for macOS, Windows, and Linux. It can run everything on your computer, or connect to a Hub on another computer. See [Install LeapMux](/docs/getting-started/installation/).

### Local Worker

The Worker that LeapMux Desktop can run on your computer while you use a remote Hub. You turn it on with **Run local Worker on this device**. See [Preferences](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub).

## N

### Network Worker

A second Worker whose network a browser tab uses, while the browser itself runs on another Worker. See [Browser Tabs](/docs/workspace/browser/#use-the-network-of-another-machine).

## P

### Permission

One thing that an [app](#app) may do with your account, such as `file:read` or `terminal:write`. The technical word is scope. A permission never gives an app more rights than you have. See [App Authorization](/docs/self-hosting/app-authorization/#permissions).

### Permission mode

The setting of an agent that decides when it asks you before it acts. Each agent has its own modes. See [Permissions and Approvals](/docs/agents/permissions/).

### Permission preset

A choice that sets all the permission settings of an agent in one step, whatever the agent calls them. Examples are **Smart permissions** and **Bypass permissions**. See [Permissions and Approvals](/docs/agents/permissions/).

### Pin

A mark that keeps something in place. A pinned tab stays at the front of its list, and you cannot close it before you unpin it: see [Tabs](/docs/workspace/tabs/#pin-a-tab). A pinned workspace stands above the other workspaces: see [Workspaces](/docs/workspace/workspaces/#find-your-way-in-the-sidebar). A pinned checkout stays in the sidebar after its last tab closes: see [Workspaces](/docs/workspace/workspaces/#pin-a-repository-or-a-folder). A pinned key is the key of a Worker that your device trusts: see [Your Machines (Workers)](/docs/machines/workers/).

### Primary folder

The folder in which an agent starts, when you give it more than one. The Git mode applies to this folder only. See [Start an Agent](/docs/agents/start-an-agent/#give-the-agent-more-folders).

### Provider

The kind of an agent, such as Claude Code or Codex. A sign-in provider is something else: a service such as GitHub, with whose account you sign in to a Hub. See the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/) and [Sign-in Providers](/docs/self-hosting/sign-in-providers/).

### PTY

A pseudo-terminal, the part of the operating system that lets a program such as LeapMux run a real shell. Each terminal tab uses one. See [Terminals](/docs/workspace/terminals/).

## Q

### Quake terminal

A shell that you open and close over any tab with ``⌃` `` / ``Ctrl+` ``. All tabs that work in the same folder of a machine share one. See [Terminals](/docs/workspace/terminals/#quake-terminal).

## R

### Random delay

An optional window after the scheduled time of an [Automation](#automation) event during which LeapMux picks a random start moment for each run. See [Spread runs with Start (random delay)](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay).

### Registration key

A key that allows one machine to join a Hub without an approval in the browser. It is for scripts. It works once, and it is valid for {{< duration registration-key-ttl >}}. See [Register from a script](/docs/self-hosting/managing-workers/#register-from-a-script).

### Role

A job that you define for agents, such as "Reviewer", in your account or in `.leapmux/conf/roles.yaml` inside a repository. It holds instructions, an optional **When to use it** description, and an ordered list of agents (program, model, effort, permissions, options, machines, and operating systems). Account roles also have role-level shared memory; repository roles do not. See [Give an agent a role](/docs/workspace/shared-memory/#give-an-agent-a-role).

### Run

One execution of an [Automation](#automation), including its main agent tab, any child tabs it opens on the same Worker, and the temporary worktree or scratch folder it creates. See [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/).

## S

### Scratch folder

A new folder that LeapMux creates for an experiment outside a repository. Its files stay on the machine after you close the tab, until you choose to delete the folder. See [Start an Agent](/docs/agents/start-an-agent/#work-without-a-project).

### Scroll rail

The right edge of a long chat, with small marks for the [landmarks](#landmark). See [Find a Place in a Long Chat](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail).

### Service

A program that the operating system starts by itself, when you log in or when the computer starts. LeapMux can run as a service. See [Run as a Service](/docs/self-hosting/services/).

### Session

The saved conversation of an agent. It stays on the machine of the agent, and you can continue it after a restart. See [Restart, Resume, and Fork](/docs/agents/restart-and-fork/).

For your account, a session is the sign-in of one browser or of LeapMux Desktop on one computer. See [Sign out another device](/docs/preferences/account/#sign-out-another-device).

### Shared memory

The facts and the instructions that all your agents read, whatever their vendor. One fact is an entry. Each of your machines holds the complete memory. See [Shared Memory and Roles](/docs/workspace/shared-memory/).

### Side chat

A question to an agent that stays out of its conversation, with the answer and the follow-ups. See [Ask in a side chat](/docs/agents/chat/#ask-in-a-side-chat).

### Snapshot

A saved state at one moment. For worktrees, it is the combined result of several branches that you want to test: see [Verify Parallel Work Before You Merge](/docs/guides/verify-parallel-work/). For a browser tab, it is the text description of the page that an agent reads: see [Let an Agent Use the Browser](/docs/cli/agent-browser/).

### Solo mode

The way to run LeapMux for one person, with the Hub and a Worker together in one program on one computer. LeapMux Desktop and `leapmux up` can both do it. See [Choose a Setup](/docs/getting-started/choose-a-setup/).

### SSH bridge

The connection through which a machine that you added over SSH reaches the Hub. It runs inside the SSH connection, so the machine needs no connection of its own to the Hub. See [SSH Options and Host Keys](/docs/machines/ssh-options/#transport).

### SSH host

A machine that LeapMux reaches over SSH. LeapMux installs its Worker there by itself. See [Add a Machine over SSH](/docs/machines/ssh-hosts/).

### Start screen

The first screen of LeapMux Desktop, on which you choose **Solo** or **Distributed**. See [Install LeapMux](/docs/getting-started/installation/).

### Steer

To send a message into the running turn of an agent, so that the agent reads it before the turn ends. See [Queue, Schedule, and Steer Messages](/docs/agents/input-queue/).

### Subagent

A helper that an agent starts by itself for a part of its work. It runs inside the agent. You can read its chat, and with some agents you can also send it a message. See [Chat with an Agent](/docs/agents/chat/#follow-goals-to-dos-and-subagents).

## T

### Tab

One item in a tile, with one of nine types: Agent, Terminal, Browser, File, Image, Artifact, Artifact Group, Artifacts Library, or Usage. See [Tabs](/docs/workspace/tabs/).

### Tile

One area of the window, with its own tab bar. It shows one tab at a time. You can split a tile into two tiles or into a [grid](#grid). See [Tiles and Floating Windows](/docs/workspace/layout/).

### Trust on first use

The rule that your device trusts the key of a machine at the first connection and refuses a different key later. It is often written as TOFU. LeapMux uses it for Workers, and SSH uses it for SSH hosts. See [Your Machines (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed).

### Tunnel

A connection that lets a program on your computer reach a network service on another machine, such as a database or a development server. See [Reach a Service on Another Machine](/docs/machines/tunnels/).

### Turn

The work of an agent from your message to its last reply. See [Chat with an Agent](/docs/agents/chat/).

## W

### Worker

The program that runs your agents and terminals on a machine. It keeps the chats and reads the files of that machine. See [Your Machines (Workers)](/docs/machines/workers/).

### Working folder

The folder in which an agent or a terminal works. Each tab has its own, so one workspace can use many. See [Open a Tab](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).

### Workspace

A set of tabs for one piece of work, with a title and a layout of its own. Its tabs can use any folder on any of your machines. Your Workers keep its title, and the Hub cannot read it. Your workspaces look the same on each device on which you sign in. See [Workspaces](/docs/workspace/workspaces/).

### Worktree

A second working directory of the same Git repository, with its own branch. With one worktree for each agent, several agents can change the same project without changing the files of each other. See [Worktrees and Branches](/docs/workspace/worktrees-and-branches/).
