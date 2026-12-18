<div align="center">
  <img src="icons/leapmux-icon.svg" alt="LeapMux" width="128" height="128">
</div>

# LeapMux

[![Docs](https://img.shields.io/badge/docs-leapmux.dev-0d9488)](https://leapmux.dev/)
[![Release](https://img.shields.io/github/v/release/leapmux/leapmux?include_prereleases&label=release)](https://github.com/leapmux/leapmux/releases)
[![Container](https://img.shields.io/badge/container-ghcr.io%2Fleapmux%2Fleapmux-2496ED?logo=docker&logoColor=white)](https://github.com/leapmux/leapmux/pkgs/container/leapmux)
[![License: FSL-1.1-ALv2](https://img.shields.io/badge/License-FSL--1.1--ALv2-blue.svg)](LICENSE.md)
[![llms.txt](https://img.shields.io/badge/llms.txt-available-0d9488)](https://leapmux.dev/llms.txt)

Shell tabs work well for one or two coding agents.
With three or four agents, you can lose track of which agent owns each branch.
Agents can overwrite each other's work in a shared working tree.
A tmux crash or machine restart requires you to resume each agent and restore the layout manually.

LeapMux runs several coding agents and shell terminals in one workspace.
Choose each agent's git worktree and branch.
Arrange the views in tiles or floating windows on a local or remote machine.
Sessions stay attached across restarts.
LeapMux encrypts Frontend↔Worker traffic from end to end.
Use LeapMux in a browser or as a native desktop app.

![LeapMux workspace showing Claude Code, Antigravity, Codex, a unified file diff viewer, and an integrated terminal across isolated git worktrees](site/static/images/docs/hero-workspace-light.png)

## Supported Agents

<p>
  <a href="https://claude.com/product/claude-code"><img src="icons/agents/claude-code.svg" width="64" height="64" alt="Claude Code" title="Claude Code"></a>&nbsp;
  <a href="https://openai.com/codex/"><img src="icons/agents/codex.svg" width="64" height="64" alt="Codex" title="Codex"></a>&nbsp;
  <a href="https://antigravity.google/"><img src="icons/agents/antigravity-cli.svg" width="64" height="64" alt="Antigravity CLI" title="Antigravity CLI"></a>&nbsp;
  <a href="https://opencode.ai/"><img src="icons/agents/opencode.svg" width="64" height="64" alt="OpenCode" title="OpenCode"></a>&nbsp;
  <a href="https://github.com/features/copilot/cli"><img src="icons/agents/github-copilot.svg" width="64" height="64" alt="GitHub Copilot" title="GitHub Copilot"></a>&nbsp;
  <a href="https://pi.dev/"><img src="icons/agents/pi.svg" width="64" height="64" alt="Pi" title="Pi"></a>&nbsp;
  <a href="https://github.com/deepseek-ai/deepseek-harness"><img src="icons/agents/deepseek-harness.svg" width="64" height="64" alt="DeepSeek Harness" title="DeepSeek Harness"></a>&nbsp;
  <a href="https://hermes-agent.nousresearch.com"><img src="icons/agents/hermes.svg" width="64" height="64" alt="Hermes" title="Hermes"></a>&nbsp;
  <a href="https://omp.sh"><img src="icons/agents/oh-my-pi.svg" width="64" height="64" alt="Oh My Pi" title="Oh My Pi"></a>&nbsp;
  <a href="https://x.ai/cli"><img src="icons/agents/grok-build.svg" width="64" height="64" alt="Grok Build" title="Grok Build"></a>&nbsp;
  <a href="https://cli.devin.ai"><img src="icons/agents/devin.svg" width="64" height="64" alt="Devin" title="Devin"></a>&nbsp;
  <a href="https://zcode.z.ai/"><img src="icons/agents/zcode.svg" width="64" height="64" alt="ZCode" title="ZCode"></a>&nbsp;
  <a href="https://dev.meta.ai/lp/muse-code"><img src="icons/agents/muse-code.svg" width="64" height="64" alt="Muse Code" title="Muse Code"></a>&nbsp;
  <a href="https://commandcode.ai/"><img src="icons/agents/command-code.svg" width="64" height="64" alt="Command Code" title="Command Code"></a>&nbsp;
  <a href="https://qoder.com"><img src="icons/agents/qoder.svg" width="64" height="64" alt="Qoder CLI" title="Qoder CLI"></a>
</p>

## Getting Started

- **Downloads:** Grab a desktop app or server binary from [GitHub Releases](https://github.com/leapmux/leapmux/releases).
- **Container images:** Pull `ghcr.io/leapmux/leapmux` from the [GitHub Container Registry](https://github.com/leapmux/leapmux/pkgs/container/leapmux).
- **User documentation:** Read the installation guide, quick start, and operator docs at [leapmux.dev](https://leapmux.dev).
- **Building from source:** See [CONTRIBUTING.md](CONTRIBUTING.md) for prerequisites, local development, architecture, conventions, and testing.

## Architecture Overview

LeapMux runs three components from one Go binary (`leapmux`), a SolidJS web app, and a Tauri desktop shell:

- **Frontend** — SolidJS workspace UI (in a browser or embedded in the desktop app) for tiling layouts, coding agents, terminals, and file browsing.
- **Hub** — Go service handling authentication, workspaces, worker registration, and an authenticated relay for encrypted traffic. Supports SQLite (default), PostgreSQL, MySQL, CockroachDB, YugabyteDB, and TiDB.
- **Worker** — Go process with its own SQLite database that connects outbound to the Hub (working behind NAT) and runs agents, PTYs, file operations, and Git worktrees.

Frontend↔Worker traffic uses a post-quantum hybrid `Noise_NK` handshake (P-521 + ML-KEM-1024, authenticated with SLH-DSA-SHAKE-256f) with automatic in-band key rotation. The Hub routes packets without access to session content.

See [Concepts](https://leapmux.dev/docs/getting-started/concepts/) and [Security & Authentication](https://leapmux.dev/docs/admin/security-and-auth/) on [leapmux.dev](https://leapmux.dev) for deployment topologies and threat model details, or [CONTRIBUTING.md](CONTRIBUTING.md#architecture--codebase-map) for developer internals.

## Contributing

We do not accept external code contributions yet because of license requirements.
LeapMux uses `FSL-1.1-ALv2`, which converts to Apache 2.0 two years after each release.
That conversion requires us to hold the rights to every line of code.
Without a Contributor License Agreement (CLA), accepting external pull requests would require obtaining consent from every past contributor before conversion.
We expect to accept external contributions after we prepare a CLA.

In the meantime, please [open an issue](https://github.com/leapmux/leapmux/issues) — include a plan from a frontier model if possible.

For building from source, coding conventions, testing, and repository maintenance, read [CONTRIBUTING.md](CONTRIBUTING.md).

## License

LeapMux is licensed under the **Functional Source License, Version 1.1, Apache 2.0 Future License (FSL-1.1-ALv2)**.

- You can use, modify, and distribute the software.
- Competitive use is restricted during the change period.
- Each release automatically converts to Apache 2.0 two years after it is first made available.

See [LICENSE.md](LICENSE.md) for full details.

## Disclaimer

All product names, logos, and trademarks belong to their respective owners. LeapMux has no affiliation, endorsement, or sponsorship from Anomaly, Anthropic, Anysphere, Apple, Cognition, DeepSeek, Don Ho, Earendil, GitHub, Google, JetBrains, Langbase, Inc., Meta, Microsoft, OpenAI, Qoder AI, Sublime HQ, xAI, Z.ai, Zed Industries, or any other third party. Coding agent, editor, and IDE icons indicate compatibility only and are reproduced for identification only.
