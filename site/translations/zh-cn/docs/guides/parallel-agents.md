---
title: "并行运行智能体"
description: "将一项任务分配给两个智能体，为每个智能体提供单独的 Git worktree，回答它们的问题，审查两份结果，将其合并，最后进行清理。"
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

本指南介绍如何将一项任务分配给两个同时工作的智能体。每个智能体都有自己的 Git worktree，即一个拥有自己分支的单独文件夹，因此智能体不会覆盖彼此的文件。

示例为一个 Web 服务的登录功能添加速率限制。Claude Code 编写代码，Codex 编写文档。

## 开始之前 {#before-you-begin}

- 一个至少有一个提交的 Git 仓库，位于运行智能体的机器上。
- 两个可以在 LeapMux 中使用的智能体。也可以将同一个智能体启动两次。
- 两项更改不同文件的任务。如果智能体更改了相同的行，合并时就会发生冲突。

## 在应用中 {#in-the-app}

1. 点击标签栏中的 **New Agent**，或者按 `⌘N` / `Ctrl+N`，然后选择仓库的文件夹。
2. 点击显示分支的按钮，例如 `main · Use Current State`，然后选择 **Create New Worktree**。
3. 在 **Branch name** 中输入 `rate-limit`，并检查 **Base branch** 是否为 `main`。
4. 在消息输入框下方选择 Claude Code，然后选择 **Keep Draft**。
5. 输入第一项任务，然后点击 **Send**：

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   智能体会在后台启动，启动器保持打开。
6. 在 **Branch name** 中输入 `rate-limit-docs`，选择 Codex，输入第二项任务，然后点击 **Send**：

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

左侧边栏现在为每个分支显示一行，其中包含该分支的智能体标签页。您可以处理其他工作。按 `⇧⌘A` / `Ctrl+Shift+A` 可以转到下一个需要您处理的标签页，然后回答其中的问题或处理审批请求。

两个智能体都完成后，按以下步骤完成收尾：

1. 审查每个分支。具体方法请参阅[审查更改并发送评论](/docs/guides/review-a-change/)。
2. 让每个智能体提交自己的工作。
3. 在主 checkout 中打开一个终端标签页，然后合并分支。将 `npm test` 替换为您的项目的检查命令：

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. 关闭每个智能体的标签页，并在对话框中选择 **Delete Worktree**。此操作还会删除分支，合并之后不再需要该分支。

## 使用一个协调智能体 {#with-one-coordinator}

一个智能体可以为您完成这些步骤。[安装 Agent Skills](/docs/cli/agent-skills/)，在仓库中启动一个智能体，然后发送以下消息：

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

新的智能体会作为子标签页显示在协调智能体下方。协调智能体会回答它们的常规问题，审查它们的更改，并在执行有风险的操作之前询问您。如果您定义了一个包含多个智能体的[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，也可以使用该角色让多个智能体共同对比方案：

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="一个智能体将自己的 tile 拆分为网格，并启动三个智能体作为子标签页，每个智能体都在自己的 Git worktree 中工作。这些子标签页显示在侧边栏中该智能体的下方。它们各自编辑一个文件，然后由第一个智能体报告它们的结果。" caption="一个智能体启动另外三个智能体，等待它们完成，然后报告结果。" >}}

## 从命令行操作 {#from-the-command-line}

在主 checkout 中打开 LeapMux 的终端标签页，并确保当前分支为 `main`。这样，以下命令就会使用这台机器和这个仓库。

启动两个智能体，并保留它们的 ID：

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

每个智能体会使用您的[启动默认值](/docs/agents/permissions/#launch-defaults)（默认为 **Smart** 权限）启动，从而减少提问的次数。详情请参阅[权限与审批](/docs/agents/permissions/)。

一直等到每个智能体都完成工作或需要您回答：

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

如果第二条命令显示了请求，请在该智能体的标签页中处理，或者使用 `leapmux agent approve "$A"`。然后再次运行这两条命令。

查看两项更改，将其合并，然后运行检查：

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

关闭标签页，并移除 worktree 及其分支。`worktree remove` 会拒绝删除在其他任何地方都不存在的提交，例如既未合并也未推送的分支中的提交：

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## 后续步骤 {#next-steps}

- [合并前验证并行工作](/docs/guides/verify-parallel-work/)：在改动 `main` 之前测试合并后的结果。
- [听取另一个智能体的意见](/docs/guides/second-opinion-review/)：让另一个智能体审查结果。
- [关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)：保留或删除工作成果，并查找旧的 worktree。
