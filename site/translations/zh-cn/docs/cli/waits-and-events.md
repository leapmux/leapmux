---
title: "等待智能体、终端和事件"
description: "在智能体回复、提问或完成工作时，在终端命令结束时，或在工作空间中发生任何事件时，继续执行脚本。"
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

脚本经常需要等待：等待智能体回复、等待构建完成，或等待智能体提问。本页的命令无需使用 `sleep` 循环即可等待，因为有事件发生时，LeapMux 会通知命令。

| 等待的对象 | 使用 |
| --- | --- |
| 对一条消息的回复 | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| 同时工作的多个智能体 | [`leapmux agent wait`](#wait-for-several-agents) |
| 终端标签页中的程序 | [`leapmux terminal wait`](#wait-for-a-terminal) |
| 不使用终端的程序及其退出码 | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| 您的工作空间中的任何事件 | [`leapmux events`](#follow-events) |

以下示例在 LeapMux 的标签页中运行。在您自己的终端中，请先[选择新标签页的打开位置](/docs/cli/cli-guide/#where-a-new-tab-opens)。将 `npm test` 替换为您的项目所用的命令。

## 向智能体提问并等待回复 {#ask-an-agent-and-wait-for-the-reply}

1. 启动一个智能体，并保存其 ID：

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. 发送消息并等待：

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

如果发送消息时智能体已在工作，消息会在队列中等待，直到正在运行的轮次结束。命令会输出智能体的最后一条回复。使用 `--all` 时，会输出所有回复。请始终指定 `--timeout`，否则命令会无限期等待。

脚本可以根据退出码判断发生了什么：

| 退出码 | 发生的情况 | 处理方法 |
| --- | --- | --- |
| 0 | 智能体完成了轮次，回复已写入标准输出。 | 继续执行。 |
| 5 | 智能体已经在等待回答，因此命令没有发送您的消息。 | 回答智能体，然后再次发送消息。 |
| 6 | 等待超时、智能体向您提问，或其轮次失败。 | 不要再次发送消息。查看 `leapmux agent requests "$A"` 和 `leapmux agent messages "$A"`。 |

`leapmux agent open --wait "Run npm test."` 可以用一条命令完成这两个步骤。使用 `-q` 时，它会在等待结束后输出智能体的 ID，而不是回复。

### 以 JSON 格式获取回复 {#get-the-reply-as-json}

脚本无法依赖自由格式的文本。向命令提供一个 [JSON Schema](https://json-schema.org/)，它就只接受与之匹配的回复：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

如果回复不匹配，命令会将错误发送给智能体，并等待新的回复，最多两次。`--schema-retries` 可以更改这一次数，最多为 10。如果没有匹配的回复，命令以退出码 6 退出。

`$LEAPMUX_DIR` 是[用于存放此类文件的文件夹](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir)，由 LeapMux 在每个标签页中设置。

## 等待多个智能体 {#wait-for-several-agents}

启动智能体并为它们布置任务，然后等待第一个需要您处理的智能体：

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

查看每个包含 `true` 的行中的 **REASON**：

- **`idle`：**\ 智能体已完成工作。使用 `leapmux agent messages <agent>` 读取其回复，下次等待时不再包含它。
- **`request`** 或 **`waiting_for_user`：**\ 智能体向您提问。使用 `leapmux agent requests <agent>` 显示问题。使用 `leapmux agent approve`、`leapmux agent deny` 或 `leapmux agent answer` 作出回应，然后再次等待。在您回应之前，下一次等待会因同一个请求而立即结束。

如果不使用 `--any`，命令会一直等待，直到每个智能体都进入上述状态之一。如需只等待某一种状态，请添加 `--until`，例如 `--until idle`。[`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) 列出了各种状态。

在智能体标签页中，`leapmux agent wait children` 会等待由该智能体启动的所有智能体。智能体无法等待自己。

## 等待终端 {#wait-for-a-terminal}

如果您想观察程序的运行情况，或者程序需要终端屏幕，请使用终端标签页。先打开一个终端：

```sh
T=$(leapmux terminal open -q)
```

对于以下每种等待，如果 `--timeout` 先到期，命令会以退出码 6 退出。

### 等待一行文本 {#wait-for-a-line-of-text}

以下命令启动一个开发服务器，并在某一行包含 `Local:` 时结束。服务器会继续运行：

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

等待时只检查您的命令之后产生的输出，并跳过终端之前显示的文本以及命令行本身。因此，可以再次运行相同的命令，或者让每条命令都以相同的标记（例如 `echo DONE`）结尾。`--regex` 接受正则表达式，例如 `'^Local:'`。

如果终端中仍有另一个程序在运行，它的输出也会包含在检查范围内。

如果还要检查终端已经显示的文本，请使用 `leapmux terminal wait "$T" --text 'Local:'`。

### 等待程序结束 {#wait-for-the-end-of-a-program}

命令必须使用 `exit` 结束 shell。随后，等待命令会输出程序的退出码：

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

只要 shell 已结束，`terminal wait` 本身的退出码就是 0，即使测试失败也是如此。因此，脚本必须检查 `$CODE`。如果不需要标签页，请使用 [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program)，它会返回程序的退出码。

### 等待屏幕发生变化 {#wait-until-the-screen-changes}

对于通过单个按键控制的程序，请使用这种方式。以下示例输入 `h`，许多开发服务器会因此显示帮助信息。偏移量可以确保不会遗漏在等待开始之前出现的输出：

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## 跟踪事件 {#follow-events}

`leapmux events` 会为发生的每件事输出一行：标签页打开、智能体结束轮次或提问、终端中的程序结束。它会一直运行，直到您按下 `Ctrl+C`。

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` 按名称选择事件，或选择一类事件，例如 `agent`、`terminal` 或 `automation`（`automation.created`、`automation.run_started`、`automation.run_ended`、`automation.check_failed`、`automation.condition_failed`）。[`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) 列出了所有事件。
- `--workspace` 将事件限制在一个工作空间内，也可以指定已归档的工作空间。`--tab` 将事件限制在一个标签页内。
- `--limit 1` 会在出现第一个由 `--kind` 选择的事件后结束命令，`--timeout` 则会在一段时间后结束命令。
- `--json` 为每个事件输出一行 JSON。各个字段位于 `.data` 中，例如 `.data.kind`、`.data.tab_id` 和 `.data.summary`。
- 名称类似 `stream.ready` 或 `stream.gap` 的事件报告连接本身的情况。使用 `--kind` 时，它们会写入标准错误，因此脚本只会读取它所选择的事件。

`leapmux events` 只显示变化。如需读取当前状态，请使用 `leapmux tree` 或 `leapmux agent list`。

### 中断后继续 {#continue-after-an-interruption}

使用 `--checkpoint` 时，命令会将其位置保存到文件中。下次使用同一个文件和相同的 `--kind` 运行时，会从该位置开始，并输出期间发生的事件：

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- 添加 `--snapshot` 后，命令会输出错过的事件，然后退出。这适用于定时运行的脚本。
- LeapMux 会将智能体和终端的事件保留 7 天，每个标签页最多保留 4,096 个。如果脚本停止的时间更长，可能会丢失事件。此时，命令会报告 `stream.gap`。
- 如果脚本在命令保存位置时停止，同一个事件可能会出现两次。两次的 `journal_id`、`tab_stream_id` 和 `sequence` 字段相同。

## 安全地重复运行命令 {#repeat-a-command-safely}

如果命令执行期间连接中断，您无法得知智能体是否收到了消息。使用 `--request-id`，就可以再次运行相同的命令。LeapMux 会返回第一次运行的结果，不会重复发送任何内容：

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

这适用于 `agent send`、`agent open`、`agent fork` 和 `terminal run`。需要遵守以下三条规则：

- 每条新消息都使用新的 ID。如果使用相同的 ID 发送不同的文本，命令会失败，并报告 `conflict` 错误。
- 命令以退出码 7 失败时，请重复运行。这表示 Hub 或机器当时不可用，再次尝试可能会成功。
- 对于使用 `--at` 定时发送的消息，请指定绝对时间，例如 `2026-12-24T09:00:00Z`。`+10m` 这样的相对时间在每次运行时都不同。

如果不使用 `--request-id`，LeapMux 会自行选择一个 ID，并在错误消息中输出。`leapmux agent request-status <agent> <request-id>` 显示某条消息的处理情况。

## 如果出现问题 {#if-something-goes-wrong}

### 智能体可能没有启动 {#an-agent-possibly-did-not-start}

如果在 `agent open` 或 `agent fork` 运行期间连接中断，消息中会显示一条用于检查启动情况的命令：

1. 运行消息中的命令 `leapmux agent launch-status …`。
2. 如果输出 `ready`，表示智能体已存在。如果输出 `pending`，表示智能体仍在启动。如果输出 `refused`，表示智能体没有启动，输出中会给出原因。
3. 如果输出 `unknown`，表示该机器目前还没有该请求的记录，但请求仍可能到达。运行消息中的重试命令。它使用相同的请求 ID，因此不会启动第二个智能体。

如果您使用了 `--file`、`--attach`、`--output-schema` 或标准输入，消息中不会显示重试命令。在这种情况下，请稍后再次检查状态。

### 等待立即结束 {#the-wait-ends-at-once}

- **`leapmux agent wait`：**\ 某个智能体已经符合条件。例如，它仍在等待您回答某个问题。
- **`leapmux terminal wait` 的 `--text`：**\ 屏幕上已经显示该文本。如需只等待新命令的输出，请使用 [`leapmux terminal run --wait`](#wait-for-a-line-of-text) 启动该命令。

## 相关页面 {#related}

- [标签页内的命令](/docs/cli/inside-a-tab/)：通知用户，并在标签页上显示进度。
- [CLI 参考](/docs/reference/cli-reference/#exit-codes)：所有退出码及其处理方法。
- [通过 CI 运行智能体](/docs/guides/run-in-ci/)：一个完整的作业。
