<div align="center">
  <img src="icons/leapmux-icon.svg" alt="LeapMux" width="128" height="128">
</div>

# LeapMux

[![Docs](https://img.shields.io/badge/docs-leapmux.dev-0d9488)](https://leapmux.dev/)
[![Release](https://img.shields.io/github/v/release/leapmux/leapmux?include_prereleases&label=release)](https://github.com/leapmux/leapmux/releases)
[![Container](https://img.shields.io/badge/container-ghcr.io%2Fleapmux%2Fleapmux-2496ED?logo=docker&logoColor=white)](https://github.com/leapmux/leapmux/pkgs/container/leapmux)
[![License: FSL-1.1-ALv2](https://img.shields.io/badge/License-FSL--1.1--ALv2-blue.svg)](LICENSE.md)
[![llms.txt](https://img.shields.io/badge/llms.txt-available-0d9488)](https://leapmux.dev/llms.txt)

LeapMux runs several coding agents side by side on computers that you own.
You drive all of them from one window: a desktop app, or a web browser.

One or two coding agents work well in shell tabs.
With three or four, the agents can overwrite each other's files, and you lose track of which agent works on which branch.
After a restart, you resume each agent and restore the layout by hand.

LeapMux gives you:

- **One interface for every agent:** Chats, diffs, and approval prompts look the same for each agent.
- **A git worktree and a branch for each agent:** Select them when you open the agent.
- **Your tools beside the chat:** Terminals, files, diffs, and browser tabs open in tiles or floating windows.
- **Work that comes back:** After a restart, your tabs, your layout, and your conversations are still there.
- **Agents on any machine that you own:** Use your laptop, an SSH server, or a machine behind NAT. The traffic between you and your agents is end-to-end encrypted.
- **Automations:** Schedule agents or start them when a check command fails, with automatic worktree cleanup and version history.

<a href="https://leapmux.dev/">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="site/static/images/docs/hero-workspace-dark.png">
    <img src="site/static/images/docs/hero-workspace-light.png" alt="LeapMux workspace showing Claude Code, Antigravity, Codex, a unified file diff viewer, and an integrated terminal across isolated git worktrees">
  </picture>
</a>

## Supported Agents

<p>
  <a href="https://claude.com/product/claude-code"><img src="icons/agents/claude-code.svg" width="64" height="64" alt="Claude Code" title="Claude Code"></a>&nbsp;
  <a href="https://openai.com/codex/"><img src="icons/agents/codex.svg" width="64" height="64" alt="Codex" title="Codex"></a>&nbsp;
  <a href="https://antigravity.google/"><img src="icons/agents/antigravity-cli.svg" width="64" height="64" alt="Antigravity CLI" title="Antigravity CLI"></a>&nbsp;
  <a href="https://opencode.ai/"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/opencode.svg"><img src="icons/agents/opencode.svg" width="64" height="64" alt="OpenCode" title="OpenCode"></picture></a>&nbsp;
  <a href="https://github.com/features/copilot/cli"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/github-copilot.svg"><img src="icons/agents/github-copilot.svg" width="64" height="64" alt="GitHub Copilot" title="GitHub Copilot"></picture></a>&nbsp;
  <a href="https://pi.dev/"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/pi.svg"><img src="icons/agents/pi.svg" width="64" height="64" alt="Pi" title="Pi"></picture></a>&nbsp;
  <a href="https://github.com/deepseek-ai/deepseek-harness"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/deepseek-harness.svg"><img src="icons/agents/deepseek-harness.svg" width="64" height="64" alt="DeepSeek Harness" title="DeepSeek Harness"></picture></a>&nbsp;
  <a href="https://hermes-agent.nousresearch.com"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/hermes.svg"><img src="icons/agents/hermes.svg" width="64" height="64" alt="Hermes" title="Hermes"></picture></a>&nbsp;
  <a href="https://omp.sh"><img src="icons/agents/oh-my-pi.svg" width="64" height="64" alt="Oh My Pi" title="Oh My Pi"></a>&nbsp;
  <a href="https://x.ai/cli"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/grok-build.svg"><img src="icons/agents/grok-build.svg" width="64" height="64" alt="Grok Build" title="Grok Build"></picture></a>&nbsp;
  <a href="https://cli.devin.ai"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/devin.svg"><img src="icons/agents/devin.svg" width="64" height="64" alt="Devin" title="Devin"></picture></a>&nbsp;
  <a href="https://zcode.z.ai/"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/zcode.svg"><img src="icons/agents/zcode.svg" width="64" height="64" alt="ZCode" title="ZCode"></picture></a>&nbsp;
  <a href="https://dev.meta.ai/lp/muse-code"><img src="icons/agents/muse-code.svg" width="64" height="64" alt="Muse Code" title="Muse Code"></a>&nbsp;
  <a href="https://commandcode.ai/"><picture><source media="(prefers-color-scheme: dark)" srcset="icons/agents/dark/command-code.svg"><img src="icons/agents/command-code.svg" width="64" height="64" alt="Command Code" title="Command Code"></picture></a>&nbsp;
  <a href="https://qoder.com"><img src="icons/agents/qoder.svg" width="64" height="64" alt="Qoder CLI" title="Qoder CLI"></a>
</p>

## Getting Started

LeapMux is pre-release software. Expect breaking changes.

**The desktop app** runs everything on one computer, and it needs no account.
[Download it for macOS (Apple silicon), Windows, or Linux](https://leapmux.dev/download/), or install it on a Mac with Homebrew:

```sh
brew install --cask leapmux/tap/leapmux-desktop@prerelease
```

**The `leapmux` command** runs LeapMux as a background service that you open in a web browser.
Install it on macOS or Linux, and start it:

```sh
curl -fsSL https://leapmux.dev/install.sh | sh
leapmux up
```

`leapmux up` asks when LeapMux starts automatically, and then asks for your consent: type `y`.
Open `http://127.0.0.1:4327`, and set a password at the first visit.
If your shell does not find `leapmux`, add `~/.local/bin` to your `PATH`.

Next steps:

- [Quick Start](https://leapmux.dev/docs/getting-started/quick-start/): run two agents side by side in about five minutes.
- [Install LeapMux](https://leapmux.dev/docs/getting-started/installation/): see the requirements, the other packages, and how to update and remove LeapMux.
- [Choose a Setup](https://leapmux.dev/docs/getting-started/choose-a-setup/): compare the ways to run LeapMux on one computer, on several machines, or for a team.
- [Host a Hub on Your Server](https://leapmux.dev/docs/guides/host-a-hub/): connect several machines, or give each person of a team an account.
- [Run in a Container](https://leapmux.dev/docs/self-hosting/containers/): use the images at `ghcr.io/leapmux/leapmux`. The tag `:dev` follows the `main` branch.
- [CONTRIBUTING.md](CONTRIBUTING.md): build LeapMux from source.

## Architecture Overview

LeapMux runs three components from one Go binary (`leapmux`), a SolidJS web app, and a Tauri desktop shell:

- **Frontend** — SolidJS workspace UI (in a browser or embedded in the desktop app) for tiling layouts, coding agents, terminals, and file browsing.
- **Hub** — Go service handling authentication, workspaces, worker registration, and an authenticated relay for encrypted traffic. Supports SQLite (default), PostgreSQL, MySQL, CockroachDB, YugabyteDB, and TiDB.
- **Worker** — Go process with its own SQLite database that connects outbound to the Hub (working behind NAT) and runs agents, PTYs, file operations, and Git worktrees.

Frontend↔Worker traffic uses a post-quantum hybrid `Noise_NK` handshake (P-521 + ML-KEM-1024, authenticated with SLH-DSA-SHAKE-256f) with automatic in-band key rotation. A Hub that only observes cannot read your session content. A compromised Hub can act as you, because the Hub handles sign-in.

[How LeapMux Works](https://leapmux.dev/docs/getting-started/how-it-works/) explains these components, and [Trust Model](https://leapmux.dev/docs/security/trust-model/) states what the Hub can and cannot see. For developer internals, see [CONTRIBUTING.md](CONTRIBUTING.md#architecture--codebase-map).

## Contributing

We do not accept external code contributions yet because of license requirements.
LeapMux uses `FSL-1.1-ALv2`, which converts to Apache 2.0 two years after each release.
That conversion requires us to hold the rights to every line of code.
Without a Contributor License Agreement (CLA), accepting external pull requests would require obtaining consent from every past contributor before conversion.
We expect to accept external contributions after we prepare a CLA.

In the meantime, please [open an issue](https://github.com/leapmux/leapmux/issues) — include a plan from a frontier model if possible.

For building from source, coding conventions, testing, and repository maintenance, read [CONTRIBUTING.md](CONTRIBUTING.md).

## License

LeapMux is licensed under the **Functional Source License, Version 1.1, ALv2 Future License (FSL-1.1-ALv2)**.

- You can use, modify, and distribute the software.
- Competitive use is restricted during the change period.
- Each release automatically converts to Apache 2.0 two years after it is first made available.

See [LICENSE.md](LICENSE.md) for full details.

## Disclaimer

All product names, logos, and trademarks belong to their respective owners. LeapMux has no affiliation, endorsement, or sponsorship from Anomaly, Anthropic, Anysphere, Apple, Cognition, DeepSeek, Don Ho, Earendil, GitHub, Google, JetBrains, Langbase, Inc., Meta, Microsoft, Nous Research, OpenAI, Qoder AI, Sublime HQ, xAI, Z.ai, Zed Industries, or any other third party. Coding agent, editor, and IDE icons indicate compatibility only and are reproduced for identification only.
