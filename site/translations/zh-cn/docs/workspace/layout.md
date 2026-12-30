---
title: "Tile 与浮动窗口"
description: "将智能体、其更改的差异和终端并排显示：拆分 tile、创建网格、让标签页浮动在其他标签页上方，并隐藏侧边栏。"
type: docs
weight: 5
source_blob: b3ec1d1c847e1f8af8ef275596b2049a1ac17476
---

tile 是窗口中的一个区域，有自己的标签栏，一次显示一个标签页。本页介绍如何将窗口划分为多个 tile，以及如何让标签页浮动在它们上方，以便同时查看多个标签页。

LeapMux 会保留每个工作空间的布局，并在[您的所有设备](/docs/workspace/workspaces/#use-a-workspace-on-several-devices)上显示相同的布局。手机除外，手机一次显示一个 tile。

{{< screenshot src="tabs-tiling-layout" alt="包含三个 tile 的工作空间：左侧是编程智能体，右上方是文件差异，右下方是终端" caption="智能体、其更改的差异和终端分别位于三个 tile 中。" >}}

## 并排显示两个标签页 {#put-two-tabs-side-by-side}

1. 点击标签栏右端的 **Split Vertically**。右侧会打开一个新的 tile，其中显示“No tabs in this tile.”。
2. 右键点击标签页并选择 **Move to Tile**，然后选择空 tile。如需在其中打开新标签页，请点击该 tile。它随即显示启动器，即用于打开标签页的表单。

拆分的名称描述的是分隔线的方向：

| 按钮 | 结果 | 快捷键 |
| --- | --- | --- |
| **Split Vertically** | 两个 tile 左右并排 | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | 两个 tile 上下排列 | `⌘\` / `Ctrl+\` |

原 tile 的标签页会留在左侧或上方的 tile 中。拆分后的 tile 可以继续拆分，最多三层。达到三层后，tile 上不再显示拆分按钮。浮动窗口没有这种限制。

{{< video-clip src="tiling-floating-layout" alt="动画演示：先左右拆分 tile，再上下拆分，为两个文件标签页选择 Move to Tile，将智能体标签页弹出为浮动窗口，将该窗口移到右下角并设为半透明，使用 Move to Tile 将标签页重新停靠，然后在 Quake 终端中运行测试" caption="拆分 tile，将标签页移入其中，并让智能体浮动在它们上方。" >}}

宽度小于 172 像素的 tile 只有一个 **`…`** 按钮，用于代替其他按钮。它的菜单可以打开新标签页、拆分或关闭 tile，并包含 **Make a 2×2 Grid**。菜单中没有弹出标签页的命令。如需弹出标签页，请按 `⇧⌘O` / `Ctrl+Shift+O`。

## 调整 tile 的大小 {#change-the-size-of-a-tile}

拖动两个 tile 之间的分隔线。每个 tile 至少保留它与相邻 tile 共用空间的 5%。

## 创建网格 {#make-a-grid}

网格可以一次性将 tile 划分为行和列。

1. 点击标签栏右端的 **Make Grid**。
2. 点击对应所需大小的单元格，例如 2 × 2。如需更大的网格，请输入行数和列数（各不超过 20），然后点击 **Create**。

{{< screenshot src="tile-grid-popover" alt="6 × 9 单元格的网格选择器，其中选中了 3 × 4 个单元格，还有用于输入行数和列数的两个输入框，以及 Create 按钮" caption="使用鼠标选择大小，或者输入行数和列数。" >}}

原 tile 的标签页会移到左上角的单元格中。其他单元格为空。

## 关闭 tile {#close-a-tile}

1. 点击标签栏右端的 **Close Tile**。网格只有一个 **Close Grid** 按钮，位于其右上角的单元格中。点击该按钮会关闭整个网格。
2. 如果 tile 中有标签页，会打开 **Close Tabs** 对话框。选择如何处理这些标签页：
   - **Move Tabs** 会保留标签页。它们会移到旁边的 tile，或者移到取代网格的单个 tile。
   - **Close N Tabs** 会关闭标签页。这会停止其中的智能体和 shell。

无法关闭工作空间的最后一个 tile。

## 让标签页浮动在 tile 上方 {#float-a-tab-above-the-tiles}

浮动窗口在 LeapMux 窗口内显示标签页，位于各个 tile 的上方。

{{< screenshot src="floating-window" alt="包含三个 tile 的工作空间，右下角上方有一个透明的浮动终端窗口" caption="浮动在 tile 上方的终端。可以看到它后面的文字。" >}}

1. 选择标签页。
2. 点击标签栏右端的 **Pop Out to Floating Window**，或按 `⇧⌘O` / `Ctrl+Shift+O`。

如需将标签页放回原处，请点击 **Pop In to Main Window**，或者在焦点位于浮动窗口时再次按相同的按键。

| 目的 | 操作 |
| --- | --- |
| 移动窗口 | 拖动其标题栏。窗口会吸附到附近的边缘。 |
| 调整大小 | 拖动边缘或边角 |
| 设为透明 | 在其标题栏上滚动鼠标滚轮，不透明度最低可降至 20% |
| 在其中显示多个标签页 | 在各个标签页的菜单中选择 **Move to Tile** 并选择该窗口，或拆分该窗口 |
| 关闭窗口 | 点击其标题栏中的 **×**。如果其中有标签页，您可以选择 **Move Tabs** 或 **Close N Tabs**。 |

将最后一个标签页移出仅含单个 tile 的窗口后，如果该窗口保持为空且没有草稿，LeapMux 会将其关闭。如果在移动期间有其他标签页加入，该窗口会保持打开。

## 在小 tile 中使用启动器 {#use-the-launcher-in-a-small-tile}

点击空的 tile 时，其中会显示启动器。较小的 tile 没有足够的空间显示表单，因此只显示 **Agent**、**Terminal** 和 **Browser** 按钮。非常小的 tile，或者已经开始填写表单的 tile，只显示一个按钮：**New Tab** 或 **Resume Draft**。点击按钮后，LeapMux 会在所有 tile 上方打开表单。按 `Esc` 或点击 **Exit Full View** 可以返回该 tile。

如需在任意 tile 中使用大表单，请按 `⇧⌘F` / `Ctrl+Shift+F`。

## 显示或隐藏侧边栏 {#show-or-hide-the-sidebars}

左侧边栏包含您的工作空间和 Worker。右侧边栏包含当前标签页的文件、artifact 和后台任务。

- **隐藏或显示：**\ 按 `⇧⌘[` / `Ctrl+Shift+[` 切换左侧边栏，按 `⇧⌘]` / `Ctrl+Shift+]` 切换右侧边栏。标题栏中的两个侧边栏按钮具有相同的作用。
- **调整宽度：**\ 拖动侧边栏的边框。

当侧边栏所需的宽度超过窗口的一半时，LeapMux 也会将其隐藏。窗口足够宽时，侧边栏会重新出现。

## 手机上的布局 {#layout-on-a-phone}

宽度小于 768 像素的窗口一次显示一个 tile，没有拆分、网格和浮动窗口。工作空间的布局不会改变，因此在较大的窗口中仍会显示所有 tile。

向右滑动可以打开左侧边栏，向左滑动可以打开右侧边栏。请参阅[使用手机或其他电脑](/docs/machines/phone-and-other-devices/)。

{{< video-clip src="phone-agent" alt="动画演示手机浏览器中的 LeapMux：智能体询问使用哪种抖动策略，用户点按两次作答，智能体随后编辑代码、构建模块，并在回答的末尾附上退避过程的示意图" caption="在手机上点按两次即可回答智能体。" >}}

## 相关页面 {#related}

- [标签页](/docs/workspace/tabs/)：移动、关闭和重新打开标签页。
- [终端](/docs/workspace/terminals/#quake-terminal)：一键在 tile 上方显示 shell。
- [布局命令](/docs/reference/commands/layout-and-windows/)：通过脚本拆分 tile 和移动窗口。
