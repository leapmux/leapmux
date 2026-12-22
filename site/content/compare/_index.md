---
title: "Compare"
description: "How LeapMux compares with tmux, Orca, Herdr, cmux, T3 Code, and Paseo: what each tool is, how many agents it runs, and when each one is the better choice."
breadcrumbs: false
cascade:
  type: docs
---

LeapMux is one of several tools that run coding agents in parallel. This section compares it with six of them. Each page states when the other tool is the better choice.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux and tmux" icon="terminal" subtitle="A terminal multiplexer that many people run their agents in." >}}
  {{< card link="/compare/orca/" title="LeapMux and Orca" icon="view-grid" subtitle="An open-source desktop app for parallel agents in Git worktrees." >}}
  {{< card link="/compare/herdr/" title="LeapMux and Herdr" icon="collection" subtitle="An open-source app and terminal multiplexer for agents in terminals." >}}
  {{< card link="/compare/cmux/" title="LeapMux and cmux" icon="desktop-computer" subtitle="A native Mac app for terminals, agent chats, and browser tabs." >}}
  {{< card link="/compare/t3-code/" title="LeapMux and T3 Code" icon="chat-alt-2" subtitle="An open-source desktop, web, and phone interface for agents." >}}
  {{< card link="/compare/paseo/" title="LeapMux and Paseo" icon="device-mobile" subtitle="An open-source environment for agents on desktop, web, and phone." >}}
{{< /cards >}}

## The short answer

Choose **LeapMux** when your agents run on machines that you own, some of these machines are behind NAT, and you want to host the relay yourself. It is also the choice for several people on one server, each with their own sign-in and private workspaces.

Another tool is the better choice in these cases:

- **You need an open-source license.** All six tools have one for their apps. LeapMux is source-available.
- **You want a native phone app.** Orca, Herdr, cmux, T3 Code, and Paseo have one, and the apps of Orca and cmux are in beta. LeapMux works in the browser of a phone.
- **You want pull requests and an editor beside your agents.** Orca, T3 Code, and Paseo have both. LeapMux has neither: an agent or `gh` opens the pull request.
- **You want a setup script for each new worktree.** Orca, T3 Code, and Paseo run one. Orca and Paseo also copy files that Git ignores, such as `.env`. LeapMux creates the worktree from Git only.
- **You want a finished product with a large community.** LeapMux is pre-release software, and it changes often.

## The number of agents

LeapMux has a chat view for {{< agent-provider-count >}} agents, and an automated end-to-end test backs each cell of the [Agent Feature Matrix](/docs/reference/agent-feature-matrix/). Any other command-line agent runs in a terminal tab. Some of the tools support more agents:

- Orca sets up 42 agents, and it has a structured chat for 20 of them.
- Paseo has 11 built-in agents, and a catalog of 37 or more agents that speak the Agent Client Protocol (ACP).
- T3 Code has 9 built-in agents, and it runs any agent from the ACP registry.
- Herdr, cmux, and `tmux` run any agent in a terminal. The terminal app of Herdr shows the state of 27 agents, and cmux shows agents that speak ACP as a chat.

## What each tool is

{{< compare-table >}}

The statements about the other tools repeat what their own sites, documentation, and repositories said on {{< compare-checked >}}. These products change, so check their sites before you decide.

## Next steps

- [Quick Start](/docs/getting-started/quick-start/) — run two agents side by side in about five minutes.
- [Move from tmux or Another Tool](/docs/getting-started/migrating/) — take your work with you.
- [Trust Model](/docs/security/trust-model/) — read what the relay can and cannot see.
