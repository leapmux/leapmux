---
title: "Get a Second Opinion"
description: "Let an agent of another company review a change before you merge it: in the app, with the /leapmux-review skill, or in a script with a checked reply."
type: docs
weight: 4
---

An agent that reviews its own change often misses the same mistake twice. This guide shows how to let a second agent, with a model of another company, read the change and report what is wrong.

In the example, Claude Code wrote the change and Codex reviews it.

## Before you begin

- A change on a branch, committed or not.
- A second agent that works in LeapMux. See [Supported Agents](/agents/).

## In the app

1. Select the tab of the agent that wrote the change. A new agent then starts in the same folder.
2. Click **New Agent** in the tab bar. Keep **Use Current State**, so that the reviewer sees the same files.
3. Select Codex below the message box.
4. Click **More Agent Options** (**…**). In the list **Settings**, open **Permissions**, and select **Read Only**. Codex then asks you before it changes a file. For another agent, keep a mode that asks you.
5. Type the task, and click **Send**:

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. Read the report, and check each problem in the code. A reviewer can be wrong too.
7. Select a correct report in the chat, and click **Copy**. Paste it into the composer of the first agent, and ask for the correction.
8. Close the tab of the reviewer. The folder and the change stay.

## With the skill

{{< tip-of-the-day >}}
Install the Agent Skills and type /leapmux-review in the tab of an agent. It starts a reviewer from another company and checks each report in the code.
{{< /tip-of-the-day >}}

The agent that wrote the change can start the reviewer itself. [Install the Agent Skills](/docs/cli/agent-skills/), and send this message in the tab of that agent:

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

The reviewer opens as a child tab. Your agent waits for it, compares each reported problem with the code, and tells you which ones are real.

To run two reviewers from contrasting model vendors in parallel and merge their findings, pass `--reviewers 2` (or repeat `--provider`):

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

To use a [role](/docs/workspace/shared-memory/#give-an-agent-a-role) that defines your preferred reviewers and instructions, pass `--role <role>` (with `--reviewers <n>` to cap how many ready agents of the role open):

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## From a script

A script needs a reply that it can read. With `--output-schema`, LeapMux checks the reply against a JSON Schema. When the reply does not match, LeapMux asks the agent again, at most two times.

Run these commands in a terminal tab of LeapMux in the folder of the change. LeapMux sets `LEAPMUX_DIR` there, and it tells Git to ignore the `tmp` folder below it. First, write the schema:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Then start the reviewer, and wait for its reply:

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

The command prints the JSON reply and exits with `0`. Without `--provider`, `--model`, `--effort`, or `--permissions`, `leapmux agent open` uses your [launch defaults](/docs/agents/permissions/#launch-defaults). It exits with `6` when the time runs out, when the reviewer waits for your approval, or when no reply matched the schema. In that case, look at what the reviewer needs:

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

Answer the reviewer, or give it more time. Then ask for the reply again, because LeapMux checks a reply only while a command waits for it:

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

At the end, close the reviewer. `--worktree keep` makes sure that the folder and the branch stay:

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` prints more schemas, for example for the review of a plan.

## Next steps

- [Review a Change and Send Comments](/docs/guides/review-a-change/) — send your own comments on single lines.
- [Run Agents from CI](/docs/guides/run-in-ci/) — run an agent from a CI job.
- [Agent Skills](/docs/cli/agent-skills/) — ask several agents for one difficult decision with `/leapmux-council`.
