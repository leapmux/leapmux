---
title: "Run Parallel Coding Agents"
description: "Run three coding agents in isolated git worktrees, wait without polling, inspect their diffs, and merge the verified results."
type: docs
weight: 1
---

When a feature splits into independent slices — or when you want three providers to attempt the same refactor in parallel — linked git worktrees keep every agent from colliding with the others.

```mermaid
flowchart LR
  Coord["Coordinator Agent / CLI"]
  W1["Agent 1: feat/backend-api"]
  W2["Agent 2: feat/cli-flags"]
  W3["Agent 3: feat/docs-update"]
  Review["Wait & Inspect Diffs"]
  Main["Verify & Merge to main"]

  Coord --> W1
  Coord --> W2
  Coord --> W3
  W1 --> Review
  W2 --> Review
  W3 --> Review
  Review --> Main
```

## Prerequisites

- LeapMux running in solo or distributed mode with a git repository on your Worker.
- Optional: install the bundled `leapmux-delegate` skill so your coordinator agent knows this playbook natively. Local installs default to `--target auto`, which writes to `~/.agents/skills` and automatically includes `~/.claude/skills` when `~/.claude` exists:

```sh
leapmux skill install leapmux leapmux-delegate
```

## Prompt your coordinator agent

{{< tip-of-the-day >}}
Install Agent Skills and type `/leapmux-delegate` to split a task across parallel agents in isolated worktrees with auto-steering.
{{< /tip-of-the-day >}}

If you installed `leapmux-delegate`, open one coordinator agent in your repository and invoke `/leapmux-delegate`:

```text
/leapmux-delegate Split this task across three parallel agents in isolated worktrees off main:
1. backend-api: implement the rate-limiter middleware under src/api/ and add unit tests.
2. cli-flags: add the --rate-limit flag under src/cli/ with tests.
3. docs-update: document the rate-limit options in docs/config.md.
Wait without polling, inspect each diff, verify tests pass, and summarize what is ready to merge.
```

The skill starts or reuses the coordinator's request watcher before opening the children. The watcher follows the coordinator's spawned tabs, sends a `--steer` alert for each request handle, and keeps listening after each alert. See the [core skill](/skills/leapmux/SKILL.md) for the watcher command.

{{< screenshot src="coding-agent-chat" alt="LeapMux coding agent chat streaming inline Edit diffs and permission prompts across Claude Code, Antigravity, and Codex tabs" caption="Each parallel agent streams tool calls, inline diffs, and permission prompts in its own tab and worktree." >}}

## Run the same workflow from the CLI

{{< tip-of-the-day >}}
Run `leapmux agent wait children --any` to wake as soon as a child settles or asks for input.
{{< /tip-of-the-day >}}

You can also drive all three agents from an external shell or script. Run the following from your local copy of the repository. First create `$LEAPMUX_DIR/tmp/` and write each assignment to a file so multiline briefs never break shell quoting. LeapMux sets `LEAPMUX_DIR` in each agent and terminal that it starts, and adds the `.leapmux` categories, `tmp` among them, to `.git/info/exclude`:

```sh
# LeapMux sets LEAPMUX_DIR in each agent and terminal. Elsewhere, use the repository's .leapmux.
export LEAPMUX_DIR="${LEAPMUX_DIR:-$(git rev-parse --show-toplevel)/.leapmux}"
mkdir -p "$LEAPMUX_DIR/tmp"

cat <<'EOF' > "$LEAPMUX_DIR/tmp/brief-api.md"
Implement token-bucket rate-limiter middleware under src/api/ and add unit tests.
EOF

cat <<'EOF' > "$LEAPMUX_DIR/tmp/brief-cli.md"
Add the --rate-limit flag under src/cli/ and cover flag parsing with tests.
EOF

cat <<'EOF' > "$LEAPMUX_DIR/tmp/brief-docs.md"
Document the rate-limit configuration and examples in docs/config.md.
EOF
```

Replace the example values with the ID from `leapmux worker list` and the absolute repository path on that Worker. Check its provider aliases and registered `permission_presets` before launching the agents.

```sh
WORKER=your-worker-id
WORKER_REPO=/absolute/path/to/repo
leapmux agent providers --worker "id:$WORKER" --json
```

Launch three agents in isolated git worktrees branched off `main`. Each launch prefers Smart permissions. The Worker uses the ordinary launch settings if the provider cannot apply the complete Smart preset. Use `--permissions bypass` in place of the preference only when the user explicitly authorizes Bypass for the work.

```sh
A1=$(leapmux agent open --dir "$WORKER_REPO" --worker "id:$WORKER" --provider claude --prefer-permissions smart \
  --worktree feat/backend-api --base main \
  --title backend-api --no-focus --file "$LEAPMUX_DIR/tmp/brief-api.md" -q)
A2=$(leapmux agent open --dir "$WORKER_REPO" --worker "id:$WORKER" --provider codex --prefer-permissions smart \
  --worktree feat/cli-flags --base main \
  --title cli-flags --no-focus --file "$LEAPMUX_DIR/tmp/brief-cli.md" -q)
A3=$(leapmux agent open --dir "$WORKER_REPO" --worker "id:$WORKER" --provider agy --prefer-permissions smart \
  --worktree feat/docs-update --base main \
  --title docs-update --no-focus --file "$LEAPMUX_DIR/tmp/brief-docs.md" -q)
```

Wait until the first agent finishes or asks for input. Inside a coordinator agent tab, you can pass `children` instead of listing explicit IDs.

```sh
leapmux agent wait "$A1" "$A2" "$A3" --any --timeout 20m
```

Check the **REASON** column. For `request` or `waiting_for_user`, set `AGENT` to that row’s agent ID and inspect its requests. An async question can arrive while the agent is working or idle. For a permission request you intend to approve, set `REQUEST` to the handle shown by `agent requests`.

```sh
leapmux agent requests "$AGENT"
leapmux agent approve "$AGENT" "$REQUEST"
```

For a question, use `leapmux agent answer "$AGENT" "$REQUEST" --option 1` to choose the first option. An unanswered request matches again immediately. Repeat the wait with the remaining IDs. Remove a finished agent when its reason is `idle`.

## Inspect diffs and merge the results

{{< tip-of-the-day >}}
Close CLI agent tabs with `--worktree discard` after merging, or `--worktree keep` so removing the last tab never deletes your branch.
{{< /tip-of-the-day >}}

Never merge based on an agent's summary alone. Review each worktree's changes in the right-hand **Files** sidebar or from the command line:

{{< screenshot src="file-browser-diff" alt="LeapMux file browser with Changed git filter and inline syntax-highlighted unified diff viewer" caption="Inspect each worktree's changed files and inline diffs in the Files sidebar before merging." >}}

```sh
leapmux worktree list --worker "id:$WORKER" --dir "$WORKER_REPO"
WT=$(leapmux worktree get --worker "id:$WORKER" --dir "$WORKER_REPO" branch:feat/backend-api -q)
leapmux git diff --worker "id:$WORKER" --base main --dir "$WT"
leapmux worktree inspect --worker "id:$WORKER" "$WT"
```

Check for overlap and test the proposed combination before integration. Replace the sample check with a trusted command for your project. A disposable checkout has no original history and does not restrict what the command can do.

```sh
leapmux worktree overlap --worker "id:$WORKER" --dir "$WORKER_REPO" --base main --check-merge
SNAP=$(leapmux worktree preview --worker "id:$WORKER" --dir "$WORKER_REPO" --base main \
  branch:feat/backend-api branch:feat/cli-flags branch:feat/docs-update -q)
leapmux worktree status --worker "id:$WORKER" "$SNAP" --files
leapmux worktree verify --worker "id:$WORKER" --snapshot "$SNAP" --require-current -- task lint-backend
```

Stop on failure. Review any excluded work. The preview leaves the source checkouts intact. Merge or cherry-pick the verified commits only after checking their revisions and confirming the result is current. Run the checks again on the integrated branch. A merge resolution, a new base commit or a test that reads Git history can change the result. After the checks pass, close the finished agent tabs and choose what happens to each worktree:

```sh
# Discard temporary worktrees whose commits are already merged (or rejected attempts)
leapmux agent close "$A1" "$A2" "$A3" --worktree discard
```

Pass `--worktree keep` instead to leave a branch and directory on disk for further edits.

## Next steps

- [Agent Skills](/docs/using/agent-skills/) — install all bundled multi-agent playbooks.
- [Worktrees & Branches](/docs/using/worktrees-and-branches/) — learn how dirty-worktree protection works on close.
- [Get a Second-Opinion Review](/docs/recipes/second-opinion-review/) — audit the merged diff with a fresh provider.
