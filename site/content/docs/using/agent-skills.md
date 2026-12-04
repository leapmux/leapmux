---
title: "Agent Skills"
description: "Install and auto-sync curated LeapMux Agent Skills so your coding agents can delegate parallel worktrees, run cross-provider reviews, hold councils, and hand off tasks."
type: docs
weight: 8
---

**Agent Skills** teach your coding agents — Claude Code, Codex, OpenCode, Gemini CLI, Antigravity, Cursor, and others — how to use LeapMux effectively on their own. Instead of pasting orchestration instructions into every prompt, install LeapMux's six curated `SKILL.md` playbooks so agents automatically know how to split tasks across git worktrees, request structured code reviews from a different model family, run multi-agent design councils, hand off context cleanly, and diagnose setup issues.

## Included skills

| Skill | What it lets an agent do | Raw `SKILL.md` | Companion reference |
| --- | --- | --- | --- |
| `leapmux` | Core control playbook: discover Workers and providers, target tabs safely (`self`, `parent`, `children`), wait without polling, pass multiline payloads, and guard against untrusted peer output. | [`skills/leapmux/SKILL.md`](/skills/leapmux/SKILL.md) | — |
| `leapmux-delegate` | Split an engineering task across parallel agents in isolated git worktrees, wait for completion, triage permission prompts or stalls, review diffs, and clean up. | [`skills/leapmux-delegate/SKILL.md`](/skills/leapmux-delegate/SKILL.md) | [`worker-brief-template.md`](/skills/leapmux-delegate/references/worker-brief-template.md) |
| `leapmux-review` | Launch a read-only reviewer from a contrasting provider family with structured JSON Schema findings and source verification. | [`skills/leapmux-review/SKILL.md`](/skills/leapmux-review/SKILL.md) | [`review-schemas.md`](/skills/leapmux-review/references/review-schemas.md) |
| `leapmux-council` | Run two or more high-reasoning agents in parallel for root-cause analysis or architecture planning, with optional anonymous cross-examination. | [`skills/leapmux-council/SKILL.md`](/skills/leapmux-council/SKILL.md) | [`cross-examination.md`](/skills/leapmux-council/references/cross-examination.md) |
| `leapmux-handoff` | Transfer an active task via `agent fork` (cloning provider session history and Worker transcript, or passing `--fresh` for a clean empty session) or a fresh `agent open` (switching provider or moving Workers) with a structured briefing. | [`skills/leapmux-handoff/SKILL.md`](/skills/leapmux-handoff/SKILL.md) | [`handoff-template.md`](/skills/leapmux-handoff/references/handoff-template.md) |
| `leapmux-help` | Answer LeapMux setup and troubleshooting questions using live `/llms.txt` documentation and read-only diagnostics with secret redaction. | [`skills/leapmux-help/SKILL.md`](/skills/leapmux-help/SKILL.md) | [`diagnostics-checklist.md`](/skills/leapmux-help/references/diagnostics-checklist.md) |

## Installing skills

Choose whichever method fits your workflow — all three install the same bundled playbooks and companion references:

{{< tabs >}}

{{< tab name="LeapMux CLI" selected=true >}}

The CLI bundles the six LeapMux skills for offline installation. The shared user directory is `~/.agents/skills`. The `auto` target also detects user directories for installed harnesses. Claude uses its configured `CLAUDE_CONFIG_DIR` or `~/.claude`. Antigravity's user directory is `~/.gemini/config/skills`. For a remote request, the selected Worker resolves its own directories.

```sh
# Install all skills into auto-detected targets (~/.agents/skills, plus ~/.claude/skills when present)
leapmux skill install --all

# Target one or more explicit directories: agents, claude, codex, cursor, gemini, or dir:<path>
leapmux skill install --all --target agents --target gemini

# Install specific skills into the current repository (.agents/skills, plus .claude/skills if present)
leapmux skill install leapmux leapmux-delegate --scope project

# Install and enable startup auto-sync on a remote Worker
leapmux skill install --all --worker name:build-box --auto-sync

# Uninstall managed copies from the Claude target on the Worker
leapmux skill uninstall --worker name:build-box --target claude

# Inspect installed status, diff local changes, view a skill, or remove one
leapmux skill status
leapmux skill diff
leapmux skill show leapmux-review
leapmux skill uninstall leapmux-council
```

{{< /tab >}}

{{< tab name="Preferences" >}}

Open **Preferences → Developer tools**. **Chat & Composer → Agent skills** opens the same page.

{{< screenshot src="preferences-agent-skills" alt="Agent Skills entry in Preferences linking to Developer tools" caption="Return to Developer tools to change an existing skill selection." >}}

1. Select the destinations and open **Review setup**.
2. Choose **Agent Skills**, the skills, and their target directories. Selecting only Claude's directory writes only there. The review identifies existing copies when two harnesses discover the same skill.
3. Choose whether to update skills at Worker startup. Each Worker refreshes every selected skill in every selected directory. Unchecking a skill or directory keeps its installed files.
4. Review the resolved directories and files on each machine. Apply the changes. Open **Review uninstall** under **Agent Skills** to remove owned copies from specific directories. If one of those directories is in the Worker's selection, uninstall also removes that skill from the Worker's selection across all directories. The review lists the files that stop receiving updates and the copies that stay installed.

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

```sh
leapmux skill install leapmux-review --target claude --dry-run
leapmux skill diff leapmux-review --worker name:build-box --target claude
leapmux skill uninstall leapmux-review --target claude --dry-run
```

LeapMux tracks installed skill versions and file checksums so updates stay safe:

- **Unmodified managed skills** refresh cleanly on `leapmux skill install` or Worker startup auto-sync while keeping any extra files you added.
- **Locally edited or pre-existing unmanaged skills** are never overwritten or deleted unless you pass `--force`. Run `leapmux skill diff` to inspect file-level unified diffs against the bundled catalog before overwriting local edits.
- **Symlinked skill paths** are refused for writes and removals to prevent modifying files outside the target directory.

## Machine-readable documentation

LeapMux also publishes [`/llms.txt`](/llms.txt), indexing every documentation page's plain Markdown companion (`/docs/.../index.md`) alongside all raw `/skills/<name>/SKILL.md` files.

## Related chapters

- [CLI Guide](/docs/using/cli-guide/) — the `leapmux` automation commands that Agent Skills orchestrate.
- [Settings & Preferences](/docs/using/settings/#chat--composer) — managing Agent Skills per Worker in Preferences.
