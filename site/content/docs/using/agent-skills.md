---
title: "Agent Skills"
description: "Install and auto-sync curated LeapMux Agent Skills so your coding agents can delegate parallel worktrees, run cross-provider reviews, hold councils, and hand off tasks."
type: docs
weight: 8
---

Install the bundled Agent Skills to teach your coding agents how to use LeapMux. Choose the skill for the task. For example, install `leapmux` for CLI control, `leapmux-artifacts` for plans, Markdown documents, screenshots, UI mockups, visualizations, reports, and interactive HTML previews, or `leapmux-help` for setup and troubleshooting. The app recognizes supported Markdown artifacts in replies with or without an installed skill.

## Included skills

Delegates, council members, and reviewers open as children of the coordinating tab. Handoff opens the receiving agent at the top level.

When a bundled skill opens an agent, it prefers Smart permissions. The Worker uses ordinary settings if the provider cannot apply Smart. A coordinator can use one continuous watcher to receive alerts from its spawned tabs while it works. See the [core skill](/skills/leapmux/SKILL.md) for the launch and watcher commands.

| Skill | What it lets an agent do | Raw `SKILL.md` | Companion reference |
| --- | --- | --- | --- |
| `leapmux` | Control tabs, workspaces, agents, terminals, worktrees, and Workers via the `leapmux` CLI. | [`skills/leapmux/SKILL.md`](/skills/leapmux/SKILL.md) | — |
| `leapmux-artifacts` | Choose the right LeapMux artifact format and publish or revise plans, Markdown documents, screenshots, images, UI mockups, visualizations, animations, interactive reports, sandboxed HTML previews, or downloadable files. | [`skills/leapmux-artifacts/SKILL.md`](/skills/leapmux-artifacts/SKILL.md) | [Artifact authoring](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| `leapmux-delegate` | Split an engineering task across parallel agents in isolated Git worktrees. Wait for completion, triage prompts or stalls, review diffs, and clean up. | [`skills/leapmux-delegate/SKILL.md`](/skills/leapmux-delegate/SKILL.md) | [`worker-brief-template.md`](/skills/leapmux-delegate/references/worker-brief-template.md) |
| `leapmux-review` | Launch a read-only reviewer from a contrasting provider family with structured JSON Schema findings and source verification. | [`skills/leapmux-review/SKILL.md`](/skills/leapmux-review/SKILL.md) | [`review-schemas.md`](/skills/leapmux-review/references/review-schemas.md) |
| `leapmux-council` | Run two or more high-reasoning agents in parallel for root-cause analysis or architecture planning, with optional anonymous cross-examination. | [`skills/leapmux-council/SKILL.md`](/skills/leapmux-council/SKILL.md) | [`cross-examination.md`](/skills/leapmux-council/references/cross-examination.md) |
| `leapmux-handoff` | Transfer an active task via `agent fork` (cloning provider session history and Worker transcript, or passing `--fresh` for a clean empty session) or a fresh `agent open` (switching provider or moving Workers) with a structured briefing. | [`skills/leapmux-handoff/SKILL.md`](/skills/leapmux-handoff/SKILL.md) | [`handoff-template.md`](/skills/leapmux-handoff/references/handoff-template.md) |
| `leapmux-help` | Diagnose setup, connection, and artifact issues using live docs and read-only checks. | [`skills/leapmux-help/SKILL.md`](/skills/leapmux-help/SKILL.md) | [Diagnostics checklist](/skills/leapmux-help/references/diagnostics-checklist.md) |

## Installing skills

Choose whichever method fits your workflow — all three install the same bundled playbooks and companion references:

{{< tabs >}}

{{< tab name="LeapMux CLI" selected=true >}}

The CLI bundles the seven LeapMux skills for offline installation. The `auto` target includes `~/.agents/skills` and detects existing harness directories. For Claude it installs into the `skills` subdirectory of an absolute `CLAUDE_CONFIG_DIR` or the default `~/.claude`. Antigravity's user directory is `~/.gemini/config/skills`. For a remote request, the selected Worker resolves its own directories.

```sh
# Install the bundled skills into the detected user directories
leapmux skill install --all

# Select the shared and Gemini CLI directories explicitly
leapmux skill install --all --target agents --target gemini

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

For remote `skill list` and `skill status`, your credential needs `worker:read`. Use `file:read` for `skill diff`, and `agent:write` for `skill install` and `skill uninstall`. Replacing or removing a protected file also requires `file:read`. [Combined setup permissions](/docs/using/cli-guide/#from-the-cli)

On a Worker, `skill uninstall` takes either skill names (or `--all`) to remove them from the selected targets, or `--target` alone to remove that target from startup refresh and uninstall its enabled copies. The second form keeps the directory itself and the skills selected in other directories.

{{< /tab >}}

{{< tab name="Preferences" >}}

Open **Preferences → Developer tools**. **Chat & Composer → Agent skills** opens the same page.

{{< screenshot src="preferences-agent-skills" alt="Agent Skills entry in Preferences linking to Developer tools" caption="Return to Developer tools to change an existing skill selection." >}}

1. Choose a machine from the machine selector (or choose **Select multiple machines…** to configure several machines together).
2. Under **Agent Skills**, toggle the target directories (**Install to**) and skills (**Skills**) directly in place. Selecting only **Claude Code** writes only there. The review identifies existing copies when two harnesses discover the same skill.
3. Choose whether to enable **Keep skills updated when Worker starts**. Each Worker refreshes every selected skill in every selected directory. Unchecking a skill or directory keeps its installed files.
4. Choose **Review & Apply…**, check the directories and files for each machine in the **Review changes** dialog, and choose **Apply changes**.

To remove a particular installed copy, choose **Uninstall skills…** under **Maintenance & preferences**. Select the skill and directory to remove and choose **Review removal…**. If the directory is in the Worker’s saved selection, the skill leaves that selection across all directories, even when startup refresh is off. Copies in other directories stay installed. The review shows both effects before Apply.

{{< /tab >}}

{{< tab name="npx skills" >}}

Install directly from the LeapMux GitHub repository (`main` branch):

```sh
npx skills add leapmux/leapmux
```

{{< callout type="info" >}}
Use `leapmux skill install --all` or Preferences auto-sync when you want skills guaranteed to match your installed LeapMux binary version.
{{< /callout >}}

{{< /tab >}}

{{< /tabs >}}

## Safe upgrades and local edits

Use a dry run to inspect the effect of an explicit install or uninstall. Compare a remote copy with that Worker's bundled version before deciding what to keep.

On Windows, Setup checks the access rules for new skill files and directories.
If inheritance would let another ordinary account change a new entry, Setup
gives it an account-only access list. Windows still applies its audit rules.
Setup preserves the access rules of existing directories and files.

```sh
leapmux skill install leapmux-review --target claude --dry-run
leapmux skill diff leapmux-review --worker name:build-box --target claude
leapmux skill uninstall leapmux-review --target claude --dry-run
```

LeapMux tracks installed skill versions and file checksums so updates stay safe:

- **Unmodified managed skills** refresh cleanly on `leapmux skill install` or Worker startup auto-sync while keeping any extra files you added.
- **Locally edited or pre-existing unmanaged skills** need explicit approval before replacement or removal. In the CLI, inspect them with `leapmux skill diff` before using `--force`. In Preferences, review the individual file before applying. Open its result afterward and choose **Compare with backup** to inspect the saved original.
- **Symlinked skill paths** are refused for writes and removals to prevent modifying files outside the target directory.

## Machine-readable documentation

LeapMux also publishes [`/llms.txt`](/llms.txt), indexing every documentation page's plain Markdown companion (`/docs/.../index.md`) alongside all raw `/skills/<name>/SKILL.md` files.

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — the `leapmux` automation commands that Agent Skills orchestrate.
- [Developer tools in Preferences](/docs/using/settings/#developer-tools) — managing Agent Skills per Worker in Preferences.
