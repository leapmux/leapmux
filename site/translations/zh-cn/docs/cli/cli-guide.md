---
title: "使用命令行"
description: "获取 leapmux 命令并登录，从 shell 控制智能体、终端和文件。了解如何选择目标、查看输出，以及命令会拒绝哪些操作。"
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

`leapmux` 命令可以在 shell 中完成您在应用中进行的操作：启动智能体、发送消息、打开终端，并显示它们各自正在做什么。`lmx` 是它的简称。

## 获取命令 {#get-the-command}

| 使用位置 | 需要执行的操作 |
| --- | --- |
| LeapMux 的标签页中 | 无需操作。命令已经可用，并且已登录。 |
| 您自己的终端中，使用 macOS 版 LeapMux Desktop | 打开 **Preferences → Developer Tools**，然后开启 **Terminal**。请参阅[设置开发者工具](/docs/cli/developer-tools/)。 |
| 您自己的终端中，使用 Windows 版或通过 `.deb` 软件包安装的 LeapMux Desktop | 无需操作。安装程序已添加该命令。 |
| 其他任何电脑上 | [安装 `leapmux` 命令](/docs/getting-started/installation/)。 |

如需确认 shell 能否找到该命令，请运行 `leapmux --version`。

LeapMux Desktop 的 `.AppImage` 不包含该命令，因此它的标签页中也没有该命令。解决方法请参阅[安装 LeapMux](/docs/getting-started/installation/)。

## 登录 {#sign-in}

在 LeapMux 的标签页中使用命令时，或者 LeapMux 在同一台电脑上运行时（即 Solo 模式下的 LeapMux Desktop，或 `leapmux up`），无需登录。

对于另一台机器上的 Hub，只需登录一次。将以下地址替换为您的 Hub 的地址：

```sh
leapmux auth login --hub https://hub.example.com
```

浏览器会打开，并要求您批准该命令。在没有浏览器的机器上，请添加 `--device-code`。命令随后会输出一个地址和一个代码，可以在另一台设备上打开该地址并使用该代码。

- **有效期：**\ 使用时，登录会自动续期。连续 {{< duration refresh-token >}}未使用时，登录会失效；无论是否使用，{{< duration absolute-cap >}}后都会失效。
- **允许的操作：**\ 您能执行的所有操作，但管理 Hub 和设置开发者工具除外。如需缩小允许的范围，请列出所需的权限，例如 `--scope "file:read git:read"`。所有权限的说明请参阅[应用授权](/docs/self-hosting/app-authorization/)。
- **每个 Hub 只有一份登录信息：**\ 重新登录同一个 Hub 会使原有的登录信息失效。如需同时保留两份登录信息，请在每条使用第二份登录信息的命令中，都将变量 `LEAPMUX_CONTROL_CONFIG_DIR` 设置为同一个新文件夹。
- **多个 Hub：**\ `leapmux auth list` 显示您的登录信息，`leapmux auth use <url>` 选择默认的 Hub，`leapmux auth logout` 退出登录。

对于无人值守的任务，请使用令牌。具体方法请参阅[通过 CI 运行智能体](/docs/guides/run-in-ci/)。

## 运行第一批命令 {#run-your-first-commands}

以下命令启动一个智能体，向它布置任务，然后将其关闭。可以在 LeapMux 的标签页中运行，也可以在运行 LeapMux 的电脑上通过您自己的终端运行。请从某个项目的文件夹开始：

1. 查看您的工作空间及其标签页：

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   标签页前面的八个字符是其 ID 的开头部分。

2. 启动一个带标题的智能体：

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   该智能体会在应用中以标签页的形式打开。在您自己的终端中，如果有[多个工作空间](#where-a-new-tab-opens)，请添加 `--workspace <title>`。

3. 向它发送消息，并等待回复：

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   命令会输出智能体的最后一条回复。如果智能体需要先获得您的批准，命令会以退出码 6 停止。请在应用中回应智能体，或使用 [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve)。

4. 关闭该智能体。`--worktree keep` 会使文件和分支保持原样：

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` 通过示例说明每条命令，[命令参考](/docs/reference/commands/)中也有相同的内容。

## 选择目标 {#choose-a-target}

`<agent>`、`<terminal>`、`<workspace>` 或 `<worker>` 等参数可以采用以下任一形式：

| 形式 | 示例 | 选择的对象 |
| --- | --- | --- |
| ID 或 ID 的开头部分 | `87a1` | 具有该 ID 的对象。至少使用 4 个字符。 |
| 标题或名称 | `tests` | 具有该标题或名称的标签页、工作空间或 Worker。不区分大小写。 |
| `id:`、`title:` 或 `name:` | `name:build-box` | 仅限 ID，标签页或工作空间的确切标题，或者 Worker 的确切名称。请在脚本中使用这种形式。 |
| `ssh:<host>` | `ssh:gpu-box` | [通过 SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) 使用的机器 |
| `self` | `self` | 在标签页中：标签页本身，或其所在的 tile、工作空间或 Worker |
| `parent`、`children` | `children` | 在智能体的标签页中：启动它的智能体，或由它启动的智能体 |

如果标题与多个标签页匹配，命令不会进行任何更改，而是列出这些标签页。请使用 ID，或添加 `--workspace <workspace>`。

### 新标签页的打开位置 {#where-a-new-tab-opens}

在标签页中运行命令时，新的智能体或终端会在该标签页旁边打开，并使用同一台机器和同一个文件夹。在您自己的终端中，需要告诉命令在哪里打开：

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- 只有一个 Worker 在线时，可以省略 `--worker`；只有一个工作空间时，可以省略 `--workspace`。
- 使用这台电脑上的 LeapMux 且未指定 `--worker` 时，可以省略 `--dir`。标签页随后会在 shell 的当前文件夹中打开。
- 以 `~` 开头的路径需要放在引号中。如果没有引号，shell 会将 `~` 替换为本地的主目录，而该路径在另一台机器上是错误的。
- 由您亲自输入命令时，应用会切换到新标签页。由脚本或智能体运行命令时，新标签页会在后台打开。`--focus` 和 `--no-focus` 可以更改这一行为。

如需避免在每条命令中重复使用相同的标志，请使用 `leapmux context use --worker build-box --workspace Shop` 保存它们。`leapmux context show` 输出已保存的值，`leapmux context clear` 则将其移除。在标签页中运行的命令会改用该标签页的工作空间和机器。

## 查看输出 {#read-the-output}

| 标志 | 输出 |
| --- | --- |
| 无 | 便于阅读的表格和文本 |
| `-q` | 仅 ID，每行一个 |
| `--json` | 一行 `{"data": …}`；失败时为 `{"error": …}` |
| `--format ndjson` | 不带外层 `data` 的 JSON，每行一个对象 |
| `--format tsv` | 以制表符分隔的列 |

使用 `--json` 时，结果和错误都会写入标准输出。以下示例输出当前正在工作的所有智能体的标题：

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

脚本也可以使用退出码。[CLI 参考](/docs/reference/cli-reference/#exit-codes)列出了每个退出码及其处理方法。

## 命令会拒绝的操作 {#what-a-command-refuses}

以下五项检查可以防止错误的命令损害您的工作成果。错误消息会说明需要添加哪个标志，或者需要先运行哪个命令：

| 命令将执行的操作 | 退出码 | 仍要执行时 |
| --- | --- | --- |
| 关闭正在运行该命令的标签页、tile、窗口或工作空间 | 5 | `--allow-self` |
| 关闭或重启正在工作的标签页 | 5 | `--allow-busy` |
| 关闭固定的标签页，包括单独关闭，以及随其父标签页、tile 或窗口一起关闭 | 1 | 先运行 `leapmux tab unpin <tab>` |
| 关闭某个 worktree 的最后一个标签页，或者关闭某个分支的最后一个标签页，而该分支包含别处不存在的更改 | 2 | `--worktree keep`、`push` 或 `discard` |
| 删除别处不存在的提交，或者删除包含未提交的更改的 worktree | 5；使用 `--worktree discard` 时为 2 | `--force` |

- `keep` 会使文件和分支保持原样。`push` 会先推送分支的最后一次提交。它不会提交您的更改，这些更改会保留在文件中。`discard` 会删除 worktree 及其分支。如何选择，请参阅[关闭与删除 worktree](/docs/workspace/close-and-delete-worktrees/)。
- `git branch delete`、`worktree remove` 和 `--worktree discard` 会输出已删除分支的提交 ID，以及用于恢复该分支的命令。
- 关闭标签页时，其子标签页也会一同关闭，包括其他机器上的子标签页。会同时关闭子标签页的命令只接受 `--worktree keep`。

在标签页中，只读取信息的命令在未指定目标时使用该标签页本身。会更改智能体、终端、标签页、tile 或工作空间的命令则始终需要指定目标。

## 如果出现问题 {#if-something-goes-wrong}

运行 `leapmux doctor`。它会检查本地服务、Hub、您的登录状态以及您的 Worker。

- **“no Hub selected”：**\ 命令不知道应使用哪个 Hub。请传入 `--hub <url>`，或先登录。[Hub 的解析顺序](/docs/reference/cli-reference/#hub-resolution-order)列出了命令查找 Hub 的位置。在标签页中，[少数命令](/docs/cli/inside-a-tab/#what-a-tab-cannot-do)需要您自己的登录信息。
- **命令不显示您自己电脑上的 LeapMux：**\ 登录某个 Hub 后，命令会使用该 Hub。如需使用您自己的电脑，请在那台电脑上的标签页中运行命令，或使用 `leapmux auth logout` 从该 Hub 退出登录。
- **命令拒绝 Worker 的密钥：**\ 接受密钥之前，请先[检查密钥](/docs/machines/workers/#when-the-key-of-a-machine-changed)。
- **以 `-` 开头的消息因被视为未知标志而失败：**\ 在消息前面加上 `--`，例如 `leapmux agent send tests -- "-v is the verbose flag"`。

## 相关页面 {#related}

- [设置开发者工具](/docs/cli/developer-tools/)：在每台机器上安装命令、自动补全和技能。
- [等待智能体、终端和事件](/docs/cli/waits-and-events/)：编写脚本的下一步。
- [访问另一台机器上的服务](/docs/machines/tunnels/)：使用 `leapmux tunnel` 访问另一台机器的端口。
- [CLI 参考](/docs/reference/cli-reference/)：简称、退出码、变量和文件。
