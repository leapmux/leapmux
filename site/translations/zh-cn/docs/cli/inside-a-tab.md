---
title: "标签页内的命令"
description: "了解 LeapMux 的标签页为智能体或脚本提供的内容：leapmux 命令、登录信息，以及存放临时文件的文件夹，并了解标签页无法执行的操作。"
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

在 LeapMux 标签页中运行的智能体或脚本无需任何设置，即可使用 `leapmux` 命令。本页说明标签页为命令提供了什么、会拒绝哪些操作，以及脚本如何向您报告工作情况。

## 标签页为命令提供的内容 {#what-a-tab-gives-to-a-command}

- **命令：**\ `leapmux` 和 `lmx` 位于 `PATH` 中，其版本与该机器匹配。只有 LeapMux Desktop 的 `.AppImage` 不包含它们。
- **登录信息：**\ Worker 持有您账户的一个凭据，供其所有标签页使用。该凭据可以访问您的所有工作空间和机器，而不仅限于当前标签页。Worker 上的最后一个智能体或终端关闭时，该凭据随之失效。
- **默认值：**\ `self` 指标签页本身。新的智能体或终端会在它旁边打开，并使用同一台机器和同一个文件夹。
- **存放临时文件的文件夹：**\ [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) 保存其路径。

如需查看命令以哪个标签页的身份执行操作，请运行：

```sh
leapmux whoami
```

LeapMux 通过环境变量传递这些信息，例如 `LEAPMUX_CONTROL_TAB_ID`。[CLI 参考](/docs/reference/cli-reference/#variables-in-a-tab)列出了这些变量。请勿自行设置它们。

[Quake 终端](/docs/workspace/terminals/#quake-terminal)属于文件夹，而不属于标签页。在 Quake 终端中，`self` 指该终端或该机器。针对标签页或智能体的命令需要指定目标。

## 标签页无法执行的操作 {#what-a-tab-cannot-do}

与您自己的登录信息相比，标签页的凭据允许的操作更少：

- **管理：**\ `leapmux admin` 无法在标签页中运行。
- **工作空间：**\ 标签页无法创建、重命名、归档或删除普通工作空间。创建、编辑或删除[自动化](/docs/automations/)会通过 Worker 创建、重命名或删除该自动化自己的工作空间。
- **您的账户：**\ `leapmux settings`、`leapmux auth`、`leapmux worker rename`、`leapmux worker deregister`、`leapmux worker key` 和 `leapmux worker email-instructions` 不使用标签页的凭据。在以 Solo 模式运行 LeapMux 的电脑上，可以使用这些命令。在其他机器上，需要先在该机器上运行 `leapmux auth login`。此后，该机器上的智能体也可以使用该登录信息。
- **另一个 Hub：**\ `leapmux browser` 以及每个发布 artifact 的命令都会拒绝 `--hub`，因为它们代表该标签页执行操作。这些命令包括 `leapmux artifact publish`、`leapmux artifact revise`、`leapmux artifact group publish`、指定了文件或清单的 `leapmux artifact group revise` 和 `leapmux artifact group create`。其他带 `--hub` 的命令使用您自己的登录信息。
- **SSH 机器：**\ 只能使用 `leapmux ssh list` 和 `leapmux ssh get`。带 `--ssh` 的命令可以使用已经连接的机器。
- **自己的权限：**\ 智能体无法回答自己提出的问题，也无法处理自己的审批请求。它可以更改自己的模型和推理强度，但无法更改自己的权限。除 `/clear` 和 `/compact` 外，它无法向自己发送斜杠命令。它打开的终端或智能体，以及它创建或更改的自动化，也都无法代它执行这些受限的操作。但是，智能体可以对其他智能体执行所有这些操作，只有打开它的那个智能体除外。
- **共享记忆的规则：**\ 智能体可以读取[共享记忆](/docs/workspace/shared-memory/)，并更改条目、角色、指令、记忆设置和启动默认值。高影响条目更改，以及对角色、指令、记忆设置或启动默认值的每项更改都会立即生效，并在[需要您处理的标签页](/docs/workspace/attention/)中显示审查卡片，即使在共享记忆已关闭时也是如此。智能体无法关闭或延后审查卡片，无法回答有关远程仓库变更或文件匹配的问题，也无法关联仓库或导入笔记。
- **标签页自身：**\ 只有使用 `--allow-self` 时，标签页才能关闭或重启自己。

[信任模型](/docs/security/trust-model/)说明了该凭据可以访问的内容。

## 将临时文件保存在 LEAPMUX_DIR 中 {#keep-scratch-files-in-leapmux_dir}

在每个智能体和终端中，变量 `LEAPMUX_DIR` 保存仓库顶层 `.leapmux` 文件夹的路径。在仓库之外，该文件夹位于工作文件夹中。每个 worktree 都有各自的文件夹。

将文件写入其中的 `tmp` 文件夹，然后将路径传给命令：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **在 `${LEAPMUX_DIR:?}` 中保留 `:?`：**\ 这样，变量为空时命令就会停止。如果没有这项检查，`"$LEAPMUX_DIR/tmp"` 会变成 `/tmp`，而该机器上的所有程序都共用这个文件夹。
- **向其他智能体提供完整路径，而不是变量：**\ 另一个 worktree 中的智能体有不同的 `LEAPMUX_DIR`。`--file` 的参数不受影响，因为文件由您自己的 shell 读取。
- **在 LeapMux 之外：**\ 在仓库的文件夹中自行设置该变量：

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux 自身使用以下文件夹：

| 文件夹 | 内容 | Git 是否忽略 |
| --- | --- | --- |
| `plans` | 智能体的每份计划的副本 | 是 |
| `uploads` | LeapMux 为智能体保存的附件 | 是 |
| `ledgers` | 智能体在长时间任务中记录的笔记 | 是 |
| `tmp` | 临时文件 | 是 |
| `conf` | 提交到 Git 的团队设置，例如用于[仓库角色](/docs/workspace/shared-memory/#share-roles-in-a-repository)的 `roles.yaml` | 否 |

LeapMux 将前四个文件夹添加到 `.git/info/exclude`，这份忽略文件列表只存在于您的仓库副本中。您的 `.gitignore` 不会改变。

## 打开子标签页 {#open-child-tabs}

子标签页在侧边栏中显示在其父标签页下方，并随父标签页一同关闭。智能体在启动辅助智能体时会使用子标签页，方便您了解哪些标签页属于同一组：

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- 如果不使用 `--child`，新标签页就没有父标签页。由智能体打开的标签页也是如此。
- `--parent <tab>` 选择另一个父标签页。它在 LeapMux 之外的 shell 中也可以使用。只有智能体或终端才能作为父标签页。
- 使用 `--child` 或 `--parent` 打开的标签页会以 `--attention delegated` 启动，在父标签页监管期间，该标签页的提醒不会出现在用户的通知中。传入 `--attention normal` 可以直接通知用户，传入 `--attention muted` 则会屏蔽该标签页的所有通知。
- `leapmux tab set-parent <tab> <parent>` 将已打开的标签页移到另一个标签页之下，`leapmux tab set-parent <tab> --top-level` 则将其移出，并将已委派的标签页切换回 `normal`。两个标签页必须位于同一个工作空间中。
- `leapmux tab set-attention <tab> <normal|delegated|muted>` 更改已打开标签页的通知模式。

子标签页可以使用不同的文件夹、不同的 worktree 或不同的机器。

## 向用户报告进展 {#tell-the-user-what-happens}

为每个脚本指定不同的 `--key` 值。标签页会显示最近设置的状态条目。再次使用同一个键设置状态时，会替换整个条目。清除该键对应的条目后，如果还有其他条目，标签页会显示其中最近设置的一条。

在以下示例中，脚本先报告进度，再显示测试失败的状态，最后清除自己的条目。

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

可用的色调为 `neutral`、`success`、`warning` 和 `error`。省略 `--progress` 会移除条目中的百分比。条目会一直保留，直到您替换或清除该条目、标签页关闭或该标签页所属的 Worker 停止运行。

如需[在自己的技能中显示里程碑](/docs/cli/agent-skills/#show-milestones-in-your-own-skills)，请使用 `leapmux guide tab-status` 向智能体提供内置指南。

向每个打开的 LeapMux 窗口发送通知。如果您开启了 **Desktop notifications**，窗口隐藏时还会收到桌面通知：

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

如果 LeapMux 能识别发送通知的智能体标签页或终端标签页，点击通知上的按钮即可打开该标签页。要打开其他标签页或工作空间，请使用 `--tab <tab>` 或 `--workspace <workspace>`。

使用 `leapmux tab reveal <tab>`，可以在每个打开的窗口中将标签页切换到前台。

如需向用户提供报告或文件，请发布 [artifact](/docs/workspace/artifacts/)。

## 如果出现问题 {#if-something-goes-wrong}

- **Shell 找不到 `leapmux`：**\ 该机器运行的是 `.AppImage`，或者您的 shell 配置文件替换了 `PATH`。如果是后者，请运行 `"$LEAPMUX_CONTROL_CLI"`，它保存了该命令的完整路径。
- **先运行的是另一个 `leapmux`：**\ 这不是问题。如果您的 shell 配置文件将另一个版本放在 `PATH` 的最前面，该程序会将命令转交给标签页对应的版本。如需阻止这一行为，请设置 `LEAPMUX_NO_CONTROL_HANDOFF=1`。
- **“no Hub selected”：**\ 该命令需要[您自己的登录信息](#what-a-tab-cannot-do)。
- **“not allowed for delegation tokens”：**\ 标签页的凭据不允许执行该命令。请在 LeapMux 之外的 shell 中运行，或在应用中操作。

## 相关页面 {#related}

- [等待智能体、终端和事件](/docs/cli/waits-and-events/)：让脚本或智能体等待其他智能体。
- [让智能体使用浏览器](/docs/cli/agent-browser/)：从标签页中打开并检查页面。
- [打开标签页](/docs/workspace/open-a-tab/#open-a-child-tab)：应用中的父标签页与子标签页。
