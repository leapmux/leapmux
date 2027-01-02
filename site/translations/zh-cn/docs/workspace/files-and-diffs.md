---
title: "文件与差异"
description: "查看智能体更改了哪些内容，比较文件的不同版本，将代码行连同评论发回给智能体，并预览 Markdown、图片和 HTML。"
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

右侧边栏的 **Files** 分区显示当前标签页的文件夹，该文件夹位于运行此标签页的机器上。您可以在此查看智能体更改的内容、阅读文件，并将代码行连同评论发回给智能体。

此处无法编辑文件。请让智能体编辑，或在[终端标签页](/docs/workspace/terminals/)中使用编辑器。

## 查看智能体更改的内容 {#see-what-an-agent-changed}

1. 选择智能体的标签页。**Files** 随即显示该智能体的文件夹。
2. 选择分区顶部的 **Changes**。列表会显示与上一次提交不同的每个文件，以及每个新文件。
3. 点击文件。该文件会在标签页中以差异形式打开，比较上一次提交（`HEAD`）与磁盘上的文件。
4. 点击 **Split** 可以并排查看两个版本，点击 **Unified** 可以在一栏中查看。**Preferences → Appearance → Diff view** 用于设置之后打开的差异所采用的布局。

{{< screenshot src="file-browser-diff" alt="启用 Changes 筛选器的 Files 分区，列出三个已更改的文件及其添加和删除的行数。旁边打开了 backoff.go 的差异。" caption="Changes 筛选器列出与上一次提交不同的文件。点击即可打开差异。" >}}

差异会随文件更新：当智能体再次更改文件时，已打开的标签页会显示新版本。

如需从头到尾审查一项更改（包括提交），请参阅[审查更改并发送评论](/docs/guides/review-a-change/)。

### 已暂存和未暂存的更改 {#staged-and-unstaged-changes}

在分区顶部选择的筛选器决定点击文件时打开的内容。**Branch** 和 **Changes** 会实时显示文件数量：

| 筛选器 | 列表中的文件 | 点击后打开 |
| --- | --- | --- |
| **All** | 所有文件 | 磁盘上的文件 |
| **Branch** | 与基准分支不同的文件，涵盖提交、未提交的更改和新文件 | 该分支最初所基于的版本与磁盘上文件的比较 |
| **Changes** | 有未提交更改的文件，以及新文件 | `HEAD` 与磁盘上文件的比较 |

当仓库中有已暂存的更改时，**Changes** 会在筛选栏下方显示 **All**、**Staged** 和 **Unstaged** 按钮。选择 **Staged** 只显示已暂存文件，并打开 `HEAD` 与暂存副本的比较；选择 **Unstaged** 只显示未暂存文件，并打开 `HEAD` 与磁盘上文件的比较。

在标签页中，**Base** 显示该分支最初所基于的版本，**HEAD** 显示上一次提交的版本，**Working** 显示磁盘上的文件。

如果文件同时有已暂存和未暂存的更改，会另外出现两个按钮。**vs Working** 比较 `HEAD` 与磁盘上的文件。**vs Staged** 比较 `HEAD` 与暂存副本，暂存副本就是下一次提交将包含的内容。

{{< screenshot src="file-browser-split-diff" alt="Split 视图中的差异。上方的工具栏显示 Base、HEAD、Working、Unified、Split、vs Working、vs Staged 和 Mark Viewed。" caption="文件上方的按钮用于选择版本、布局和比较方式。" >}}

### 分支的所有更改 {#everything-that-a-branch-changes}

如果智能体会提交其工作成果，请选择 **Branch**。列表上方的文字显示文件数量和基准分支，例如 **4 changed since main**。点击该文字可以[选择其他基准分支](/docs/guides/review-a-change/#choose-the-base-branch)。

- 差异上方的 **Mark Viewed** 用于标记您已读过的文件。该标记只对文件当前的内容有效。文件再次更改后，其标签页会显示 **Changed since last review**，点击 **Since Last Review** 则只显示这次更改。
- **Branch** 和 **Changes** 默认均以 **Tree View** 打开，并共享 **Tree View** / **Flat List** 切换状态。在 **Branch** 中，**Sort By → Review Risk** 按便于审查的顺序排列文件：首先是数据库 schema 和 API 定义，其次是构建文件和锁文件，最后是源代码、测试和文档。
- 选中内容后，工具栏中的 **Comment** 可用于编写带 Markdown 格式和可选文件附件的评论草稿，支持差异（可同时选中删除的行和新增的行）、源文件、渲染后的 Markdown、HTML 预览、artifact、聊天消息或终端输出。代码和差异中的评论会内联显示在对应代码行下方；渲染文本、artifact 和聊天消息中的评论会以高亮和图钉标记显示。针对终端输出的评论只显示在 **Drafts** 中。在标题栏或文件下方打开 **Drafts**，即可筛选、跳转到对应位置、编辑草稿，或将草稿发送给选定的智能体。针对代码行的评论会显示在包含这些行所属版本的每个视图中。例如，在与磁盘上的文件比较的差异中，针对新增行的评论也会显示在 **Working** 中。未保存评论的编辑器遵循相同的规则，并会保留其中的文本。如果评论对应的行不再包含您所评论的文本（例如智能体编辑文件之后），评论会留在原来的行，并显示 **Anchor moved** 和您所评论的文本。文件处于打开状态时，**Drafts** 也会显示相同的徽标。当视图无法显示某条评论时，文件下方的栏会说明原因：**1 comment in another version**、**1 comment on a line not shown here** 或 **1 comment past the shown part**。未保存的评论在该处显示为 **1 unsaved comment**。点击该处的 **Show** 即可转到该评论。

您的已查看标记属于该分支，而评论草稿则跨工作空间的每个标签页保留，包括 Git 仓库之外的文件夹以及处于 detached HEAD 状态的 checkout。您可以在所有设备上看到它们，`leapmux git review` 使用的也是同一组分支评论和标记。在其他设备上或通过命令行进行的更改会立即显示。将文件标记为已查看仍然需要检出分支，因此处于 detached HEAD 状态时 **Mark Viewed** 处于禁用状态。

{{< screenshot src="branch-review-comments" alt="启用 Branch 筛选器的 Files 分区，显示 3 changed since main 和 1 of 3 viewed，旁边是 backoff.go 的差异，其中包含 Mark Viewed、第 18 至 19 行的审查评论草稿，以及 Send 2 Comments 按钮" caption="Branch 会列出分支上每个发生更改的文件、跟踪 Viewed 标记，并将审查评论草稿暂存起来一并发送。" >}}

## 将代码行发送给智能体 {#send-lines-to-an-agent}

1. 沿文件或差异的行号向下拖动，选择整行。您也可以只选择一部分文本。
2. 在出现的小工具栏中点击 **Quote**。可以先将鼠标指针停留在该按钮上，查看哪个智能体会收到这些行。
3. composer（聊天下方的消息输入框）中现在包含路径、行号和这些行。在其下方输入评论，然后发送消息。

LeapMux 会选择显示在屏幕上并且在同一个 checkout（即仓库的同一份副本）中工作的智能体。如果没有这样的智能体，则选择您上次使用的智能体。

同一工具栏中的 **Paste into Chat** 会插入相同的文本，但不带引用标记。**Copy** 会将其复制到剪贴板。

如果要就这些行提问，而不向智能体发送消息，请点击 **Ask in Side Chat…**。[侧边聊天](/docs/agents/side-chats/)会在这些行的下方打开。

{{< screenshot src="side-chat-inline" alt="Go 文件的差异，两个新增行的下方有一个侧边聊天。其中显示两个问题及其回答，以及用于追问的输入框。" >}}

如需在消息中提及整个文件，请打开该文件的 **`⋯`** 菜单，然后选择 **Mention in Chat**。这会将路径添加到消息中，例如 `@src/app.ts`。

## 查找文件 {#find-a-file}

在文件列表上方的搜索框中输入文字，即可在 **All**、**Branch** 或 **Changes** 中按文件名或路径筛选。在 **All** 中搜索时，还会查找未展开文件夹中匹配的文件；按 `Escape` 可清除筛选条件。

每当智能体完成一个轮次，LeapMux 都会重新读取该文件夹。如需在其他时间读取，请点击 **Refresh**（`⌘R` / `Ctrl+R`）。

分区标题栏中的图标提供其他功能：

- **Locate Active File** 在目录树中显示当前标签页的文件。
- **Collapse All** 折叠所有文件夹。
- **Hide Hidden Files** 和 **Show Hidden Files**（`⇧⌘H` / `Ctrl+Shift+H`）隐藏和显示 `.env` 之类的文件。LeapMux 默认显示这些文件。
- **Sort By** 按名称、修改日期、大小、类型或（在 **Branch** 中）**Review Risk** 对文件排序。
- **Tree View** 和 **Flat List** 用于切换 **Branch** 和 **Changes** 的布局，并会在两个标签页之间记住您的选择。

一个智能体可以有[多个文件夹](/docs/agents/start-an-agent/)。此时，可以通过目录树上方的菜单选择 **Files** 显示的文件夹。

图标的颜色表示文件的状态。绿色表示新文件或已暂存的文件，琥珀色表示已更改的文件，红色表示合并冲突。名称旁的数字是更改的统计：`+16 -9 *1` 表示添加 16 行、删除 9 行，并有 1 个新文件。

如果文件夹中的条目超过 256 个，则显示按名称排序的前 256 个。

### 对文件或文件夹的操作 {#actions-on-a-file-or-a-folder}

每一行的 **`⋯`** 菜单包含以下操作：

- **Mention in Chat** 将路径添加到您发给智能体的消息中。
- **Open as Child Tab…** 在侧边栏中另一个标签页的下方打开该文件。
- **Open a Terminal Tab Here** 在该文件夹中启动 shell。
- **Copy Path** 和 **Copy Relative Path** 复制路径。
- **Download** 将文件保存到您的设备。LeapMux Desktop 中则是 **Save As…** 和 **Save to Downloads**。

{{< screenshot src="file-context-menu" alt="Files 分区中某个文件的菜单，显示其大小和修改日期，以及 Mention in Chat、Open as Child Tab、Copy Path、Copy Relative Path 和 Download。" caption="文件的菜单还会显示其大小和上次更改的时间。" >}}

## 查看文件 {#read-a-file}

| 类型 | 显示的内容 | 限制 |
| --- | --- | --- |
| 文本和代码 | 带有行号和语法高亮的文本 | 前 1 MiB，且最多 16,384 行 |
| Markdown | **Rendered View**、**Side-by-Side View** 或 **Source View** | 前 1 MiB |
| 图片 | 可以缩放和移动的图片 | 5.25 MiB |
| SVG | 图片、源代码，或两者 | 5.25 MiB |
| HTML | **Preview** 或 **Source** | 预览限 10 MiB |
| 任何其他文件 | 下载按钮，以及用于查看字节内容的 **Show Anyway** | |

LeapMux 会将超过 1,000 个字符的行截断。点击截断处的按钮可以显示该行的其余内容。

{{< screenshot src="file-viewer-markdown" alt="并排视图中的 README 文件，左侧为渲染后的文本，右侧为 Markdown 源代码。右上角的三个图标用于切换视图。" caption="三个图标用于将 Markdown 或 SVG 文件在渲染视图、双视图和源代码之间切换。" >}}

在 **Rendered View** 和 **Side-by-Side View** 中，包含两个或更多标题的长 Markdown 文件会在右上角显示一个浮动的 **Contents** 面板。滚动时面板会高亮显示当前小节，点击即可直接跳转到对应标题。在较宽的窗格中面板默认展开，点击 **Minimize Table of Contents** 会将其折叠为 **Show Table of Contents** 图标按钮，并为其他文件记住您的选择。在较窄的窗格中面板默认处于最小化状态。

如需缩放图片，请按住 `⌘` 或 `Ctrl` 并滚动滚轮，或者双指捏合。拖动即可移动图片。

### HTML 文件 {#html-files}

HTML 文件以不运行脚本的页面形式打开。点击 **Run Preview** 可以在隔离的预览中运行简单的脚本。文件更改时，LeapMux 会停止脚本并显示新版本。

预览只支持一部分 HTML 和 CSS。如需查看完整的页面，请点击地球图标 **Open in Offline Browser Tab**。页面随后会在没有网络连接的真实浏览器中运行。它是当前时刻的副本，不会随之后的更改而更新。对于需要服务器的页面，请在[浏览器标签页](/docs/workspace/browser/)中打开您的开发服务器。

## 保留文件的某个版本 {#keep-a-version-of-a-file}

使用文件顶部的 **Save as Artifact** 可以将内容保存为 [artifact](/docs/workspace/artifacts/)。artifact 会保留您保存的每个版本，即使文件之后发生更改或消失。在差异中，请先点击 **Working** 或 **HEAD**，因为 LeapMux 保存的是文件的一个版本，而不是差异。

## 如果出现问题 {#if-something-goes-wrong}

- **没有筛选器：**\ 该文件夹不在 Git 仓库中。如果您在启动器中选择了文件夹，但尚未打开标签页，请先点击 **Refresh**。
- **看不到最近的更改：**\ 点击 **Refresh**。
- **希望以文件形式查看暂存副本：**\ 没有按钮可以显示它。请在终端标签页中运行 `leapmux file open <path> --view-mode staged`。
- **文件在其标签页打开期间消失：**\ 让标签页保持打开。文件重新出现后，标签页会再次显示该文件。
- **需要某个已关闭智能体的 Scratch 文件夹中的文件：**\ 点击 **New Agent**，打开文件夹菜单，然后选择 **Previous Scratch Folders**。选择该文件夹并打开智能体。**Files** 随即显示该文件夹。

## 相关页面 {#related}

- [审查更改并发送评论](/docs/guides/review-a-change/)：从差异到提交。
- [Worktree 与分支](/docs/workspace/worktrees-and-branches/)：每个智能体的更改位于何处，以及如何推送这些更改。
- [Artifact](/docs/workspace/artifacts/)：保存、比较和引用成果。
