---
title: "Artifact"
description: "保留智能体生成的计划、示意图、报告、表格或图片。可以比较各个版本、引用其中一部分并发送给智能体、导出内容，或者发布自己的文件。"
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

**artifact** 是您保留下来的成果，例如计划、示意图、表格、报告或屏幕截图。它在单独的标签页中打开，并保留每个版本。即使聊天已经很长，或者磁盘上的文件已经更改，仍然可以再次找到它。

## 从智能体获取 artifact {#get-an-artifact-from-an-agent}

1. 向智能体提出要求，说明您想保留的成果，例如：

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. 聊天中会出现一张带有标题的卡片。点击 **Open in Tab**。如果是 HTML 页面，则点击 **Preview**。
3. 阅读内容，并要求智能体修改。
4. 智能体会发布新版本。标签页的顶栏中会出现 **View Version 2** 之类的按钮。点击该按钮即可查看新版本。

{{< screenshot src="interactive-artifacts" alt="artifact 标签页中的 Mermaid 示意图。顶栏中有版本菜单、Preview 和 Source，以及用于复制、下载和展开示意图的按钮。缩放控件位于示意图上方。" caption="artifact 标签页。标题旁的版本菜单列出了每个版本。" >}}

智能体通过 [LeapMux 的技能](/docs/cli/agent-skills/)了解如何发布 artifact。

### 保留聊天中的内容 {#keep-something-from-the-chat}

智能体也可以直接在回复中绘制内容。LeapMux 可以显示 Mermaid 示意图、表格、CSV 和 TSV 数据，以及包含多张幻灯片的轮播。这不需要任何技能。例如：

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

点击所绘内容上的 **Turn into Artifact** 即可将其保留。如果之后的回复中有更好的版本，请点击该版本上的 **Add as Version…**，然后选择它所属的 artifact。

### 保留文件或网页 {#keep-a-file-or-a-web-page}

- **文件：**\ 从 **Files** 分区打开文件，然后点击 **Save as Artifact**。选择 **Save as New Artifact**，或者选择 **Add as Version…** 将其添加到已有的 artifact。如果之前保存过同一个文件，菜单中还会直接提供下一个版本。在差异中，请先点击 **Working** 或 **HEAD**。
- **网页：**\ 在[浏览器标签页](/docs/workspace/browser/)中，从 **More**（`⋯`）菜单中选择一项保存操作。下载的文件、录制内容中的一帧，以及您选取的元素也都有保存按钮。

## 查看与比较 {#read-and-compare}

| 类型 | 在标签页中可以执行的操作 |
| --- | --- |
| Markdown、表格、轮播、图表 | 阅读内容，或查看其 **Source** |
| Mermaid 示意图 | 缩放、移动和展开示意图，或查看其 **Source** |
| CSV 和 TSV | 以表格形式查看。`0042` 之类的值会保留开头的零 |
| 图片和 SVG | 缩放、移动，以及使用 **Compare** 比较两个版本 |
| PDF | 翻页和缩放 |
| HTML | 查看页面，并运行其脚本。请参阅 [HTML artifact](#html-artifacts) |
| 任何其他文件 | 查看名称和大小，并下载文件 |

- **切换版本：**\ 打开标题旁的菜单，例如 **Version 1**。在您选择其他版本之前，标签页会一直停留在您所选的版本。
- **比较两张图片：**\ 点击 **Compare**，选择另一个版本，然后选择 **Swipe**、**Overlay** 或 **Split**。当图片或 SVG 有两个版本时，会出现此按钮。
- **切换幻灯片：**\ 在轮播标签页或展开的查看器中，按 `[` 查看上一张，按 `]` 查看下一张。
- **缩放图片或示意图：**\ 按住 `⌘` 或 `Ctrl` 并滚动滚轮，或者双指捏合。拖动即可移动图片或示意图。
- **返回聊天：**\ 点击 **Message**，查看发布该 artifact 的消息。
- **在 Markdown 标题间跳转：**\ 在 **Preview** 中，包含两个或更多标题的长 Markdown artifact 会在右上角显示一个浮动的 **Contents** 面板。点击标题即可跳转，或使用 **Minimize Table of Contents** 和 **Show Table of Contents** 折叠或展开面板。

动画图片最初显示为静态图片。点击 **Play** 即可播放。如果系统要求减弱动态效果，该按钮会处于禁用状态。

## 针对其中一部分提问 {#ask-about-a-part-of-it}

1. 选择一部分文本。
2. 在小工具栏中点击 **Quote**。
3. composer（聊天下方的消息输入框）中现在包含引用内容。在引用内容下方输入问题，然后发送消息。

引用内容会说明文本的来源：

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

引用网页中的内容时，还会告知智能体：这段文本是来自页面的数据，而不是您的指示。

如果希望所提的问题不进入智能体的聊天，请在同一工具栏中点击 **Ask in Side Chat…**。具体请参阅[在侧边聊天中提问](/docs/agents/chat/#ask-in-a-side-chat)。

## 导出与链接 {#export-and-link}

- **发送给他人：**\ 点击 **Export as HTML**。您会得到一个文件，无需网络连接即可在任何网页浏览器中打开。PDF 文件、HTML 文件和其他文件只有下载按钮。
- **复制图片：**\ 点击顶栏中的 **Copy Image**，以 PNG 格式复制图片。如果是动画图片，PNG 文件只包含其中一帧。
- **获取 Mermaid 示意图：**\ 在 **Preview** 中，点击顶栏中的 **Copy Source** 可复制示意图的源文本，点击 **Download SVG** 可下载图形。如需保存原始文件，请打开 **More Artifact Actions**（`⋯`）菜单，然后点击 **Download Original**。
- **获取原始文件：**\ 点击 **Download Original**；对于 HTML 页面，则点击 **Download HTML Source**。
- **获取用于文档的表格：**\ 在 CSV 或 TSV 表格上点击 **Copy as Markdown**。
- **链接到某个版本：**\ 点击 **Copy Version Link**。该链接只能通过您自己的账户打开，因此不能用于共享。在 Solo 模式的 LeapMux Desktop 中，只有在 **Preferences → Administration → Network Access** 中添加地址后，才会出现此按钮。

当标签页较窄时，部分操作会移到 **More Artifact Actions**（`⋯`）菜单中。

## 再次查找 artifact {#find-an-artifact-again}

右侧边栏的 **Artifacts** 分区列出您在此工作空间中保留的内容。选择 **All** 可以查看所有工作空间的 artifact。可以搜索，也可以按类型和机器筛选。

如果工作空间使用多个 [Worker](/docs/machines/workers/)，每个 artifact 标题前的图标会标明它所属的 Worker。将指针悬停在图标上即可查看 Worker 名称。

点击 **Expand to Tab** 可以打开 **Artifacts Library**，其中的表格支持排序。在表格中选择多行，可以一次隐藏多个 artifact。

### 隐藏与删除 {#hide-and-delete}

关闭 artifact 的标签页后，该 artifact 仍会保留在列表中。**Hide** 会将其从列表中移除，点击提示消息中的 **Undo** 可以将其恢复。之后如需恢复，请在 Artifacts Library 中打开 **Show hidden**，然后点击 **Restore**。聊天中的链接仍然有效。

LeapMux 会删除旧的 artifact 以释放空间。它绝不会删除仍被消息或打开的标签页使用的 artifact，因此聊天中的 artifact 会与其所在的消息保留同样长的时间。其他 artifact 适用以下两条规则：

- **由智能体发布的 artifact：**\ LeapMux 可以在其最后一个版本发布 7 天后将其删除。
- **由您保存或由终端发布的 artifact：**\ 在您将其隐藏之前会一直保留。隐藏 7 天后，LeapMux 可以将其删除。

## Artifact 分组 {#artifact-groups}

**artifact 分组**用于存放相关的 artifact，例如一次测试运行的屏幕截图和报告。它在聊天中显示为一张卡片，在 **Artifacts Library** 中显示为一行，打开后以画廊形式呈现。其中的每个 artifact 都会保留各自的版本。请参阅 [Artifact 分组](/docs/workspace/artifact-groups/)。

## HTML artifact {#html-artifacts}

HTML artifact 以不运行脚本的页面形式打开。点击 **Run Preview** 可以运行其脚本，点击 **Stop Preview** 可以停止脚本。脚本在隔离环境中运行：它无法访问网络、您的文件或 LeapMux。

预览支持一部分 HTML、CSS 和 JavaScript。如果页面需要更多功能，例如 canvas、WebGL 或外部文件，则会显示一条消息，说明预览效果为何不同，或者为何无法运行脚本。

在这两种情况下，点击消息中的 **Open in Offline Browser Tab**。页面随后会在真实的浏览器中运行，并显示 **Offline preview** 徽标，表明该标签页没有网络连接。您还可以在其中[选取元素](/docs/workspace/browser/#ask-about-an-element)，并将其发送给智能体。

技能参考文档[发布 artifact](/skills/leapmux-artifacts/references/artifact-authoring.md) 列出了所有受支持的 HTML、CSS 和脚本功能。

## 通过命令发布 {#publish-from-a-command}

智能体会在其轮次中使用这些命令，您也可以在终端标签页中使用。这些命令在 Quake 终端中不起作用。

1. 发布文件。LeapMux 根据文件名判断类型。如果 Markdown 文件以 `# ` 标题行开头，则 artifact 的标题取自该行。

   ```sh
   leapmux artifact publish plan.md --json
   ```

   返回结果中包含 `artifactId`。智能体的 artifact 在聊天中显示为卡片，来自终端的 artifact 则出现在 **Artifacts** 分区中。

2. 更改文件后，添加一个版本。将 `<artifact>` 替换为 `artifactId`。

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. 确认结果。列表显示每个 artifact 的最后一个版本。

   ```sh
   leapmux artifact list --json
   ```

在脚本中，以下三条规则很有用：

- **标题：**\ HTML 页面、图片或二进制文件不提供标题。请使用 `--title` 指定标题，每个新版本也需要指定。如果不指定，则以文件名作为标题。
- **其他写入方：**\ 在存放 artifact 的 Worker 上，任何智能体或终端标签页都可以为该 artifact 添加版本，即使它是由其他标签页发布的。传入 `--fork` 可保持原 artifact 不变，此时命令会创建一个版本为 1 的新 artifact。
- **两方同时写入：**\ 使用 `--base-revision` 传入上次返回结果中的 `revisionId`。这样，如果在您的版本之后有其他人发布了版本，命令就会失败。

如需一次性发布整个文件夹，请参阅[通过命令发布文件夹](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command)。

如需从标准输入读取内容，请使用 `--input -`，并通过 `--kind` 指定类型。如需获取 artifact 的字节内容，请运行 `leapmux artifact get <artifact> --output <file>`。[artifact 命令参考](/docs/reference/commands/artifacts/)列出了每个标志。

### 从另一个 Worker 读取 {#read-from-another-worker}

`list`、`get` 和 `hide` 命令默认会在所有在线的 Worker 上查找 artifact 和分组，即使在智能体或终端标签页中运行也是如此。列表按更改时间从新到旧排列，每行都显示 Worker ID。将 `<artifact>` 替换为列表中的一个 artifact ID。

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

第二条命令将 `plan.md` 写入运行该命令的机器。标签页无法读取来自已归档工作空间的版本。Worker 可以[拒绝来自另一台机器的调用](/docs/self-hosting/managing-workers/#refuse-your-other-workers)。

使用 `--worker <worker>` 或 `--ssh <host>` 可以只在一个 Worker 上查找。如果多个 Worker 上的 artifact 或分组具有相同的 ID，请选择其中一个 Worker。如果某个 Worker 未响应，读取命令仍可能返回结果，并显示警告。在这种情况下，要隐藏或恢复某个 artifact 或分组，或更改分组的标题或摘要，请先选择存放该 artifact 或分组的 Worker。

## 限制 {#limits}

| 项目 | 限制 |
| --- | --- |
| 单个 artifact 的大小 | 10 MiB |
| CSV 或 TSV 表格 | 2,000 行、128 列和 20,000 个单元格 |
| PNG、JPEG、GIF 或 WebP 图片 | 每边 8,192 像素，总计 16,777,216 像素 |
| Artifact 分组 | 200 个 artifact 和 100 MiB，最多 64 个子分组和 8 层 |
| 单条发布分组的命令 | 50 MiB |
| 卡片或画廊中的缩略图 | 长边 480 像素。超过 512 KiB 的 SVG 会显示为图标。 |

## 相关页面 {#related}

- [Artifact 分组](/docs/workspace/artifact-groups/)：相关 artifact 的画廊。
- [解决 artifact 问题](/docs/troubleshooting/artifacts/)：发布、表格、链接或 HTML 预览失败。
- [文件与差异](/docs/workspace/files-and-diffs/)：打开和保存文件。
- [信任模型](/docs/security/trust-model/)：内容存储在何处，以及谁可以读取。
