---
title: "Migrating to LeapMux"
description: "Map your existing tmux, Orca, Herdr, cmux, T3 Code, or Paseo workflow to LeapMux workspaces, git worktrees, persistent terminals, remote Workers, and CLI control."
type: docs
weight: 5
---

If you already run multiple coding agents in `tmux`, Orca, Herdr, cmux, T3 Code, or Paseo, the same workflows map directly to LeapMux. LeapMux adds four core capabilities:

- Self-hosted post-quantum end-to-end encryption behind network address translation (NAT) with zero inbound ports
- Native desktop and browser access across Linux, Windows, and macOS
- {{< agent-provider-count >}} providers backed by an end-to-end verified feature matrix
- A built-in control command-line interface (CLI) and Agent Skills

## Concept mapping

Pick the tool that you use now. Each table maps its concepts to the concepts of LeapMux.

{{< tabs >}}
{{< tab name="tmux" selected=true >}}
{{< compare-table tool="tmux" >}}
{{< /tab >}}
{{< tab name="Orca" >}}
{{< compare-table tool="orca" >}}
{{< /tab >}}
{{< tab name="Herdr" >}}
{{< compare-table tool="herdr" >}}
{{< /tab >}}
{{< tab name="cmux" >}}
{{< compare-table tool="cmux" >}}
{{< /tab >}}
{{< tab name="T3 Code" >}}
{{< compare-table tool="t3-code" >}}
{{< /tab >}}
{{< tab name="Paseo" >}}
{{< compare-table tool="paseo" >}}
{{< /tab >}}
{{< /tabs >}}

See [Compare](/compare/) for a page about each of these tools, including where it is the better choice.

## Three quick adjustments

{{< tip-of-the-day >}}
Already started a Claude Code or Codex session in a terminal? Expand Options in the Agent launcher and pick Resume an existing session.
{{< /tip-of-the-day >}}

1. **Create worktrees when opening a tab.** Confirm the workspace title. In the Agent launcher choose your repository, then **Git options → Create new worktree**. You can also pass `--worktree <branch>` to `leapmux agent open`. Each linked worktree has its own checkout row.
2. **Resume existing CLI sessions without starting over.** Already have an active Claude Code or Codex conversation started inside `tmux`? Open the **Agent launcher**, pick the same directory and provider, and select that conversation under **Resume an existing session**.
3. **Replace `tmux send-keys` scripts with `leapmux` control commands.** Inside a LeapMux terminal or agent tab, `leapmux` (and its short alias `lmx` on macOS and Linux) is automatically placed on `PATH` and authenticated to the local Worker — except when running the Linux `.AppImage` desktop package (which bundles no CLI; use `.deb` or the standalone binary) or when tab remote control is disabled on the Worker. Use `leapmux terminal attach <id>` when you want an interactive terminal view from your native shell.

## Let your coding agent help you migrate

{{< tip-of-the-day >}}
Ask your current coding agent to read `https://leapmux.dev/agent-guide.md` and map your `tmux` or worktree scripts.
{{< /tip-of-the-day >}}

Paste this prompt into your current coding agent to translate your `tmux` layouts, worktree scripts, or existing workflow into LeapMux:

{{< copy-prompt label="Ask your coding agent to migrate your workflow" >}}
Read https://leapmux.dev/agent-guide.md and inspect my current git repositories, installed coding-agent CLIs, and any tmux or worktree scripts in this workspace. Recommend a LeapMux setup (Solo vs. remote Workers), help me install it, and map my current workflow into LeapMux workspaces, worktrees, and skills.
{{< /copy-prompt >}}

## Next steps

- [Quick Start](/docs/getting-started/quick-start/) — launch your first two parallel agents in under five minutes.
- [Supported Agents](/docs/reference/supported-agents/) — compare per-provider support across all {{< agent-provider-count >}} coding agents.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — learn split, tab, and workspace shortcuts.
- [CLI Guide](/docs/using/cli-guide/) — replace shell wrappers with structured `leapmux` commands.
