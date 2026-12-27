---
title: "解决 artifact 问题"
description: "智能体无法发布 artifact、表格显示错误、版本链接无法打开，或 HTML 预览无法运行时的处理方法。"
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

每个标题都是您可能看到的一个问题。有关正常使用方法，请参阅 [Artifact](/docs/workspace/artifacts/) 和 [Artifact 分组](/docs/workspace/artifact-groups/)。

## 智能体或终端无法发布 artifact {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish` 或 `leapmux artifact revise` 失败。

**原因：**\ 存在以下情况之一：

- 命令在 LeapMux 标签页之外运行，或者在 Quake 终端中运行。
- 智能体在其轮次结束后才运行该命令。
- 智能体的沙盒不允许该命令访问 LeapMux。
- 文件为空，或者大于 10 MiB。
- LeapMux 无法根据文件名判断类型。

**解决方法：**

1. 在命令失败的标签页中，输出用于将命令连接到 LeapMux 的变量：

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   如果输出空行，则说明该命令不在 LeapMux 标签页中运行。请在智能体标签页或终端标签页中运行该命令。

2. 如果智能体的轮次已结束，请发送一条消息，要求智能体发布该文件。
3. 如果智能体没有使用该套接字的权限，请在其审批请求中允许该命令。也可以更改智能体的沙盒设置。
4. 如果消息要求提供 `--kind`，请添加类型，例如 `--kind markdown`。`leapmux artifact publish --help` 会列出所有类型。

## Artifact 分组过大，无法发布 {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish` 或 `leapmux artifact group revise` 失败，并在消息中提示超出限制。

**原因：**\ 存在以下情况之一：

- 该分组包含超过 200 个 artifact、超过 64 个子分组，或文件夹层级超过 8 层。
- 单条命令发布的数据超过 50 MiB，或整个分组的数据超过 100 MiB。
- 某个文件为空，或大于 10 MiB。

**解决方法：**

1. 排除不需要的文件，例如使用 `--exclude "*.log"`。
2. 如果触及单条命令的限制，先发布一部分文件，再使用 `leapmux artifact group revise <group> <folder>` 添加其余文件。
3. 如果分组仍然过大，改为发布多个分组。

## 新版本因来源不可用而被拒绝 {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise` 失败，并显示 **artifact source or revision is unavailable**。

**原因：**\ 发布该版本的标签页所属的工作空间已归档。无论是否传入 `--fork`，其他标签页中的命令都无法使用该版本。也可能是 LeapMux 已删除该 artifact。

**解决方法：**\ 取消归档该工作空间，然后重新运行该命令。或者，使用 `leapmux artifact publish` 将该文件发布为新的 artifact。

## 表格显示错误信息，而不是数据行 {#a-table-shows-an-error-instead-of-rows}

CSV 或 TSV artifact 显示错误，并附有记录编号和字段编号。

**原因：**\ 该表格违反了以下规则之一：

- 第一行是标题行。
- 每一行的字段数与标题行相同。
- 包含分隔符、引号或换行符的字段必须用引号括起来。
- 表格最多包含 2,000 行、128 列和 20,000 个单元格。

**解决方法：**\ 更正消息中指出的行，然后重新发布该文件。如需查看原始文件，请点击 **Download Original**。

## 版本链接无法打开 {#a-revision-link-does-not-open}

LeapMux 显示 **Cannot open the artifact link**。

**原因：**\ 存在以下情况之一：

- 您当前登录的账户不是创建该链接的账户。
- 保存该 artifact 的机器处于离线状态。
- LeapMux 已删除该 artifact。

**解决方法：**

1. 使用创建该链接的账户登录。该链接对其他账户无效。
2. 查看左侧边栏的 **Workers** 分区，其中列出了您的机器。如果该机器离线，请在该机器上启动 LeapMux。
3. 点击 **Retry**。

如果链接仍然无法打开，请在 **Artifacts** 分区中搜索其标题。LeapMux 可能会删除未被使用的 artifact，请参阅[隐藏与删除](/docs/workspace/artifacts/#hide-and-delete)。

## Message 按钮找不到消息 {#the-message-button-does-not-find-the-message}

在 artifact 标签页中点击 **Message** 后，标签页显示 **The source message is unavailable. The saved version is still here.** 或者，该按钮不存在。

**原因：**\ 发布该 artifact 的消息已不存在。如果 artifact 是您从文件保存的，或者是由终端发布的，则它从一开始就没有对应的消息。

**解决方法：**\ 没有任何内容丢失。您仍然可以阅读、引用和下载该 artifact。

## HTML 预览始终为静态，或者无法运行 {#an-html-preview-stays-static-or-does-not-run}

没有 **Run Preview** 按钮，或者预览停止并显示一条消息。

**原因：**\ 该页面没有脚本，或者使用了隔离预览不支持的内容，例如画布（canvas）、外部文件或非常大的文档。

**解决方法：**\ 阅读预览上方的消息。然后点击 **Open in Offline Browser Tab**，在没有网络连接的真实浏览器中查看该页面。如需更正该页面，请打开其 **Source**。

## PDF 无法显示 {#a-pdf-does-not-show}

**原因：**\ 该 PDF 设有密码。LeapMux 无法显示此类文件。

**解决方法：**\ 点击 **Download Original**，然后在您的设备上打开该文件。

## 下载时提示 Git 文件已更改 {#a-download-says-that-the-git-file-changed}

下载 HTML 文件的 **HEAD** 版本或暂存副本时，LeapMux 显示 **The selected Git file changed. Refresh it and try again.**

**原因：**\ 在该文件处于打开状态期间，有人提交或暂存了新版本。

**解决方法：**\ 点击 **Working**，再次点击 **HEAD**，然后开始下载。对于暂存副本，请再次运行 `leapmux file open <path> --view-mode staged`。
