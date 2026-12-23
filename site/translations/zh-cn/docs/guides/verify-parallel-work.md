---
title: "合并前验证并行工作"
description: "在这台或另一台机器上，用临时副本测试多个分支合并后的更改。您的分支和 worktree 保持不变。"
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

两个分支可能各自都能通过测试，合在一起却会失败。例如，一个智能体重命名了一个函数，另一个智能体新增了一处对旧名称的调用。Git 可以无冲突地合并这两项更改，但测试会在 `main` 上失败。

本指南介绍如何先测试合并后的结果。LeapMux 会在单独的副本中合并分支，并在其中运行您的测试。它不会更改您的分支、worktree 或 `main`。

示例使用[并行运行智能体](/docs/guides/parallel-agents/)中的分支 `rate-limit` 和 `rate-limit-docs`。

## 开始之前 {#before-you-begin}

- 同一个仓库的两个或更多 worktree。每个分支的工作都已提交。
- 一条可以在全新副本中测试您的项目的命令。示例使用 `npm ci && npm test`。
- 一个没有子模块的仓库。此检查不支持子模块。

## 让智能体检查 {#ask-an-agent}

应用中没有用于此检查的按钮。最快的方法是让在该仓库中工作的智能体进行检查。请将其中的名称和命令替换为您自己的：

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

如果您使用 [`/leapmux-delegate`](/docs/cli/agent-skills/)，智能体会在您合并之前自行完成此检查。

## 自行检查 {#check-it-yourself}

在主 checkout 中打开 LeapMux 的终端标签页。这样，以下命令就会使用这台机器和这个仓库。

1. 查找两个分支都更改过的文件，以及合并冲突：

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   该命令会列出两个分支都更改过的文件。包含两个 worktree 的那一行以 `clean` 或 `conflict` 开头。如果出现冲突，让其中一个智能体将另一个分支合并到它自己的分支中，然后重新开始。

2. 合并这些分支，并将结果保存为快照。快照包含合并后的文件，但不包含分支和历史记录。分支的排列顺序就是合并的顺序：

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   如果某个 worktree 中有未提交的更改，该命令会停止。让智能体提交这些更改。也可以添加 `--committed` 以忽略这些更改，或者添加 `--working` 以包含它们。只有同时添加 `--include-untracked <path>` 时，`--working` 才会包含新文件。

3. 在快照上运行测试：

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux 会将文件写入临时文件夹，在其中运行命令，然后删除该文件夹。该命令会输出 `passed`，退出码为 0；或者输出 `failed` 以及测试输出的末尾部分，退出码为 1。使用 `--require-current` 时，如果自第 2 步以来有分支发生了更改，则退出码为 5。

临时文件夹只包含 Git 跟踪的文件。其中没有 `node_modules`，也没有 `.env`，因此您的命令必须创建它所需的内容。临时文件夹不是沙盒：命令会以您的权限运行。

测试通过后，照常合并分支，并在 `main` 上再次运行测试。如果在此期间 `main` 有了新的提交，或者某项测试会读取 Git 历史记录，这一步就很重要。

## 在另一台机器上检查 {#check-it-on-another-machine}

如果您在 Mac 上工作但需要在 Linux 上测试，或者您的电脑速度太慢，可以使用此方法。另一台机器必须是您的 [Worker](/docs/machines/workers/) 之一。它不需要仓库的副本。

1. 查看 LeapMux 将要发送的内容，并检查该机器是否就绪。此步骤尚不会发送任何内容：

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   第一条命令会列出每个文件。检查其中是否包含被误提交的机密信息。

2. 发送快照，并在该机器上运行测试：

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

重复使用 `--on` 可以同时使用多台机器。所有机器都就绪后，测试才会开始。

`Ctrl+C` 只会结束输出，测试会继续运行。该命令在开始时会输出此次测试运行的 ID。您可以使用该 ID 稍后查看结果，或者停止测试：

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## 如果出现问题 {#if-something-goes-wrong}

- **结果中显示 `cleanup unconfirmed`：**\ LeapMux 无法确认程序已经结束，也无法确认临时文件夹已经删除。请先检查该机器，再重新运行该命令。
- **启动测试的过程中连接中断：**\ 使用 `leapmux worktree status <run>`。如果显示 `unknown`，表示 LeapMux 无法判断测试是否已经开始。取消该测试运行，然后启动新的测试运行。
- **启动时间过长：**\ 每台机器必须在 15 分钟内就绪，其中包括传输时间。通过延迟为 30 ms 的连接传输 1 GiB，所需时间就已超过此限制。大小上限为 2 GiB。
- **快照已不存在：**\ LeapMux 会在 24 小时后删除快照。请创建新的快照。
- **缺少 Git LFS 的文件：**\ 对于这些文件，临时文件夹中只有很小的指针文件。

## 后续步骤 {#next-steps}

- [审查更改并发送评论](/docs/guides/review-a-change/)：在合并之前查看每个智能体的更改。
- [通过 CI 运行智能体](/docs/guides/run-in-ci/)：无需手动运行命令即可测试每次推送。
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify)：查看所有标志，以及供脚本使用的输出。
