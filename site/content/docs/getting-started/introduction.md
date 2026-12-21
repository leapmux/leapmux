---
title: "Introduction"
description: "What LeapMux does, when to use it, what it is not, how to pick a starting path, and how this manual is organized."
type: docs
weight: 1
---

A plain terminal works for one or two coding agents. At three or four — one refactoring, one writing tests, and one chasing a build failure — shell tabs break down. Agents overwrite each other's files, you lose track of which tab owns which branch, and a reboot forces you to rebuild your layout and resume each session by hand.

LeapMux solves that problem. It runs {{< agent-provider-count >}} coding-agent command-line interfaces (CLIs) — including Claude Code, Codex, OpenCode, GitHub Copilot, and Grok Build — alongside full pseudo-terminal (PTY) shells and a git-aware file browser. Each agent runs in its own linked git worktree and branch, sessions persist across restarts, layouts sync across your devices, and traffic between your app and your agents is end-to-end encrypted. See [Supported Agents](/docs/reference/supported-agents/) for the complete provider roster and feature matrix.

## When to use LeapMux

Use LeapMux when you want to:

- Run multiple coding agents on the same repository without branch or file collisions.
- Keep agent transcripts, terminal shells, and tiled layouts intact across disconnects and reboots.
- Drive agents on remote Linux or macOS machines over SSH with no remote pre-install, or attach devboxes behind firewalls and network address translation (NAT) with zero open inbound ports.
- Script or orchestrate agents and terminals from another agent or CI without polling screens.

## What LeapMux is not

- **Not a model provider or API proxy.** You bring your own installed agent CLIs and provider credentials on the machine that runs your code.
- **Not a shared multiplayer IDE.** Workspaces are strictly owner-only. Multiple users can share a central Hub, but nobody else sees your workspaces or sessions.
- **Not a cloud code host.** Your repositories, transcripts, and terminal output stay on the Worker machine that runs your agents. An observing Hub relays encrypted traffic and cannot read agent chats, terminal output, or files; because the Hub authenticates callers, end-to-end encryption does not protect against a compromised Hub. In addition, a web browser trusts the Hub for client code, whereas LeapMux Desktop runs its own bundled Frontend. See [Security & Authentication](/docs/admin/security-and-auth/).

## Core terms

Every LeapMux setup uses three roles (see [Concepts & Topologies](/docs/getting-started/concepts/) for diagrams and topologies):

- **Frontend:** The interface you use — either LeapMux Desktop or a web browser.
- **Hub:** The coordinator that stores workspaces and layouts, handles sign-in, and relays encrypted traffic.
- **Worker:** The process on the machine holding your repositories that runs coding agents, terminals, browsers, and git operations. **Solo mode** starts a Hub and Worker together on one machine.

## Choose your path

{{< tip-of-the-day >}}
Attach reachable Linux or Apple Silicon hosts over SSH with no remote install, or run standalone Workers behind NAT with zero inbound ports.
{{< /tip-of-the-day >}}

- **Solo on one machine (or reachable SSH machines):** Install the desktop app or standalone binary in [Installation](/docs/getting-started/installation/), run your first parallel session in [Quick Start](/docs/getting-started/quick-start/), and add reachable Linux or Apple Silicon macOS boxes via [SSH Hosts](/docs/using/ssh-hosts/).
- **Remote devboxes behind NAT (no inbound SSH):** Compare topologies in [Concepts & Topologies](/docs/getting-started/concepts/), then follow [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/).
- **Coming from `tmux` or another agent tool:** Map your existing habits in [Migrating to LeapMux](/docs/recipes/migrating/).

## Or let your coding agent guide you

Already have a coding agent open? Paste this prompt to let it inspect your environment and guide your setup:

{{< copy-prompt label="Ask your coding agent to set up LeapMux" >}}
Read https://leapmux.dev/agent-guide.md and help me choose the right LeapMux setup mode for my machine, install it, and start my first parallel coding-agent session.
{{< /copy-prompt >}}

## How this manual is organized

- **Getting Started** — [Introduction](/docs/getting-started/introduction/), [Installation](/docs/getting-started/installation/), [Quick Start](/docs/getting-started/quick-start/), and [Concepts & Topologies](/docs/getting-started/concepts/).
- **Workflow Recipes** — [Run Parallel Coding Agents](/docs/recipes/parallel-agents/), [Get a Second-Opinion Review](/docs/recipes/second-opinion-review/), [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/), [Automate Agents & Terminals Without Polling](/docs/recipes/cli-automation/), and [Migrating to LeapMux](/docs/recipes/migrating/).
- **Using LeapMux** — [Workspaces](/docs/using/workspaces/), [Coding Agents](/docs/using/coding-agents/), [Transcript Navigation](/docs/using/transcript-navigation/), [Interactive Artifacts](/docs/using/interactive-artifacts/), [Worktrees & Branches](/docs/using/worktrees-and-branches/), [Tabs & Layout](/docs/using/tabs-and-layout/), [Terminals](/docs/using/terminals/), [Browser Tabs](/docs/using/browser/), [File Browser](/docs/using/file-browser/), [Agent Skills](/docs/using/agent-skills/), [Usage & Limits](/docs/using/usage/), [CLI Guide](/docs/using/cli-guide/), [SSH Hosts](/docs/using/ssh-hosts/), [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/), [Settings & Preferences](/docs/using/settings/), and [Accounts & Connected Apps](/docs/using/accounts-and-apps/).
- **Administration** — [Production Checklist](/docs/admin/production-checklist/), [Running LeapMux](/docs/admin/running-leapmux/), [Starting and Stopping](/docs/admin/starting-and-stopping/), [Configuration Guide](/docs/admin/configuration/), [Configuration Reference](/docs/admin/configuration-reference/), [Reverse Proxy](/docs/admin/reverse-proxy/), [Managing Workers](/docs/admin/managing-workers/), [Sign-in Providers](/docs/admin/sign-in-providers/), [App Authorization](/docs/admin/app-authorization/), [Security & Authentication](/docs/admin/security-and-auth/), [Encryption & Data](/docs/admin/encryption-and-data/), [Cryptography & Key Architecture](/docs/admin/cryptography/), [Admin CLI](/docs/admin/admin-cli/), and [Recovery](/docs/admin/recover/).
- **Reference** — [CLI Reference](/docs/reference/cli-reference/), the topic-split [Control Command Reference](/docs/reference/commands/), [Supported Agents](/docs/reference/supported-agents/), [OAuth API](/docs/reference/oauth-api/), the topic-split [Troubleshooting](/docs/reference/troubleshooting/) guides, [FAQ](/docs/reference/faq/), [Glossary](/docs/reference/glossary/), and [Legal](/docs/reference/legal/).
