---
title: "检查与条件"
description: "为自动化编写检查命令和 Only if 条件：退出码、shell、YAML 格式、输出限制以及经过测试的示例。"
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

**检查**按一定间隔轮询系统，并在发现问题时启动一次运行。**Only if** 条件在每次按计划或由检查触发的运行之前执行，决定是否允许启动运行。本页说明两者的退出码、shell、限制以及经过测试的命令示例。

## 退出码对照 {#exit-codes-side-by-side}

检查和 **Only if** 条件对退出码 `0` 赋予相反的含义：

| 退出码 | 在检查（`check`）中 | 在条件（`only_if`）中 |
| --- | --- | --- |
| `0` | 无需操作。不启动运行。 | 条件成立。启动运行。 |
| `1` | 发现问题。启动运行。 | 条件不成立。不启动运行。 |
| `2` 至 `125` | 发现问题。启动运行。 | 错误。不启动运行，LeapMux 会立即提醒您，但不暂停该自动化。 |
| `126` 或更高 | 错误。连续三次出错会提醒您，同时该检查保持原定间隔。 | 错误。不启动运行，LeapMux 会立即提醒您，但不暂停该自动化。 |

在检查中，遇到传输失败或未登录时，请以退出码 `126` 而不是 `1` 退出。这样 LeapMux 会跳过本次运行，而不是在每个间隔都启动智能体，并在连续三次出错后在 **Tabs That Need You** 中显示提醒。在 **Only if** 条件中，发生错误时请以 `2` 退出，让 LeapMux 立即显示提醒而不暂停该自动化，避免将错误误判为“无需操作”。

当检查触发的运行正在工作时，LeapMux 会暂缓该检查，而不会按其间隔继续执行，并在该运行结束后等待 30 分钟再重新检查。请参阅[重叠运行](/docs/automations/runs/#overlapping-runs)，了解检查如何与其他事件和共享文件夹交互。

## LeapMux 如何运行命令 {#how-leapmux-runs-commands}

LeapMux 使用您的操作系统账户直接在 Worker 上运行每条检查和条件命令，且不显示审批请求。

- **Shell 环境：**\ LeapMux 会加载您登录 shell 的环境（包括 `PATH` 和导出的环境变量），然后在不加载交互式配置文件的干净 shell 中运行命令。`~/.bashrc` 或 `~/.zshrc` 中的别名和函数在检查中不存在，请使用 `PATH` 中的程序名或程序的完整路径。
- **缺少程序：**\ 程序缺失时，`sh`、`bash`、`zsh`、`fish` 和 PowerShell 会以退出码 `127` 退出，LeapMux 将其视为错误。`tcsh`、`csh`、`nu`、`xonsh` 和 `elvish` 会将缺少程序掩盖为退出码 `1` 或 `2`，在检查中看起来像是发现了问题。在 **Only if** 中，`tcsh`、`csh`、`nu` 和 `xonsh` 还会将缺少程序或错误掩盖为退出码 `1`，看起来像是“不运行”。请先使用 **Test Check**、**Test Condition** 或 `leapmux automation test` 测试命令。
- **管道：**\ 在管道（`a | b`）中，只有最后一个程序提供退出码。请使用 `|| exit 126`（在 **Only if** 中使用 `|| exit 2`）将程序的输出保存到变量中，而不要直接将其通过管道传给另一条命令。
- **Shell 语法：**\ `&&` 和 `||` 在 `nu`、`elvish` 和 Windows PowerShell 5 中无法使用。在 PowerShell 中，当不应启动运行时，以 `exit 1` 结束。
- **条件执行频率：**\ **Only if** 条件在每次运行前执行，因此对于检查事件，它可能在每个检查间隔都执行。**Run Now** 不会检查条件。

### 在 YAML 中使用 `|` 编写命令 {#write-commands-in-yaml-with-}

在自动化的 YAML 文件中，请将检查或条件写在字面量块标量（`check: |` 或 `only_if: |`）之后：

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

字面量块会原样保留引号、冒号、`#` 字符和换行符。如果不使用 `|`，YAML 会将冒号解析为映射、将 `#` 解析为注释，从而悄无声息地破坏 shell 命令或直接拒绝该文件。

### 智能体从检查中接收到的内容 {#what-the-agent-receives-from-a-check}

当检查触发智能体运行时，LeapMux 会合并检查的标准输出和标准错误，标记为数据后传递给智能体。在终端中执行的命令不会收到检查输出。

- LeapMux 会将输出截断为 4,096 字节（4 KB），避免输出过多的命令占满上下文。
- 只输出智能体需要的事实，例如状态码、挂载点或运行 URL。
- **切勿在检查中输出陌生人的文本**（例如 issue 正文、拉取请求评论或不受信任的 HTTP 响应正文）。将检查输出标记为数据并不能阻止植入的指令影响智能体。请参阅[信任模型](/docs/security/trust-model/#content-that-you-did-not-write)。

## 经过测试的示例 {#tested-examples}

以下 POSIX 命令已在 `sh`、`bash` 和 `zsh -f` 中测试，Fish 命令已在 `fish` 中测试。PowerShell 示例面向 PowerShell 7（Windows PowerShell 5 中没有 `-SkipHttpErrorCheck`）。

### Only if：未关闭的 Dependabot 拉取请求 {#only-if-open-dependabot-pull-requests}

至少有一个未关闭的 Dependabot 拉取请求时以 `0` 退出，没有时以 `1` 退出，`gh` 失败时以 `2` 退出，以免掩盖错误：

```sh
# sh、bash 和 zsh。第一行失败时以 2 退出，因此 gh 出错在这里也会视为错误。
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### 检查：必须返回 200 的 Web 端点 {#check-a-web-endpoint-that-must-answer-200}

将传输错误（`exit 126`）与非 200 的 HTTP 响应（`exit 1`）区分开：

```sh
# sh、bash 和 zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### 检查：Worker 上的磁盘使用率 {#check-disk-usage-on-the-worker}

```sh
# sh、bash、zsh 和 fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### 检查：`main` 上失败的 CI {#check-failed-ci-on-main}

使用 Worker 上 `gh` 的常规登录状态。当 CI 仍在运行，或者该自动化已有一个等待审查的未关闭拉取请求（`automation/ci-*`）时以 `0` 退出；如果 `gh` 失败，则以 `126` 退出：

```sh
# sh、bash 和 zsh
run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
open=$(gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
case $run in
  failure*|timed_out*|startup_failure*) ;;
  *) exit 0 ;;
esac
[ -z "$open" ] || exit 0
echo "CI failed on main: ${run#* }"
exit 1
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## 相关页面 {#related}

- [创建自动化](/docs/automations/create-an-automation/)：组合事件、随机延迟和条件。
- [运行、清理与智能体的更改](/docs/automations/runs/)：了解重叠运行如何工作，以及连续失败或未解决的运行何时会暂停自动化或检查事件。
- [信任模型](/docs/security/trust-model/)：检查命令和检查输出的安全限制。
