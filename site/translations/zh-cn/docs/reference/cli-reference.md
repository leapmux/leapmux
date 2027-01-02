---
title: "CLI 参考"
description: "查阅适用于所有 leapmux 命令的内容：简称、全局标志、退出码、查找 Hub 的方式、环境变量以及命令使用的文件。"
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

本页列出适用于所有 `leapmux` 命令的内容。如需查看某个命令的参数和标志，请参阅[命令参考](/docs/reference/commands/)。如需学习如何使用该命令，请从[使用命令行](/docs/cli/cli-guide/)开始。

## 顶级命令组与全局标志 {#top-level-command-groups-and-global-flags}

`leapmux --help` 显示相同的分组：

| 命令组 | 命令 | 参考 |
|---|---|---|
| Daily Work | `tree`, `digest`、`search`、`show`、`workspace`、`section`、`tab`、`agent`、`artifact`、`terminal`、`browser`、`computer`、`events`、`notify`、`notification`、`usage`、`memory`、`role`、`automation` | [工作空间与标签页](/docs/reference/commands/workspaces-and-tabs/)、[搜索](/docs/reference/commands/search/)、[智能体](/docs/reference/commands/agents/)、[artifact](/docs/reference/commands/artifacts/)、[终端](/docs/reference/commands/terminals/)、[浏览器](/docs/reference/commands/browser/)、[电脑](/docs/reference/commands/computer/)、[事件](/docs/reference/commands/workers-and-events/)、[用量](/docs/reference/commands/usage/)、[共享记忆与角色](/docs/reference/commands/memory/)、[自动化](/docs/reference/commands/automations/) |
| Files & Git | `file`、`git`、`worktree` | [Git 与文件](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`、`window`、`layout` | [布局与窗口](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`、`doctor`、`auth`、`context`、`settings`、`worker`、`ssh`、`tunnel`、`setup` | [身份验证与会话](/docs/reference/commands/auth-and-session/)、[Worker](/docs/reference/commands/workers-and-events/)、[开发者工具](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`、`rpc`、`recover` | [管理](/docs/reference/commands/admin/)、[rpc](/docs/reference/commands/auth-and-session/)、[recover](/docs/reference/commands/recover/) |
| Meta | `guide`、`skill`、`version`、`commands`、`completion`、`help` | [开发者工具](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`、`up`、`down` | [daemon](/docs/reference/commands/daemon/) |

`up` 是 `daemon solo start` 的简写，`down` 是 `daemon solo stop` 的简写。`rpc` 用于调用 Hub 或 Worker 中没有专用命令的过程。它不执行其他命令所做的任何[安全检查](/docs/cli/cli-guide/#what-a-command-refuses)。

程序也可以读取相同的信息：`leapmux commands [prefix] --json` 会输出每个命令及其参数、标志和示例。`--compact` 会省略说明、示例和可选标志。`leapmux guide` 会输出一份面向编程智能体的指南。

### 全局标志 {#global-flags}

| 标志 | 默认值 | 作用 |
|---|---|---|
| `--hub <url>` | 请参阅 [Hub 的解析顺序](#hub-resolution-order) | 使用此 Hub |
| `--ssh <target>` | 无 | [通过 SSH](/docs/cli/remote-commands/) 使用此机器：已保存的主机、`~/.ssh/config` 中的主机、`user@host[:port]` 或 `ssh://…` |
| `--via-worker <worker>` | 由命令选择 | 选择运行 `ssh` 的 Worker |
| `--json` | 关闭 | 为每个结果输出一行 JSON |
| `--format <format>` | `text` | `text`、`json`、`ndjson` 或 `tsv` |
| `-q`、`--quiet` | 关闭 | 仅输出 ID，每行一个 |
| `--fields <names>` | 全部 | 仅输出这些列或字段，以逗号分隔 |
| `--no-header` | 关闭 | 省略表格的标题行 |
| `-w`、`--wide` | 关闭 | 完整输出 ID 和较长的值 |
| `--color <when>` | `auto` | `auto`、`always` 或 `never` |
| `-v`、`--version` | | 输出程序的版本。只有 `leapmux` 本身接受此标志。 |

请勿将 `--quiet` 与 `--json` 或 `--format` 一起使用。少数命令会拒绝其中的某些标志，[命令参考](/docs/reference/commands/)中列出了这些标志。

`leapmux version` 还会输出 Hub 和 Worker 的版本。

### 简称 {#short-names}

这些名称不会改变，因此可以在脚本中使用。您自行缩短的名称（例如用 `works` 代替 `workspace`）在以后的版本中可能会匹配两个命令。

| 简称 | 命令 |
|---|---|
| `lmx` | `leapmux` |
| `ag`、`term`、`br`、`cu` | `agent`、`terminal`、`browser`、`computer` |
| `ws`、`wt`、`wk`、`win` | `workspace`、`worktree`、`worker`、`window` |
| `ev`、`notif`、`tun`、`ctx` | `events`、`notification`、`tunnel`、`context` |
| `pref`、`prefs`、`skills` | `settings`、`settings`、`skill` |
| `overview`、`ps` | `tree` |
| `ls`、`mv`、`cat` | `list`、`move`、`read` |
| `rm` | `close`、`delete` 或 `remove`，取决于命令组提供哪一个 |
| `new` | `create` |
| `agent req`、`agent msg`、`agent q` | `agent requests`、`agent messages`、`agent queue` |
| `file grep`、`file find` | `file search`、`file glob` |
| `tunnel fwd`、`tunnel nc` | `tunnel forward`、`tunnel connect` |

### 时长 {#durations}

`--timeout` 等标志接受 `ms`、`s`、`m` 和 `h`，例如 `90s` 或 `1h30m`。`daemon` 命令和配置文件还接受 `d` 和 `w`，在这些地方，不带单位的数字表示秒数。

## 退出码 {#exit-codes}

所有命令都使用以下退出码。使用 `--json` 时，失败的命令会将 `{"error": …}` 输出到标准输出，其中包含字段 `code`、`message`、`hints` 和 `retryable`。

| 退出码 | 错误中的 `code` | 含义 | 处理方法 |
|---|---|---|---|
| 0 | | 成功 | 继续操作。 |
| 1 | `invalid_argument`、`conflict`、`internal`、`version_mismatch` | Hub、Worker 或某项检查拒绝了请求，或者其中某处发生了故障。 | 阅读错误消息。如果是 `conflict`，请查看当前状态。将同一个 `--request-id` 用于不同的消息，也会导致 `conflict`。 |
| 2 | `usage` | 命令行有误，或者缺少必需的选项。LeapMux 未发送任何内容。 | 更正命令。 |
| 3 | `not_logged_in`、`permission_denied` | 没有有效的登录信息，或者缺少权限 | 重新登录，或使用具有更多权限的令牌。 |
| 4 | `not_found`、`ambiguous_target` | 没有匹配的对象，或者匹配的对象不止一个。 | 使用 ID。 |
| 5 | `self_target_refused`、`tab_busy_refused` | 该命令会关闭自身所在的标签页，或者停止正在进行的工作。 | 等待，或传入消息中显示的标志。 |
| 5 | `agent_waiting` | 智能体正在等待答复，因此您的消息未发送。 | 运行 `leapmux agent requests`。 |
| 5 | `browser_refused` | Worker 拒绝了 `browser` 命令。 | 阅读消息中的原因。 |
| 5 | `computer_refused` | Worker 拒绝了 `computer` 命令。 | 阅读消息中的原因。 |
| 5 | `conflict` | `git branch delete` 或 `worktree remove`：删除会导致已有的提交或未提交的更改丢失。 | 保留这些内容，或者检查后传入 `--force`。 |
| 5 | `conflict` | `file put` 或 `file get`：目标已存在。`worker exec`：状态文件已存在。`worktree preview` 或 `verify`：某个 checkout 已更改，或者缺少 `--allow-transfer`。`worktree overlap --fail-on conflict`：未能测试每一次合并。`worktree forget`：该次运行可能仍在进行。 | 选择其他文件，或者根据消息中的询问作出决定。 |
| 6 | `timeout`、`not_found`、`conflict` 或无错误 | 等待在条件满足之前结束。如果是 `not_found`，说明标签页已关闭，或者有人移除了该消息。如果是 `conflict`，说明没有回复符合该 schema。 | 查看智能体或终端。 |
| 7 | `worker_offline`、`unavailable` | Hub 或 Worker 当前不可用。`retryable` 为 `true`。 | 稍后重试。 |
| 7 | | `worktree overlap`、`verify` 或 `cancel`：结果未覆盖所有 checkout 或机器。 | 查看结果中的覆盖范围。 |
| 8 | | 仅限 `daemon <mode> status`：服务已停止。 | |
| 130 | | 您按下了 `Ctrl+C`。在这种情况下，`leapmux events` 以退出码 0 退出。 | |

有两个命令返回其他退出码：

- `worker exec` 以其所运行程序的退出码退出。使用 `--json` 时，如果程序失败，则以退出码 1 退出。
- 服务正在运行时，`daemon <mode> status` 以退出码 0 退出，即使 Worker 当前未连接到其 Hub 也是如此。如果服务失败或没有响应，则以退出码 1 退出。

当 Worker 正在下载浏览器，或者 Worker 没有可用的浏览器时，`browser` 命令也会以退出码 7 退出。

## Hub 的解析顺序 {#hub-resolution-order}

命令按以下顺序查找，并使用找到的第一个来源：

| 顺序 | 来源 | 备注 |
|---|---|---|
| 1 | `--hub <url>` | 在标签页中也适用。但 `browser`、`computer`、`artifact publish`、`artifact revise`、`artifact group publish`、指定了文件或清单的 `artifact group revise` 和 `artifact group create` 在标签页中会拒绝此标志，而 `admin` 无法在标签页中运行。 |
| 2 | 标签页 | `LEAPMUX_CONTROL_SOCK` 将标签页中的命令连接到该标签页的 Worker。 |
| 3 | `LEAPMUX_HUB` | |
| 4 | 已保存的 Hub | 使用 `leapmux context use --hub <url>` 或 `leapmux auth use <url>` 保存。 |
| 5 | 唯一的登录信息 | 当这台电脑上恰好只保存了一份登录信息时使用。 |
| 6 | 这台电脑上的 LeapMux | 仅当没有保存任何登录信息时使用。命令会依次查找正在运行的 `solo`、`dev` 和 `hub`。 |

设置了 `LEAPMUX_CONTROL_CONFIG_DIR` 或 `LEAPMUX_CONTROL_STATE_DIR` 时，不会使用最后一个来源。

如果没有任何匹配的来源，命令会失败，并显示“no Hub selected”。使用 `--ssh` 时，许多命令此时仍可[不通过 Hub 运行](/docs/cli/remote-commands/#without-a-hub)。

## Worker 的解析顺序 {#worker-resolution-order}

在单个 Worker 上运行的命令按以下顺序查找，并使用找到的第一个来源：

1. `<worker>` 参数、`--worker` 或 `--ssh`
2. `LEAPMUX_SSH`
3. 标签页的 Worker
4. 使用 `leapmux context use --ssh <host>` 或 `leapmux context use --worker <worker>` 保存的机器
5. 您唯一在线的 Worker

`file put` 和 `file get` 始终需要 `--worker` 或 `--ssh`。对于 `leapmux agent open --role <role>`，如果该角色为账户角色、其中的每个智能体都只允许同一个确切的 Worker，且既未指定 `--worker` 也未指定 `--ssh`，该命令就会使用那个 Worker（仓库角色不会更改所选 Worker）。如果未指定 `--worker` 或 `--ssh`，`agent search`、`usage` 和[查找 artifact 或分组的命令](/docs/workspace/artifacts/#read-from-another-worker)都会在您所有在线的 Worker 上搜索。

## 本地服务 {#local-services}

`leapmux daemon <mode>` 用于控制这台电脑上的 LeapMux。模式为 `solo`、`hub`、`worker` 或 `dev`。各种模式的对比请参阅[运行模式](/docs/self-hosting/run-modes/)，具体步骤请参阅[作为服务运行](/docs/self-hosting/services/)。[daemon 命令](/docs/reference/commands/daemon/)和 [recover 命令](/docs/reference/commands/recover/)的页面列出了所有标志。

| 命令 | 作用 |
|---|---|
| `daemon <mode> start` | 如果服务不存在则先安装，然后启动服务，并等待其准备就绪 |
| `daemon <mode> stop` | 停止服务，并等待其停止 |
| `daemon <mode> restart` | 停止服务，然后重新以服务方式启动 |
| `daemon <mode> status` | 输出状态、地址和最近一次故障 |
| `daemon <mode> logs` | 输出最近一次启动的日志。`-f` 会持续输出新的日志。 |
| `daemon <mode> enable` | 安装服务，使其在登录系统或开机时启动，但不会立即启动 |
| `daemon <mode> disable` | 移除服务。请先停止服务。 |
| `daemon <mode> run` | 不安装服务，直接在前台运行，适用于容器 |
| `daemon worker register` | 将这台电脑注册为 Worker，但不启动它 |
| `daemon worker deregister` | 移除这台电脑上已停止的 Worker 的注册信息 |
| `daemon worker cross-worker-pins` | 列出并移除此 Worker 保存的其他 Worker 的密钥 |
| `daemon worker browser` | 安装并检查用于浏览器标签页的浏览器 |
| `daemon worker computer` | 安装并检查用于[电脑标签页](/docs/workspace/computer-setup/)的程序，并开启或关闭 Computer Use |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` 输出一行 `{"data": <report>}`。不可用的值为 `null`。

| 字段 | 值 |
|---|---|
| `instance_id`、`mode` | 文本 |
| `execution` | `service` 或 `foreground` |
| `startup` | `login` 或 `boot` |
| `configured` | 当服务与其已保存的设置一致时为 `true` |
| `process` | `state`、`pid` 和 `started_at`。状态为 `starting`、`running`、`stopping`、`stopped`、`failed` 或 `unresponsive`。 |
| `readiness` | `starting`、`ready`、`ready_for_setup` 或 `failed` |
| `url` | 要在浏览器中打开的地址。对于 Worker、已停止的服务，以及没有 TCP 地址的情况，值为 `null`。 |
| `registration` | `state`、`worker_id` 和 `hub_url`。状态为 `not_applicable`、`unregistered`、`pending`、`registered` 或 `invalid`。 |
| `worker_key_sha256` | Worker 的[密钥摘要](/docs/machines/workers/#when-the-key-of-a-machine-changed)，也包括 `solo` 和 `dev` 模式的 Worker |
| `connection` | `state` 和 `last_error`。状态为 `not_applicable`、`pending_setup`、`connecting`、`connected` 或 `disconnected`。 |
| `attempt` | 最近一次启动：`id`、`started_at`、`ended_at`、`exit_code`、`error` 和 `log_path` |
| `diagnostics` | 日志摘录列表，每条摘录包含 `kind`、`title`、`body` 和 `source` |

### 用于取消注册 Worker 的三个命令 {#three-commands-that-deregister-a-worker}

| 命令 | 适用的 Worker | 运行位置 |
|---|---|---|
| `leapmux daemon worker deregister` | 这台电脑的 Worker | 在这台电脑上，并且要先停止该 Worker。该命令还会删除已保存的凭据，但会保留对话。 |
| `leapmux worker deregister <worker>` | 您的某个 Worker | 任何位置，使用您自己的登录信息 |
| `leapmux admin worker deregister <worker>` | 任何用户的 Worker | 在标签页之外，以管理员身份运行 |

## 环境变量 {#environment-variables}

### 为命令设置的变量 {#variables-that-you-set-for-a-command}

| 变量 | 作用 |
|---|---|
| `LEAPMUX_HUB` | 未指定 `--hub` 且命令不在标签页中运行时所用的 Hub |
| `LEAPMUX_SSH` | 既未指定 `--ssh` 也未指定 `--worker` 时所用的 SSH 机器 |
| `LEAPMUX_CONTROL_CONFIG_DIR` | [该命令的所有文件](#files-of-the-leapmux-command)所在的文件夹，包括已保存的默认值、登录信息和密钥 |
| `LEAPMUX_CONTROL_STATE_DIR` | 仅存放登录信息和密钥的文件夹 |
| `LEAPMUX_CONTROL_NO_PROMPT` | 设为任意值时，命令绝不会提问，也不显示进度动画。如果命令需要答复，则会失败。智能体标签页和 `CI=true` 具有相同的效果。 |
| `LEAPMUX_FOCUS_NEW` | `1` 会立即显示每个新标签页，`0` 则在后台打开。`--focus` 和 `--no-focus` 优先生效。 |
| `LEAPMUX_NO_CONTROL_HANDOFF` | 设为任意值时，标签页中的 `leapmux` 会自行运行每个命令。未设置时，其他版本会将命令转交给标签页所用的版本。 |
| `NO_COLOR`、`CLICOLOR_FORCE` | 当 `--color` 为 `auto` 时，关闭或开启颜色 |
| `XDG_CONFIG_HOME`、`XDG_DATA_HOME`、`XDG_STATE_HOME`、`XDG_CACHE_HOME`、`XDG_RUNTIME_DIR` | 更改 [LeapMux 文件夹](#files-and-directories)的位置。每个值都必须是完整路径。 |
| `LEAPMUX_RUNTIME_DIR` | 存放套接字的文件夹。如果 LeapMux 报告套接字的路径过长，请设置一个较短的路径。 |

**如需将脚本与您自己的登录信息隔离，请仅设置 `LEAPMUX_CONTROL_CONFIG_DIR`，并将其指向一个新文件夹。**\ 设置 `LEAPMUX_CONTROL_STATE_DIR` 是不够的：命令仍会读取您自己的 `context.json`。如果您在其中保存了 Hub，命令会使用该 Hub，而不是新登录信息所对应的 Hub。

### 标签页中的变量 {#variables-in-a-tab}

LeapMux 会在每个智能体和终端中设置以下变量。您可以读取这些变量，但请勿设置。

| 变量 | 设置范围 | 值 |
|---|---|---|
| `LEAPMUX_DIR` | 全部 | [存放临时文件的文件夹](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | 全部 | `leapmux` 所连接的套接字 |
| `LEAPMUX_CONTROL_TOKEN` | 全部 | 该标签页的凭据 |
| `LEAPMUX_CONTROL_USER_ID` | 全部 | 您的用户 ID |
| `LEAPMUX_CONTROL_WORKER_ID` | 全部 | 该标签页的 Worker |
| `LEAPMUX_CONTROL_CLI` | 全部，使用 `.AppImage` 时除外 | 与 Worker 版本匹配的 `leapmux` 的完整路径 |
| `LEAPMUX_CONTROL_WORKING_DIR` | 全部 | 标签页启动时所在的文件夹 |
| `LEAPMUX_CONTROL_TAB_ID`、`LEAPMUX_CONTROL_TAB_TYPE` | 全部，Quake 终端除外 | 标签页的 ID，以及 `agent` 或 `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | 终端 | 终端的 ID |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | 智能体 | 智能体的种类，也是 `--provider` 的默认值 |

标签页绝不会获得打开它的标签页的变量值。

### Worker 的变量 {#variables-of-a-worker}

Worker 在启动时读取以下变量。如需了解如何为服务设置变量，请参阅[作为服务运行](/docs/self-hosting/services/)。

| 变量 | 作用 |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`、`LEAPMUX_SHELLS` | 选择[终端标签页的 shell](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | 未选择模型时，新智能体所用的模型。`<AGENT>` 为 `CLAUDE`、`CODEX`、`COPILOT`、`ANTIGRAVITY`、`GROK`、`MUSE`、`DEVIN`、`OPENCODE`、`COMMANDCODE`、`PI`、`OHMYPI`、`HERMES`、`ZCODE`、`QODER` 或 `DEEPSEEK_HARNESS`。 |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | 未选择推理强度时，新智能体所用的推理强度，适用于上述智能体。对于 Claude Code，仅当您还设置或选择了模型时才有效。 |
| `LEAPMUX_ZCODE_SCRIPT`、`LEAPMUX_ZCODE_NODE` | LeapMux 找不到 ZCode 时使用的 `zcode.cjs` 路径，以及运行它的 Node.js |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | 包含 GitHub CLI 登录信息的文件夹的完整路径。`leapmux worktree inspect --verbose` 使用它来读取拉取请求及其检查状态。Worker 不会为此使用任何其他 GitHub 登录信息。 |

运行 `ssh` 的程序（即 Worker 或 `leapmux` 命令）还会读取以下变量：

| 变量 | 作用 |
|---|---|
| `LEAPMUX_SSH_CONFIG` | 用于代替 `~/.ssh/config` 的其他文件 |
| `LEAPMUX_SSH_KNOWN_HOSTS` | 用于保存已知主机密钥的其他文件 |
| `LEAPMUX_SSH_WORKER_BINARY` | 这台电脑上要复制到 SSH 机器的 `leapmux` 程序 |
| `LEAPMUX_RELEASES_URL` | 发布文件的 HTTPS 地址。默认值为 `https://leapmux.dev/releases`。 |
| `LEAPMUX_CHANNEL` | `default`、`stable` 或 `prerelease`。开发构建使用 `prerelease`，发布版本使用 `default`。 |

Hub 或 Worker 的大多数选项也有一个以 `LEAPMUX_HUB_` 或 `LEAPMUX_WORKER_` 开头的变量。名称中包含点号的选项（例如 `storage.type`）没有对应的变量。[配置参考](/docs/self-hosting/configuration-reference/)列出了所有选项。容器还会读取 [`LEAPMUX_MODE`](/docs/self-hosting/containers/)。

## 文件与目录 {#files-and-directories}

LeapMux 为您的操作系统账户保存的文件位于以下五个文件夹中：

| 文件夹 | macOS 和 Linux | Windows | `XDG_*` 变量 |
|---|---|---|---|
| 配置 | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| 数据 | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| 状态 | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| 缓存 | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| 运行时 | `/tmp/leapmux-<uid>` | 临时文件夹中的一个文件夹 | `$XDG_RUNTIME_DIR/leapmux` |

### Hub 和 Worker 的文件 {#files-of-a-hub-and-a-worker}

`<mode>` 为 `solo`、`hub`、`worker` 或 `dev`。`<data>` 是该模式的数据文件夹。在 `solo` 和 `dev` 中，数据文件夹和状态文件夹各包含一个 `hub` 文件夹和一个 `worker` 文件夹，分别存放这两个部分的文件。

| 文件 | 内容 |
|---|---|
| `<config>/<mode>/<mode>.yaml` | 您的选项。没有此文件时，LeapMux 也能运行。 |
| `<data>/` | 默认为您的操作系统账户的数据文件夹下的 `<mode>` 文件夹。可以使用 `--data-dir` 选择其他文件夹。 |
| `<data>/hub.db` | 使用 SQLite 的 Hub 的数据库 |
| `<data>/encryption.key` | Hub 的密钥文件。请妥善保密。 |
| `<data>/worker.db` | Worker 的对话、队列和终端，您所有工作空间的标题，以及共享记忆 |
| `<data>/credentials.json` | Worker 的注册信息，包含其私钥。请妥善保密。 |
| `<data>/lifecycle/` | 锁文件和正在运行的服务的状态。请勿编辑。 |
| `<state>/<mode>/service.yaml` | 已保存的服务设置 |
| `<state>/<mode>/logs/` | 本次启动以及之前 10 次启动的日志 |
| `<state>/<mode>/pending-registration.json` | 尚未完成的注册信息，包含私钥。注册成功或 Hub 拒绝注册时，LeapMux 会删除此文件。 |
| `<state>/<mode>/cross-worker-pins.json` | 此 Worker 信任的其他 Worker 的密钥 |
| `<state>/worker-directories/` | 记录这台电脑上每个 Worker 的数据目录所在的位置。`leapmux daemon worker computer` 通过这些记录找到 Worker。 |
| `<data>/hub.db.setup.lock`、`<data>/worker.db.setup.lock` | 空文件。它们确保同一时间只有一个程序创建或更新数据库。 |
| `<runtime>/…/hub.sock`、`endpoints.json` | 正在运行的服务的本地套接字及其地址 |

如果选择的数据文件夹不在您的操作系统账户的数据文件夹中，状态会保存在 `<state>/instances/<id>/` 中。脚本必须使用 `status --json` 读取状态，而不能从这些文件中读取。

在 Solo 模式下，LeapMux Desktop 使用 `solo` 模式的文件，但会将[自己的日志](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)写入 `<state>/desktop/logs/`。

### `leapmux` 命令的文件 {#files-of-the-leapmux-command}

| 文件 | 内容 |
|---|---|
| `<config>/control/context.json` | `leapmux context use` 保存的值 |
| `<config>/control/ssh-hosts.json` | 由命令本身连接的 SSH 机器 |
| `<state>/control/credentials/<hub>.json` | 您在某个 Hub 上的登录信息。请妥善保密。 |
| `<state>/control/<hub>/pins.json` | 命令所信任的 Worker 的密钥 |

`LEAPMUX_CONTROL_CONFIG_DIR` 会同时替换 `<config>/control` 和 `<state>/control` 这两个文件夹。`LEAPMUX_CONTROL_STATE_DIR` 只替换 `<state>/control`，即使同时设置了这两个变量也是如此。

### 下载内容 {#downloads}

`<cache>/browser/chrome/` 存放用于浏览器标签页的浏览器，`<cache>/ssh-binaries/` 存放用于 SSH 机器的程序。两者都可以删除，LeapMux 会重新下载。

`<cache>/computer/` 存放用于电脑标签页的程序。删除后，请运行 `leapmux daemon worker computer install` 重新安装。

如需备份，请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。

## 相关页面 {#related}

- [命令参考](/docs/reference/commands/)：每个命令的参数和标志。
- [配置参考](/docs/self-hosting/configuration-reference/)：Hub 和 Worker 的选项。
- [等待智能体、终端和事件](/docs/cli/waits-and-events/)：在脚本中使用退出码。
