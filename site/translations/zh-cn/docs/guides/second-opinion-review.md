---
title: "听取另一个智能体的意见"
description: "在合并更改之前，让另一家公司的智能体进行审查：可以在应用中操作，使用 /leapmux-review 技能，或通过脚本获取经过检查的回复。"
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

智能体审查自己的更改时，往往会再次漏掉同一个错误。本指南介绍如何让第二个智能体使用另一家公司的模型查看更改，并报告其中的问题。

在示例中，Claude Code 做出了更改，由 Codex 进行审查。

## 开始之前 {#before-you-begin}

- 分支上的一项更改，已提交或未提交均可。
- 可以在 LeapMux 中使用的第二个智能体。请参阅[支持的智能体](/agents/)。

## 在应用中 {#in-the-app}

1. 选择做出该更改的智能体的标签页。这样，新的智能体会在同一个文件夹中启动。
2. 点击标签栏中的 **New Agent**。保留 **Use Current State**，让审查智能体看到相同的文件。
3. 在消息输入框下方选择 Codex。
4. 点击 **More Agent Options**（**…**）。在 **Settings** 列表中，打开 **Permissions**，然后选择 **Read Only**。这样，Codex 在更改文件之前会询问您。对于其他智能体，保留会询问您的模式。
5. 输入任务，然后点击 **Send**：

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. 阅读报告，并对照代码检查每个问题。审查智能体也可能出错。
7. 在聊天中选中一条正确的报告，然后点击 **Copy**。将其粘贴到第一个智能体的 composer 中，并要求其更正。
8. 关闭审查智能体的标签页。文件夹和更改都会保留。

## 使用技能 {#with-the-skill}

做出更改的智能体可以自行启动审查智能体。[安装 Agent Skills](/docs/cli/agent-skills/)，然后在该智能体的标签页中发送以下消息：

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

审查智能体会作为子标签页打开。您的智能体会等待它完成，将其报告的每个问题与代码进行对照，并告诉您哪些问题确实存在。

如需并行运行两个来自不同模型厂商的审查智能体，并合并它们发现的问题，请传入 `--reviewers 2`（或重复使用 `--provider`）：

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

如需使用定义了您首选审查智能体和指令的[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，请传入 `--role <role>`（可搭配 `--reviewers <n>` 限制从该角色中打开的就绪智能体数量）：

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## 通过脚本操作 {#from-a-script}

脚本需要的是自己能够读取的回复。使用 `--output-schema` 时，LeapMux 会根据 JSON Schema 检查回复。如果回复不匹配，LeapMux 会再次询问智能体，最多两次。

在更改所在的文件夹中打开 LeapMux 的终端标签页，然后运行以下命令。LeapMux 会在该标签页中设置 `LEAPMUX_DIR`，并让 Git 忽略其下的 `tmp` 文件夹。首先，编写 schema：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

然后启动审查智能体，并等待其回复：

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

该命令会输出 JSON 格式的回复，退出码为 `0`。不指定 `--provider`、`--model`、`--effort` 或 `--permissions` 时，`leapmux agent open` 会使用您的[启动默认值](/docs/agents/permissions/#launch-defaults)。如果等待超时、审查智能体正在等待您的审批，或者没有符合 schema 的回复，则退出码为 `6`。在这种情况下，请查看审查智能体需要什么：

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

回应审查智能体，或者给它更多时间。然后再次请求回复，因为只有在有命令等待回复时，LeapMux 才会检查回复：

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

最后，关闭审查智能体。`--worktree keep` 可以确保保留文件夹和分支：

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` 会输出更多 schema，例如用于审查计划的 schema。

## 后续步骤 {#next-steps}

- [审查更改并发送评论](/docs/guides/review-a-change/)：针对单行发送您自己的评论。
- [通过 CI 运行智能体](/docs/guides/run-in-ci/)：通过 CI 作业运行智能体。
- [Agent Skills](/docs/cli/agent-skills/)：使用 `/leapmux-council` 就一项困难的决策征询多个智能体的意见。
