---
title: "Agent Skills"
description: "Install and auto-sync curated LeapMux Agent Skills so your coding agents can delegate parallel worktrees, run cross-provider reviews, hold councils, and hand off tasks."
type: docs
weight: 10
---

Install the bundled Agent Skills to teach your coding agents how to use LeapMux. Choose the skill for the task. For example, install `leapmux` for CLI control, `leapmux-artifacts` for plans, Markdown documents, screenshots, UI mockups, visualizations, reports, and interactive HTML previews, or `leapmux-help` for setup and troubleshooting. The app recognizes supported Markdown artifacts in replies with or without an installed skill.

## Included skills

Delegates, council members, and reviewers open as children of the coordinating tab. Handoff opens the receiving agent at the top level.

When a bundled skill opens an agent, it prefers Smart permissions. The Worker uses ordinary settings if the provider cannot apply Smart. A coordinator can use one continuous watcher to receive alerts from its spawned tabs while it works. See the [core skill](/skills/leapmux/SKILL.md) for the launch and watcher commands.

| Skill | What it lets an agent do | Raw `SKILL.md` | Companion reference |
| --- | --- | --- | --- |
| `leapmux` | Control tabs, workspaces, agents, terminals, worktrees, and Workers via the `leapmux` CLI, and write Markdown with file links, Mermaid diagrams, carousels, and tables that LeapMux renders. | [`skills/leapmux/SKILL.md`](/skills/leapmux/SKILL.md) | [Coordination](/skills/leapmux/references/worktree-coordination.md), [verification](/skills/leapmux/references/integration-verification.md), [remote execution and transfer](/skills/leapmux/references/remote-execution.md) |
| `leapmux-artifacts` | Choose the right LeapMux artifact format and publish or revise plans, Markdown documents, screenshots, images, UI mockups, visualizations, animations, interactive reports, sandboxed HTML previews, or downloadable files. | [`skills/leapmux-artifacts/SKILL.md`](/skills/leapmux-artifacts/SKILL.md) | [Writing artifacts](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| `leapmux-delegate` | Split an engineering task across parallel agents in isolated Git worktrees. Check overlap, triage requests, review diffs and verify a combined snapshot. | [`skills/leapmux-delegate/SKILL.md`](/skills/leapmux-delegate/SKILL.md) | — |
| `leapmux-review` | Launch a read-only reviewer from a contrasting provider family with structured JSON Schema findings and source verification. | [`skills/leapmux-review/SKILL.md`](/skills/leapmux-review/SKILL.md) | [`review-schemas.md`](/skills/leapmux-review/references/review-schemas.md) |
| `leapmux-council` | Run two or more high-reasoning agents in parallel for root-cause analysis or architecture planning, with optional anonymous cross-examination. | [`skills/leapmux-council/SKILL.md`](/skills/leapmux-council/SKILL.md) | [`cross-examination.md`](/skills/leapmux-council/references/cross-examination.md) |
| `leapmux-handoff` | Transfer an active task via `agent fork` (cloning provider session history and Worker transcript, or passing `--fresh` for a clean empty session) or a fresh `agent open` (switching provider or moving Workers) with a structured briefing. | [`skills/leapmux-handoff/SKILL.md`](/skills/leapmux-handoff/SKILL.md) | — |
| `leapmux-help` | Diagnose setup, connection, and artifact issues using live docs and read-only checks. | [`skills/leapmux-help/SKILL.md`](/skills/leapmux-help/SKILL.md) | — |

## Installing skills

Choose whichever method fits your workflow — all three install the same bundled playbooks and companion references:

{{< tabs >}}

{{< tab name="LeapMux CLI" selected=true >}}

The CLI bundles the seven LeapMux skills for offline installation. The `auto` target includes `~/.agents/skills` and detects existing harness directories. For Claude it installs into the `skills` subdirectory of an absolute `CLAUDE_CONFIG_DIR` or the default `~/.claude`. Antigravity's user directory is `~/.gemini/config/skills`. Hermes's user directory is `skills` in an absolute `HERMES_HOME` or in the default `~/.hermes`. For another Hermes profile, pass `--target dir:<path>`. For a remote request, the selected Worker resolves its own directories.

```sh
# Install the bundled skills into the detected user directories
leapmux skill install --all

# Select the shared and Antigravity CLI directories explicitly
leapmux skill install --all --target agents --target antigravity

# Install specific skills into the current repository (.agents/skills, plus .claude/skills if present)
leapmux skill install leapmux leapmux-delegate --scope project

# Install and enable startup auto-sync on a remote Worker
leapmux skill install --all --worker name:build-box --auto-sync

# Stop updating the Claude target and remove the enabled skill copies there
leapmux skill uninstall --worker name:build-box --target claude

# Inspect installed status, diff local changes, view a skill, or remove one
leapmux skill status
leapmux skill diff
leapmux skill show leapmux-review
leapmux skill uninstall leapmux-council
```

For remote `skill list` and `skill status`, your credential needs `worker:read`. Use `file:read` for `skill diff`, and `agent:write` for `skill install` and `skill uninstall`. [Combined setup permissions](/docs/using/cli-guide/#from-the-cli)

On a Worker, `skill uninstall` takes either skill names (or `--all`) to remove them from the selected targets, or `--target` alone to remove that target from startup refresh and uninstall its enabled copies. The second form keeps the directory itself and the skills selected in other directories.

{{< /tab >}}

{{< tab name="Preferences" >}}

Open **Preferences → Developer tools** (or choose **Developer tools…** from a Worker’s context menu in the Workers sidebar).

{{< screenshot src="preferences-agent-skills" alt="Developer tools in Preferences" caption="Turn on Coding agents for one machine or for all eligible machines." >}}

1. Turn on **Coding agents** to install the full catalog. **Turn on Coding agents for all** enables it on each eligible machine where it is off.
2. Open a machine to see the number of current copies. Each skill in each configured folder counts once. Choose **View diff** to compare an available copy with the bundled version.
3. Choose **Reset to bundled** for an edited copy or **Replace with bundled** for an unmanaged copy. **Replace all skills** selects all eligible replacements on that machine. Confirm to save backups and install the bundled copies.
4. Turn off **Coding agents** to remove unmodified tracked files. LeapMux preserves local edits and extra files.

{{< /tab >}}

{{< tab name="npx skills" >}}

Install directly from the LeapMux GitHub repository (`main` branch):

```sh
npx skills add leapmux/leapmux
```

{{< callout type="info" >}}
The repository can differ from your installed version. Use **Coding agents** or `leapmux skill install --all` for the bundled version. Review any unmanaged copies before replacing them.
{{< /callout >}}

{{< /tab >}}

{{< /tabs >}}

## Safe upgrades and local edits

Use a dry run to inspect the effect of an explicit install or uninstall. Compare a remote copy with that Worker's bundled version before deciding what to keep.

```sh
leapmux skill install leapmux-review --target claude --dry-run
leapmux skill diff leapmux-review --worker name:build-box --target claude
leapmux skill uninstall leapmux-review --target claude --dry-run
```

With automatic sync on, startup installs missing copies and updates unmodified copies in configured folders. Full catalog setup includes newly bundled skills. An explicit selection stays limited to the skills and targets you chose. Use **Fix** to add a newly detected folder to full catalog setup.

- **Local edits and unmanaged copies** stay in place until you confirm replacement. Check the backups under **Changes**. The CLI also supports `leapmux setup agents --force --yes`.
- **Extra files and links** survive setup removal, even with `leapmux setup agents --off --force --yes`. That command backs up edited tracked files before removing them.
- **Symbolic links** inside a tracked path prevent automatic repair. If a link or file occupies the skill folder itself, you can confirm replacement. LeapMux backs up the file or saves the link target as text. It leaves the target untouched.

## Machine-readable documentation

{{< tip-of-the-day >}}
Want an external agent to read LeapMux’s docs? Point it at `https://leapmux.dev/llms.txt` for plain Markdown pages and raw `SKILL.md` files.
{{< /tip-of-the-day >}}

LeapMux also publishes [`/llms.txt`](/llms.txt), indexing every documentation page's plain Markdown companion (`/docs/.../index.md`) alongside all raw `/skills/<name>/SKILL.md` files.

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — the `leapmux` automation commands that Agent Skills orchestrate.
- [Developer tools in Preferences](/docs/using/settings/#developer-tools) — managing Agent Skills per Worker in Preferences.
