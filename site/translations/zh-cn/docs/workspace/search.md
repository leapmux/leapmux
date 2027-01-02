---
title: "搜索"
description: "在所有机器上搜索聊天、代码、artifact、共享记忆、审查评论草稿和自动化，或在任意已打开的标签页中查找文本。"
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

LeapMux 会在每个 Worker 上为您索引聊天、artifact 和工作空间代码，并在每个 Worker 上直接搜索共享记忆、审查评论草稿和自动化。本页介绍如何打开全局搜索、将搜索面板停靠在 tile 旁、在单个标签页中查找文本、编写查询筛选条件，以及管理本地索引。

## 打开全局搜索 {#open-global-search}

在 macOS 上按 `⇧⌘F`，或在 Windows 和 Linux 上按 `Ctrl+Shift+F`，即可打开 **Global Search**。在 Windows 和 Linux 上，如果终端获得焦点，`Ctrl+Shift+F` 会改为用于终端内查找。

也可以通过另外两种方式打开 **Global Search**：

- 打开[命令面板](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)（`⇧⌘P` / `Ctrl+Shift+P`），输入任意文本，然后选择 **Search Everything for “…”**。
- 在手机或窄屏幕上，点按顶栏中的 **Search** 按钮。

**Global Search** 默认以 **This workspace** 为搜索范围。将范围切换按钮改为 **Everywhere**，即可跨所有工作空间和在线 Worker 进行搜索。

- 使用分类标签页（**All**、**Chats**、**Files**、**Artifacts**、**Memory**、**Reviews**、**Automations**）只查看某一类结果。**Chats** 包含已打开标签页早期发生故障转移时的尝试记录（标注为 **Earlier attempt**），**Reviews** 会匹配文件、差异、引用内容、artifact、聊天、终端和附件文件名中的评论草稿。
- 使用范围切换按钮旁的菜单按 Worker 筛选，或在 **Best match** 与 **Newest** 排序之间切换。
- 使用 `↑` 和 `↓` 浏览结果，并在预览窗格中查看详情。
- 按 `Enter` 打开选中的结果。按 `⌘Enter` / `Ctrl+Enter`，或点击 **Dock Search**，即可将结果移至 tile 旁的停靠面板中。

### 比较搜索结果 {#compare-searches}

在全局搜索或停靠面板中点击 **Open in Tab**，将查询及其筛选条件复制到 Search 标签页。换一个查询，重复此操作，然后将两个标签页放在不同的 tile 中。两个标签页会各自保留搜索结果和选中项。重新加载窗口会清除查询和搜索结果。

### 将搜索面板停靠在 tile 旁 {#dock-search-beside-your-tiles}

停靠后的 **Search** 面板仅保存在当前窗口中，不会更改其他设备上的布局。

- 拖动停靠面板旁的分隔线可调整其大小。
- 点击 **Previous** 和 **Next**（或按 `Shift+F4` 和 `F4`）可逐条浏览结果，同时在列表旁保持当前文件、聊天或 artifact 处于打开状态。
- 点击 **Close** 可隐藏停靠面板。

## 在单个标签页中查找 {#find-inside-one-tab}

在 macOS 上按 `⌘F`，或在 Windows 和 Linux 上按 `Ctrl+F`，即可在当前标签页中打开窗格内 **Find** 栏。在 Windows 和 Linux 上，如果终端获得焦点，`Ctrl+F` 会直接发送给终端；此时请按 `Ctrl+Shift+F` 在该终端中打开 **Find** 栏。

每种标签页都各自保留 Find 栏和匹配开关（**Case**、**Whole Word** 和 **Regex**）：

- **聊天：**\ 在 Worker 上搜索完整对话记录，包括尚未加载到滚动视图中的消息以及已折叠的工具输出。匹配位置会以刻度标记显示在滚动轨道上；点击 **Search Everywhere** 会将当前查询转交至 **Global Search**。
- **文件：**\ 在 Worker 上搜索完整文件并高亮显示可见匹配项。对于大于 1 MiB 的文件，跳转到较远的匹配项时只会加载该匹配项附近带行号的片段，而不会下载整个文件。
- **Artifact：**\ 搜索渲染后的预览以及文本或代码源码视图，包括二进制 artifact 中保存的有效 UTF-8 文本。从 **Global Search** 打开历史版本时，会保持固定在该确切版本，而不会跳转到最新版本。
- **终端：**\ 搜索当前终端的回滚缓冲区和可见内容，同时不会使 Find 输入框失去焦点。

## 查询语法 {#query-syntax}

直接输入普通词会跨所有已索引的类别进行匹配。添加运算符可缩小查询范围：

| 运算符 | 示例 | 匹配内容 |
| --- | --- | --- |
| `"..."` | `"connection refused"` | 精确短语 |
| `-term` | `oauth -mock` | 排除包含 `term` 的文档 |
| `type:` | `type:chat`、`type:code`、`type:artifact` | 单个类别（`chat`、`code`、`artifact`、`memory`、`review`、`automation`） |
| `in:` / `part:` | `in:tool_output`、`part:prompt` | 聊天对话记录中的特定部分（`prompt`、`reply`、`thinking`、`plan`、`tool_call`、`tool_output`、`error`、`notification`） |
| `is:closed` | `retryDelay is:closed` | 包含在 7 天保留期内仍留存的已关闭智能体对话记录 |
| `is:archived` | `migration is:archived` | 包含已归档的工作空间和标签页 |
| `versions:all` | `design versions:all` | 搜索 artifact 的所有历史版本，而不仅限于最新版本 |
| `path:` | `path:backend/internal/` | 匹配该路径或 glob 模式的文件 |
| `lang:` | `lang:go` | 使用该编程语言编写的文件 |

若要将结果限定到某个 Worker，请使用范围切换按钮旁的 **All Workers** 菜单。包含普通冒号的词（例如 `http://localhost:4327` 或 `std::vector`）仍按字面搜索词处理。

### 多语言与代码搜索 {#multilingual-and-code-search}

LeapMux 支持对 9 种语言进行分词和词干提取：英语、德语、西班牙语、法语、葡萄牙语、韩语、日语、简体中文和繁体中文。它还会拆分 camelCase 和 snake_case 标识符，因此搜索 `retry` 可以匹配 `retryDelay` 和 `retry_delay`，像 `연결 retryDelay` 这样的混合查询也无需额外语法即可使用。

## 管理索引与隐私 {#manage-indexes-and-privacy}

每个 Worker 都会在自己的数据目录中构建并存储本地搜索索引（`search.db` 和 `search-code.db`）。Hub 绝不会看到您的搜索查询、结果或索引内容。有关存储和擦除保障，请参阅[信任模型](/docs/security/trust-model/)。

打开 **Preferences → Search** 可以查看索引状态、调整每个 Worker 的磁盘配额、暂停或恢复后台索引、忘记已索引的文件夹、重建索引，或清除某个 Worker 上的所有本地搜索数据。

也可以在命令行中使用 `leapmux search` 执行相同的搜索和索引控制操作。请参阅[搜索命令](/docs/reference/commands/search/)。
