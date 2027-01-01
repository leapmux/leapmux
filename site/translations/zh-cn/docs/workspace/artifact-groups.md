---
title: "Artifact 分组"
description: "将智能体生成的相关屏幕截图、报告和表格保存在同一个分组中。可以在画廊中逐项浏览、将其下载为 ZIP 文件，以及发布文件夹。"
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

**artifact 分组**是由相关 [artifact](/docs/workspace/artifacts/) 组成的文件夹，例如一次测试运行的屏幕截图和报告。它可以包含子分组，其中的每个 artifact 都会保留各自的版本。

## 从智能体获取分组 {#get-a-group-from-an-agent}

1. 让智能体提供多个相关成果，例如：

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. 聊天中会出现一张代表整个分组的卡片，并显示前几张图片的缩略图。点击缩略图，即可在聊天界面上预览图片。要预览其他文件，请点击 **View Contents**，然后点击文件名。要查看画廊，请点击卡片上的 **Open in Tab**。

在预览中，点击 **Previous Item** 或 **Next Item** 即可逐项浏览整个分组，包括子分组中的内容。也可以按 `[` 或 `]` 切换。按 `Esc` 返回聊天。

当智能体更改文件并重新发布该文件夹时，该文件会生成新版本，而分组保持不变。已打开的标签页无需重新加载即可显示更改。

## 浏览分组 {#look-through-a-group}

分组标签页打开时会显示画廊。左侧列表显示其中的子分组和 artifact。当 tile 较窄时，列表会移到画廊上方。在手机上，顶部菜单会替代该列表。

- **选择显示内容：**\ **This Folder** 显示单个文件夹中的子分组和 artifact。**All Items** 将所有子分组中的 artifact 一起显示。标题下方的按钮只显示某一种类型，例如图片。**List** 按行显示，而不显示缩略图。
- **打开 artifact：**\ 点击其卡片。标签页随后会显示该 artifact 及其各个版本，与[独立的标签页](/docs/workspace/artifacts/#read-and-compare)一样。**Open in Tab** 会打开这样的独立标签页。
- **切换到下一项：**\ 点击 **Previous Item** 或 **Next Item**，或按 `[` 或 `]`。切换范围是画廊中显示的 artifact，因此先筛选图片，即可只查看图片。按 `Esc` 可返回画廊。
- **打开子分组：**\ 在画廊或列表中点击该子分组。**Open Group in Tab** 会在独立的标签页中打开该子分组。

artifact 或子分组上方的路径以 **Gallery** 开头。点击该按钮即可返回分组的顶层。如果路径中的空间不足以显示文件夹名称，请打开 **Parent Folders**（⋯）并选择文件夹。

## 保留、链接与隐藏分组 {#keep-link-and-hide-a-group}

- **保留副本：**\ 在画廊中点击 **Download Archive**。该 ZIP 文件包含每个 artifact 的最新版本，并按分组的文件夹结构存放。
- **链接到分组：**\ 点击 **Copy Group Link**。该链接只能通过您自己的账户打开。
- **再次查找：**\ **Artifacts** 分区和 **Artifacts Library** 都会将分组显示为一行。在 Artifacts Library 中，点击该行中的箭头即可查看其中的内容。搜索也能找到分组内的文件。
- **隐藏分组：**\ 在 Artifacts Library 中选中该行，然后点击 **Hide**。这会隐藏该分组中的所有内容。聊天中的链接仍然有效。

## 通过命令发布文件夹 {#publish-a-folder-from-a-command}

智能体会在其轮次中使用这些命令，您也可以在终端标签页中使用。

1. 发布文件夹。将 `<folder>` 替换为文件夹路径。其中的每个文件夹都会成为一个子分组。

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   返回结果中包含 `groupId`。

2. 更改部分文件后，再次发布同一个文件夹。将 `<group>` 替换为 `groupId`。

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   每个已更改的文件都会生成新版本。新文件会成为该分组中的新 artifact。

3. 确认结果：

   ```sh
   leapmux artifact group get <group> --json
   ```

在脚本中，以下选项很有用：

- **排除文件：**\ 传入 `--exclude "*.log"`。LeapMux 始终会排除 `.git`。
- **将逐个发布的 artifact 归入分组：**\ 为每个 artifact 传入 `--artifact <artifact>`，可以同时指定文件夹，也可以不指定。每个 artifact 都会连同其所有版本一起移入分组。artifact 会保留其文件名；如果没有文件名，则使用其标题。如果分组中已有该名称，LeapMux 会添加编号，例如 `screenshot-2.png`。
- **已移除的文件：**\ 当某个文件不再位于文件夹中时，其对应的 artifact 仍会保留在分组中。传入 `--prune` 可以将其从分组中移除。
- **单个文件：**\ `leapmux artifact publish <file> --group <group>` 可以向该分组添加一个 artifact。
- **不在聊天中显示卡片：**\ 传入 `--no-card`。
- **ZIP 文件：**\ `leapmux artifact group get <group> --output <file>` 可以下载该分组。

可以[读取另一个 Worker 上的分组](/docs/workspace/artifacts/#read-from-another-worker)，并使用 `leapmux artifact group revise <group> --worker <worker> --title "Final results"` 更改分组的标题或摘要。要发布文件，请在存放该分组的 Worker 上的标签页中运行发布命令。

[artifact 命令参考](/docs/reference/commands/artifacts/)列出了每个标志，以及可为每个文件单独指定标题的清单（manifest）格式。

## 相关页面 {#related}

- [Artifact](/docs/workspace/artifacts/#limits)：版本、引用、导出以及所有限制。
- [解决 artifact 问题](/docs/troubleshooting/artifacts/)：分组过大，以及 LeapMux 拒绝某个版本的情况。
