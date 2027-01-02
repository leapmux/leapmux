---
title: "在另一台机器上运行命令"
description: "在另一台机器上运行程序并获取其输出和退出码，在本机与该机器之间复制文件，以及使用只能通过 SSH 访问的机器。"
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

只需一个 shell，就可以在您的每台机器上运行程序。本页的命令使用与应用相同的加密连接，因此无需在另一台机器上开放端口，也无需登录该机器。为您运行智能体的机器称为 Worker。

示例中使用名为 `build-box` 的 Worker。`leapmux worker list` 输出您的各个 Worker 的名称。

## 运行程序 {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

程序运行期间会显示其输出。程序结束后，`leapmux worker exec` 以相同的退出码退出，因此测试失败时，脚本也会失败。

- 将 `leapmux` 的所有标志放在 `--` 之前。其后的所有内容都是程序及其参数。可以省略 Worker 名称以使用默认 Worker。
- `--dir` 接受 Worker 上的完整路径，或用引号括起来、以 `~/` 开头的路径，以便由 Worker 展开（`--dir '~/app'`）。如果未指定，程序会在该机器上您的主目录中启动。
- `--timeout 20m` 会在 20 分钟后停止程序，命令以退出码 6 退出。如果未指定，则没有时间限制。最大值为 24 小时。
- `--env NAME=value` 设置变量，`--stdin` 将您的标准输入发送给程序。

LeapMux 直接启动程序，不经过 shell。如需使用 `&&`、管道或 `*`，请传入 `--shell`（或 `--shell=<shell>`），并在 `--` 之后提供一条命令字符串。如果 Worker 找不到 `npm` 等程序，请直接启动登录 shell（例如 `bash -lc`），以便读取您账户的 shell 配置文件：

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

引号之外的 `<` 和 `>` 由您自己的 shell 处理。以下命令将本地文件 `data` 发送到 Worker，并将结果写入您电脑上的 `data.gz`：

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

该程序没有终端，因此无法向您提问。对于需要终端的程序，请使用 `leapmux worker shell name:build-box` 打开 shell，或打开[终端标签页](/docs/workspace/terminals/)。

### 区分程序失败与连接失败 {#tell-a-failed-program-from-a-failed-connection}

程序退出时返回的数字，可能与 `leapmux` 表示自身错误的数字相同。例如，7 也表示 Worker 不可用。如果脚本必须区分这两种情况，请保存一份报告：

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

运行之前，该文件不能存在。运行之后，文件中会包含 `data`（内含程序的退出码），或包含 `error`（说明 LeapMux 无法运行该程序的原因）。

使用 `--json` 时，命令会输出多条记录。程序的输出采用 base64 编码，最后一条记录的 `.data.exit_code` 包含退出码。此时，只要程序失败，命令本身就以退出码 1 退出。

## 复制文件 {#copy-files}

先写源路径，再写确切的目标路径。Worker 上的路径必须是完整路径：

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| 标志 | 作用 |
| --- | --- |
| `-r` | 复制文件夹。目标路径不能已经存在。 |
| `--mkdir` | 创建目标路径上缺少的上级文件夹 |
| `--overwrite` | 替换一个已存在的文件。如果未指定，命令以退出码 5 退出。 |
| `--dry-run` | 检查两个路径，但不复制任何内容。它会完整读取源内容以确定其大小。 |

- 一次复制最多可以包含 2 GiB 数据以及 100,000 个文件和文件夹。两台机器都需要有可用空间来存放临时副本。
- LeapMux 不复制符号链接。如果文件夹中包含符号链接，命令会失败。
- 使用 `-` 代替本地路径，可以从标准输入读取，或写入标准输出。
- 如果复制耗时超过几秒，会在标准错误中输出进度。传入 `-q` 可隐藏该输出。

如需复制源代码，使用 `git push` 和 `git fetch` 通常更简单。

## 通过 SSH 使用机器 {#use-a-machine-over-ssh}

如果可以通过 `ssh` 访问某台机器，就可以在这些命令中使用它，即使 LeapMux 从未在该机器上运行过。将 `gpu-box` 替换为您的 SSH 配置中的主机，或替换为 `user@host`：

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

首次使用时，LeapMux 会将自己的程序复制到该机器。支持哪些系统，请参阅[通过 SSH 添加机器](/docs/machines/ssh-hosts/)。

- 接受 `--worker` 的命令也接受 `--worker ssh:gpu-box`。
- 如需在每条命令中都使用该机器，请设置 `LEAPMUX_SSH=gpu-box`，或运行 `leapmux context use --ssh gpu-box`。命令中的 `--worker` 优先。
- 在脚本中遇到未知的主机密钥时，SSH 无法询问您是否信任它。请检查密钥，然后保存一次：`leapmux ssh trust gpu-box`。使用 `--yes` 时，命令不会询问。
- 如果您的 Hub 需要登录，首次连接某台机器时，LeapMux 可能会要求您[验证身份](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。脚本无法完成这项验证，因此请在运行脚本之前先连接一次该机器。

### SSH 连接的发起位置 {#where-the-ssh-connection-starts}

| 您的情况 | 运行 `ssh` 的位置 |
| --- | --- |
| 您的某个 Worker 可以运行 `ssh`，例如 Solo 模式下您自己的电脑 | 该 Worker。如果有多个，请使用 `--via-worker` 选择一个。 |
| 您使用 Hub，但没有这样的 Worker 在线 | 您输入命令的电脑，直到命令结束 |
| 您完全不使用 Hub | 您输入命令的电脑，直到命令结束 |
| 您在 LeapMux 的标签页中 | 命令不会发起连接。它只能使用已经连接的机器。 |

如果 `ssh` 在您输入命令的电脑上运行，则每条命令都会重新连接。如需让机器保持连接，请在另一个终端窗口中运行 `leapmux ssh bridge gpu-box`。如果该机器自身可以访问 Hub，则可以使用 `leapmux ssh connect gpu-box` 连接它，无需保持窗口打开。

### 没有 Hub 时 {#without-a-hub}

如果您从未登录过任何 Hub，并且您的电脑上没有运行 LeapMux，`--ssh` 仍然可用。命令会为这一次运行启动一个临时的私有 LeapMux。结束时，它会删除自己放在另一台机器上的所有内容，但 LeapMux 的程序除外。

在这种情况下，可以使用以下命令：

- `worker exec`、`worker shell`、`worker ping` 和 `worker info`
- `file list`、`read`、`search`、`put` 和 `get`
- `git` 和 `worktree`，但快照及其检查除外
- `tunnel`、`usage`、`terminal shells` 和 `skill list`
- `agent open --wait`、`terminal open --wait`、`agent providers` 和 `agent sessions`

其他命令，例如 `tree`、`workspace`、`tab`，或不带 `--wait` 的 `agent open`，需要持续运行的 LeapMux。请先使用 `leapmux up` 启动它。

## 如果出现问题 {#if-something-goes-wrong}

- **`worker exec` 运行期间连接中断：**\ Worker 会立即停止程序，且您无法得知程序是否已执行完毕。如果命令会更改内容，请先查看该机器的状态，然后再重新运行。
- **命令结束后或按下 `Ctrl+C` 后，程序仍在运行：**\ LeapMux 会停止该程序以及由它启动的程序。在 macOS 和 Linux 上，自行脱离的程序（例如后台服务）可能会继续运行。请勿以这种方式启动服务。
- **复制结束但没有结果：**\ 再次运行命令之前，请先查看目标路径。
- **`--ssh` 因 Hub 没有响应而失败：**\ 登录后，命令始终使用该 Hub。如需让某条命令[不通过 Hub 运行](#without-a-hub)，请将 `LEAPMUX_CONTROL_CONFIG_DIR` 设置为一个新的空文件夹。
- **SSH 没有该机器的密钥记录，或密钥已更改：**\ 请参阅[通过 SSH 添加机器](/docs/machines/ssh-hosts/)。

## 相关页面 {#related}

- [合并前验证并行工作](/docs/guides/verify-parallel-work/)：在另一台机器上对合并后的更改运行测试。
- [访问另一台机器上的服务](/docs/machines/tunnels/)：使用远程机器的端口。
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) 和 [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put)：所有标志。
