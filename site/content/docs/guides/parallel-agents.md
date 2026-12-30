---
title: "Run Agents in Parallel"
description: "Split one task over two agents, give each one its own Git worktree, answer their questions, review both results, merge them, and clean up afterwards."
type: docs
weight: 1
---

This guide splits one task over two agents that work at the same time. Each agent gets its own Git worktree, which is a separate folder with its own branch, so the agents do not overwrite each other's files.

The example adds a rate limit to the login of a web service. Claude Code writes the code, and Codex writes the documentation.

## Before you begin

- A Git repository with at least one commit, on the machine that runs your agents.
- Two agents that work in LeapMux. You can also start the same agent twice.
- Two tasks that change different files. Agents that change the same lines give you a conflict when you merge.

## In the app

1. Click **New Agent** in the tab bar, or press `⌘N` / `Ctrl+N`, and choose the folder of your repository.
2. Click the button with the branch, such as `main · Use Current State`, and choose **Create New Worktree**.
3. Type `rate-limit` as the **Branch name**, and check that the **Base branch** is `main`.
4. Select Claude Code below the message box, and select **Keep Draft**.
5. Type the first task, and click **Send**:

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   The agent starts in the background, and the launcher stays open.
6. Type `rate-limit-docs` as the **Branch name**, select Codex, type the second task, and click **Send**:

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

The left sidebar now shows one row for each branch, with the tab of its agent. You can work on something else. Press `⇧⌘A` / `Ctrl+Shift+A` to go to the next tab that needs you, and answer its question or its approval prompt.

When both agents are done, finish the work:

1. Review each branch. [Review a Change and Send Comments](/docs/guides/review-a-change/) shows how.
2. Ask each agent to commit its work.
3. Open a terminal tab in the main checkout, and merge the branches. Replace `npm test` with the check of your project:

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. Close the tab of each agent, and choose **Delete Worktree** in the dialog. This also deletes the branch, which you do not need after the merge.

## With one coordinator

{{< tip-of-the-day >}}
Install the Agent Skills and type /leapmux-delegate in one agent. It splits your task, starts the other agents in their own worktrees, and reports back.
{{< /tip-of-the-day >}}

One agent can do these steps for you. [Install the Agent Skills](/docs/cli/agent-skills/), start one agent in the repository, and send this message:

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

The new agents open as child tabs below the coordinator. It answers their routine questions, reviews their changes, and asks you before it does something risky. If you defined a [role](/docs/workspace/shared-memory/#give-an-agent-a-role) with several agents, you can also ask a council to compare approaches with that role:

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="One agent splits its tile into a grid and starts three agents as its child tabs, each in its own Git worktree. The child tabs appear below it in the sidebar. Each of them edits a file, and the first agent reports their results." caption="One agent starts three others, waits for them, and reports the results." >}}

## From the command line

{{< tip-of-the-day >}}
Run `leapmux agent wait` with several agents to continue a script as soon as each of them finishes or asks a question.
{{< /tip-of-the-day >}}

Open a terminal tab of LeapMux in the main checkout, on the branch `main`. The commands then use this machine and this repository.

Start both agents, and keep their IDs:

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

Each agent starts with your [launch defaults](/docs/agents/permissions/#launch-defaults) (**Smart** permissions by default), which lowers the number of questions. [Permissions and Approvals](/docs/agents/permissions/) explains it.

Wait until each agent finishes or needs an answer:

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

If the second command shows a request, answer it in the tab of the agent, or with `leapmux agent approve "$A"`. Then run both commands again.

Read both changes, merge them, and run your check:

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

Close the tabs, and remove the worktrees with their branches. `worktree remove` refuses to delete commits that exist nowhere else, such as those of a branch that you neither merged nor pushed:

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## Next steps

- [Verify Parallel Work Before You Merge](/docs/guides/verify-parallel-work/): test the combined result before you touch `main`.
- [Get a Second Opinion](/docs/guides/second-opinion-review/): let another agent review the result.
- [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/): keep the work or delete it, and find old worktrees.
