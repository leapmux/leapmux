---
title: "Get a Second-Opinion Review"
description: "Spawn a read-only reviewer from a contrasting provider family using /leapmux-review and JSON-schema-validated output."
type: docs
weight: 2
---

A coding agent that just wrote a patch often repeats the same blind spots when reviewing its own diff. LeapMux lets you spawn a fresh, **read-only** reviewer from a contrasting provider family — for example Codex reviewing Claude Code, or Claude Code reviewing Codex — without leaving your workspace.

## Prerequisites

- At least two coding-agent providers available on your Worker (`leapmux agent providers`).
- Optional: install the `leapmux-review` skill. Local installs default to `--target auto`, which writes to `~/.agents/skills` and automatically includes `~/.claude/skills` when `~/.claude` exists:

```sh
leapmux skill install leapmux leapmux-review
```

## Prompt your agent with `/leapmux-review`

{{< tip-of-the-day >}}
Run `/leapmux-review --provider <other>` in the implementing tab to spawn a read-only reviewer that verifies defects.
{{< /tip-of-the-day >}}

Inside the agent tab that implemented your change, ask for an independent audit:

```text
/leapmux-review --provider codex Review the diff on this branch against main for correctness bugs, race conditions, and missing error handling. Do not edit any files; report verified findings with file paths and line numbers.
```

The `leapmux-review` skill checks available providers, writes a self-contained read-only brief, waits for the reviewer to settle, and verifies every reported defect against the real source code before reporting back.

## Run a schema-validated review from the CLI

For scripts, CI checks, or coordinator pipelines, pair `--wait` with `--output-schema` and `--schema-retries`. The command validates the reviewer's final reply against your JSON Schema and sends corrective follow-up turns automatically (up to `--schema-retries`, default `2`) if validation fails.

Create `$LEAPMUX_DIR/tmp/` and write a minimal JSON Schema to `$LEAPMUX_DIR/tmp/review-schema.json`. LeapMux sets `LEAPMUX_DIR` in each agent and terminal that it starts:

```sh
# LeapMux sets LEAPMUX_DIR in each agent and terminal. Elsewhere, use the repository's .leapmux.
export LEAPMUX_DIR="${LEAPMUX_DIR:-$(git rev-parse --show-toplevel)/.leapmux}"
mkdir -p "$LEAPMUX_DIR/tmp"
cat <<'EOF' > "$LEAPMUX_DIR/tmp/review-schema.json"
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "request_changes"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "summary"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "summary": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Next, write a read-only brief to `$LEAPMUX_DIR/tmp/review-brief.md` specifying the branch, scope, and a strict no-edits rule (`Read-only review. Do NOT edit, create, or delete files, and do NOT run mutating commands.`). Then launch and wait:

```sh
leapmux agent open \
  --dir . \
  --provider codex \
  --title review-auth \
  --no-focus \
  --wait \
  --timeout 15m \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --schema-retries 2 \
  --file "$LEAPMUX_DIR/tmp/review-brief.md"
```

LeapMux prints the validated JSON reply to stdout and exits `0`. If `--timeout` passes, the reviewer stops at a permission prompt, or `--schema-retries` runs out, the command exits `6`. Inspect what happened before retrying:

```sh
leapmux agent requests title:review-auth
leapmux agent messages title:review-auth --limit 5
```

When finished, close the one-off reviewer tab — pass `--worktree keep` so closing the tab never removes your branch or working tree if it is the last tab on that checkout:

```sh
leapmux agent close title:review-auth --worktree keep
```

## Next steps

- [Agent Skills](/docs/using/agent-skills/) — view bundled `review-schemas.md` templates with `leapmux skill show leapmux-review --reference review-schemas`.
- [Automate Agents & Terminals Without Polling](/docs/recipes/cli-automation/) — build reliable event-driven pipelines around `--output-schema` and `--request-id`.
