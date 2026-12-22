---
title: "审查更改并发送评论"
description: "阅读智能体更改的差异，将个别行连同评论发回，看着智能体完成修改，然后提交、推送并创建拉取请求。"
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

本指南介绍如何像审查同事的工作一样审查智能体的工作：阅读差异，对代码行发表评论，检查修改，并推送结果。

{{< video-clip src="review-and-fix" alt="更改的差异显示在聊天旁边。审查者沿三行代码的行号向下拖动，将这些行连同说明引用到智能体的 composer 中，智能体随后更正比较逻辑，差异也随文件更新。" caption="沿行号向下拖动，将这些行连同说明一起引用，然后看着差异随修改更新。" >}}

## 开始之前 {#before-you-begin}

- 智能体更改了 Git 仓库中的文件，并且已完成其轮次。
- 该更改尚未提交。LeapMux 将文件与最后一个提交进行比较，因此已提交的更改不会显示差异。对于这种情况，请参阅[智能体已经提交](#the-agent-already-committed)。

## 在应用中审查更改 {#review-the-change-in-the-app}

1. 选择智能体的标签页。右侧的 **Files** 分区显示该智能体的文件夹。如果右侧边栏已隐藏，按 `⇧⌘]` / `Ctrl+Shift+]`。
2. 选择 **Changed**。列表会显示每个已更改的文件和每个新文件。
3. 点击一个文件。其差异会在标签页中打开。如需同时查看聊天，点击标签栏上的 **Split Vertically**，然后将该文件的标签页拖到新 tile 的标签栏上。
4. 沿要讨论的代码旁的行号向下拖动，然后点击 **Quote**。路径、行号和代码会进入 composer，即智能体的消息输入框。
5. 在引用的行下方写下您的评论，例如：

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. 对其他行重复第 3 步至第 5 步。然后点击 **Send**。
7. 留意差异的变化。差异会随文件更新，因此智能体保存修改后，您会立即看到。
8. 点击 **New Terminal**，在同一个文件夹中打开终端，然后运行您的项目的检查命令，例如 `npm test`。

重复以上步骤，直到您认可该更改。

## 提交、推送并创建拉取请求 {#commit-push-and-open-a-pull-request}

将这些操作交给智能体。它了解更改的内容，因此可以编写提交消息：

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux 没有用于拉取请求的命令。让智能体创建拉取请求，或者在终端标签页中运行您的 Git 托管平台的工具。例如，使用 GitHub CLI：

```sh
gh pr create --fill
```

关闭 worktree 的最后一个标签页时，LeapMux 会询问如何处理文件夹和分支。[关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/) 说明了每个选项。

## 智能体已经提交 {#the-agent-already-committed}

此时，**Changed** 列表是空的。在智能体的文件夹中打开一个终端标签页，然后将分支与 `main` 进行比较：

```sh
leapmux git diff --base main
```

输出中还包含未提交的更改。发送评论时，请附上路径和行号。如需在 **Changed** 列表中看到下一项更改，请告诉智能体在您审查之前不要提交。

## 从命令行操作 {#from-the-command-line}

在智能体的文件夹中打开 LeapMux 的终端标签页。阅读差异，并列出您的智能体：

```sh
leapmux git diff --base main
leapmux agent list
```

发送评论。将 `rate-limit` 替换为您的智能体的标题。使用 `--wait` 时，命令会在智能体完成后输出回答：

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
```

检查结果，提交更改，然后推送分支：

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## 后续步骤 {#next-steps}

- [听取另一个智能体的意见](/docs/guides/second-opinion-review/)：在您审查之前，先让另一个智能体审查更改。
- [文件与差异](/docs/workspace/files-and-diffs/)：了解已暂存的更改、拆分视图和其他文件类型。
- [合并前验证并行工作](/docs/guides/verify-parallel-work/)：将多个智能体的更改放在一起检查。
