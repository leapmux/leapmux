---
title: "审查更改并发送评论"
description: "查看智能体在分支上所做的更改，对单行代码发表评论，用一条消息发送所有评论，然后提交、推送并创建拉取请求。"
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

本指南介绍如何像审查同事的工作一样审查智能体的工作：查看差异，对代码行发表评论，检查修改，并推送结果。

{{< video-clip src="review-and-fix" alt="更改的差异显示在聊天旁边。审查者沿三行代码的行号向下拖动，将这些行连同说明引用到智能体的 composer 中，智能体随后更正比较逻辑，差异也随文件更新。" caption="只有一条评论时的简便方式：将代码行引用到消息中，然后看着差异随修改更新。" >}}

## 开始之前 {#before-you-begin}

- 智能体更改了 Git 仓库某个分支上的文件，并且已完成其轮次。无论智能体是否已提交该更改，都可以进行审查。

## 在应用中审查更改 {#review-the-change-in-the-app}

1. 选择智能体的标签页。右侧的 **Files** 分区显示该智能体的文件夹。如果右侧边栏已隐藏，按 `⌥⌘]` / `Ctrl+Alt+]`。
2. 选择 **Branch**。列表会显示与基准分支（例如 `main`）不同的每个文件，涵盖该分支的提交、未提交的更改和新文件。
3. 点击一个文件。其差异会在标签页中打开。如需同时查看聊天，点击标签栏上的 **Split Vertically**。右键点击该文件的标签页，选择 **Move to Tile**，然后选择空 tile。
4. 沿要讨论的代码旁的行号向下拖动（可以同时选中删除的行和新增的行），然后点击小工具栏中的 **Comment**。在内联卡片中用 Markdown 写下您的评论，按需点击 **Attach File** 附加文件，再点击 **Add Comment**。例如：

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   此时，评论只是草稿，智能体尚未收到。您也可以在渲染后的 Markdown、HTML 预览、artifact、聊天消息或终端中选中文本，在那里添加评论草稿。

   如果不理解这些行的内容，请点击 **Ask in Side Chat…**，而不是 **Comment**。回答下方的 **Add as Comment** 会新建一条评论，并填入回答的文本。请参阅[在侧边聊天中提问](/docs/agents/chat/#ask-in-a-side-chat)。
5. 读完整个文件后，开启差异上方的 **Mark Viewed**。列表随后会显示您已查看的文件数量。
6. 对其他文件重复第 3 步至第 5 步。
7. 在标题栏或文件下方打开 **Drafts**，即可从任意标签页查看、编辑草稿或跳转到对应位置；在 **Target Agent** 菜单中选择接收者，再点击发送按钮（例如 **Send 3 Comments**）。智能体会收到一条包含所有评论的消息，每条评论都附有位置、引用片段和附件。较大的批次会自动按顺序拆分为多个部分发送。
8. 留意差异的变化。差异会随文件更新，因此智能体保存修改后，您会立即看到。
9. 如果文件在您标记之后发生更改，列表中该文件的 **Viewed** 徽标会消失。再次打开该文件，然后点击文件下方的 **Since Last Review**。差异随后只显示您标记之后的更改。
10. 点击 **New Terminal**，在同一个文件夹中打开终端，然后运行您的项目的检查命令，例如 `npm test`。

重复以上步骤，直到您认可该更改。如果希望改为将代码行放入您自己编写的一条消息中发送，请点击 **Quote**，而不是 **Comment**。具体方法请参阅[文件与差异](/docs/workspace/files-and-diffs/#send-lines-to-an-agent)。

当有三个或更多工作空间等待您审查时，左侧边栏会显示一条提示，例如 **127 unreviewed lines in 4 workspaces**。点击该提示可以查看每个工作空间中尚未审查的行数，选择一个工作空间即可在 **Branch** 中打开其已更改文件的列表。请参阅[查看尚未审查的内容](/docs/workspace/attention/#see-what-you-did-not-review)。

## 选择基准分支 {#choose-the-base-branch}

LeapMux 将分支与它从基准分支分出时的提交进行比较。因此，他人之后在 `main` 上所做的更改不会显示。

基准分支是 `origin` 的默认分支。如果没有远程仓库，则为 `main` 或 `master`。如需选择其他分支，请点击列表上方的文字（例如 **4 changed since main**），然后选择分支。LeapMux 会在此设备上为该 checkout 保留您的选择。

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

## 从命令行操作 {#from-the-command-line}

在智能体的文件夹中打开 LeapMux 的终端标签页。列出该分支更改的文件，并查看差异。`--base` 用于选择基准分支：

```sh
leapmux git review status --base main
leapmux git diff --base main
```

对某个文件的第 12 至 14 行发表评论，并将另一个文件标记为已查看。应用和命令行显示相同的评论和标记：

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

发送所有评论。将 `rate-limit` 替换为您的智能体的标题：

```sh
leapmux git review send title:rate-limit
```

如果文件在您标记之后发生更改，以下命令只显示标记之后的更改：

```sh
leapmux git review diff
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
- [Git 命令](/docs/reference/commands/git-and-files/#leapmux-git-review)：查看 `leapmux git review` 的所有选项。
- [合并前验证并行工作](/docs/guides/verify-parallel-work/)：将多个智能体的更改放在一起检查。
