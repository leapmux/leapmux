---
title: "Agent Skills"
description: "让编程智能体学会使用 LeapMux：将任务拆分给多个智能体、听取其他智能体的意见、移交工作，以及发布 artifact。本页还介绍技能的安装与更新。"
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

借助 Agent Skills，一个智能体可以在 LeapMux 中完成您手动进行的操作：启动其他智能体、等待它们、回答它们的问题，并合并它们的工作成果。技能是包含指令的文本文件，编程智能体会在需要时读取它。LeapMux 包含八个技能。

## 可以提出的请求 {#what-you-can-ask-for}

首先[安装技能](#install-the-skills)。然后向 LeapMux 中的智能体发送如下消息：

| 目的 | 发送的消息 | 执行过程 |
| --- | --- | --- |
| 更快地完成大型任务 | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | 每个智能体都有自己的 worktree，并在子标签页中打开。您的智能体会审查并测试合并后的结果。 |
| 听取另一个智能体的意见 | `/leapmux-review --role Reviewer Review the change on this branch against main` | 由来自某个[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)或不同模型厂商的一个或多个智能体查看更改（可传入 `--role <role>`、`--reviewers 2` 或 `--provider`）。您的智能体会汇总并核实报告的每个问题。 |
| 解决疑难问题 | `/leapmux-council --role Architect Why does this test fail only on Linux?` | 两个或多个智能体（您指定的提供方、某个角色中不超过 `--members <n>` 个的全部就绪智能体，或不同厂商的候选智能体）同时分析该问题。您的智能体会对照代码比较它们的回答。 |
| 换用另一个智能体继续工作 | `/leapmux-handoff --provider codex Finish the tests` | 打开一个新的智能体，并附上工作摘要；您的智能体随即停止。 |
| 保存计划、报告或界面原型 | `/leapmux-artifacts Write a migration plan` | 结果以带有版本记录的 [artifact](/docs/workspace/artifacts/) 形式打开。 |
| 按计划或在检查失败时运行任务 | `/leapmux-automations Fix CI when main breaks` | 您的智能体会编写一个 YAML 自动化，测试其检查命令，并将其保存到 Worker 上。 |
| 了解 LeapMux 的功能或修复问题 | `/leapmux-help Why is my machine offline?` | 您的智能体会阅读本文档，并进行不更改任何内容的检查。 |

多个智能体协作时，每个智能体都可以在[自己的标签页标题旁显示状态](/docs/cli/inside-a-tab/#tell-the-user-what-happens)，说明自己正在做什么。内置技能会在每个轮次结束时清除这些临时状态。负责协调的智能体在标签页上显示的计数只反映当前阶段的进度。例如，`2/3 reviews` 表示三个审查智能体中已有两个提交了报告。负责协调的智能体还需要核实报告中指出的问题。

第八个技能 `leapmux` 说明 `leapmux` 命令的用法。其他技能都会用到它。当您提出其他请求时，例如“打开终端并启动开发服务器”，智能体也会读取它。

- 如果您的智能体无法识别以 `/` 开头的消息，请使用普通的语句：“使用 leapmux-delegate 技能拆分这个任务。”
- 由技能启动的智能体会遵循您为 **Agents that an agent opens** 设置的[启动默认值](/docs/agents/permissions/#launch-defaults)（默认为 **Smart** 权限），除非所选角色或明确指定的参数另行设置了它们。
- 当您既未指定 `--provider` 也未指定 `--role` 时，`/leapmux-review` 和 `/leapmux-council` 会先检查您各个角色的 **When to use it** 说明，然后才会回退到不同厂商的候选智能体。
- 这些技能使用 `leapmux` 命令。它们在 LeapMux Desktop 的 `.AppImage` 中无法使用，因为其中不包含该命令。

[并行运行智能体](/docs/guides/parallel-agents/)和[听取另一个智能体的意见](/docs/guides/second-opinion-review/)提供了完整的示例。

## 在自己的技能中显示里程碑 {#show-milestones-in-your-own-skills}

告诉智能体任务有哪些里程碑。[标签页状态指南](/skills/leapmux/references/tab-status.md)说明了如何报告各个里程碑，包括技能调用其他技能或等待审批时的处理方式。即使您从未安装过技能，CLI 也自带这份指南。

可以将以下规则写入智能体的指令文件，例如 `AGENTS.md`。

> 如果操作手册或任务说明指定了要在标签页上显示的里程碑，同时 `LEAPMUX_CONTROL_SOCK` 已设置且非空，请运行 `leapmux guide tab-status` 并遵循里程碑报告规则。只有在自己的标签页中执行该任务的智能体才能报告进度。

然后，在技能或任务说明中为智能体指定里程碑。下面以发布新版本为例。

> 以 `release` 的身份报告进度。进度为 0% 时显示 `Preparing`。验证期间显示 `Verifying`，根据已完成的检查项数将进度从 20% 更新到 80%。开始发布时，进度为 80%，显示 `Publishing`。只有在发布成功后，才将进度设为 100% 并显示 `Released`。

智能体会运行状态命令。最终结果会一直显示在标签页上，直到有人替换或清除该条目、标签页关闭或该标签页所属的 Worker 停止运行。

## 安装技能 {#install-the-skills}

在 **Preferences → Developer Tools** 中，为每台运行智能体的机器开启 **Coding agents** 开关。具体步骤以及修复或移除技能的方法，请参阅[设置开发者工具](/docs/cli/developer-tools/)。然后启动一个新的智能体，因为已经在运行的智能体不一定会读取新的技能。

{{< screenshot src="preferences-agent-skills" alt="Preferences 中的 Developer Tools 页面，其中有一台机器的 Terminal 和 Coding agents 开关" caption="Coding agents 开关会在这台机器上安装所有技能。" >}}

### 只安装部分技能 {#install-only-some-of-them}

`leapmux skill install` 提供更多控制选项：

```sh
# 两个技能，用于您的所有项目
leapmux skill install leapmux-review leapmux

# 所有技能，仅用于当前文件夹中的仓库
leapmux skill install --all --scope project

# 在另一台机器上安装所有技能，并自动更新
leapmux skill install --all --worker name:build-box --auto-sync
```

如果某台机器的 **Coding agents** 开关已开启，或者您使用 `--worker` 和 `--auto-sync` 安装了技能，LeapMux 会在启动时更新主目录中的副本。在所有其他情况下，请在更新 LeapMux 后再次运行该命令；对于仓库中的技能，则始终需要这样做。`leapmux skill status` 会显示哪些副本已过时。

### 技能的安装位置 {#where-the-skills-go}

| `--target` | 文件夹 | 未指定 `--target` 时是否使用 |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | 始终使用 |
| `claude` | `~/.claude/skills`，或 `CLAUDE_CONFIG_DIR` 中的 `skills` | `~/.claude` 存在时使用 |
| `codex` | `~/.codex/skills` | 该文件夹存在时使用 |
| `antigravity` | `~/.gemini/config/skills` | 该文件夹存在时使用 |
| `hermes` | `~/.hermes/skills`，或 `HERMES_HOME` 中的 `skills` | 该文件夹存在时使用 |
| `dir:<path>` | 您在自己的电脑上选择的文件夹 | 从不使用 |

使用 `--scope project` 时，这些文件夹位于仓库中，例如 `.agents/skills` 和 `.claude/skills`。提交这些文件夹，即可与团队共享技能。

### 不通过 LeapMux 安装 {#install-without-leapmux}

`npx skills add leapmux/leapmux` 从 GitHub 仓库安装技能。这些技能是仓库中的最新版本，可能会介绍您的 LeapMux 尚不具备的功能。

## 修改技能 {#change-a-skill}

可以编辑已安装的文件。LeapMux 不会替换您修改过的文件，因此也不会更新它。

- 如需将您的副本与原始版本进行比较，请运行 `leapmux skill diff leapmux-review`。在应用中，打开 **Developer Tools** 中该机器所在的行，然后选择 **View Diff**。
- 如需恢复原始版本，请在应用中选择 **Reset to Bundled**，或运行 `leapmux skill install leapmux-review --force`。应用会先备份您的副本。
- 如需移除技能，请运行 `leapmux skill uninstall leapmux-review`。添加 `--dry-run` 可以先查看该命令会移除哪些内容。

## 查看技能 {#read-a-skill}

`leapmux skill show leapmux-review` 在 shell 中输出一个技能。`leapmux guide` 输出 `leapmux` 技能，或其中的一节。也可以在这里查看所有技能：

| 技能 | 该技能的其他页面 |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [选择智能体](/skills/leapmux/references/choose-agents.md)、[标签页状态](/skills/leapmux/references/tab-status.md)、[监督智能体](/skills/leapmux/references/supervise-agents.md)、[Worktree](/skills/leapmux/references/worktree-coordination.md)、[合并成果的检查](/skills/leapmux/references/integration-verification.md)、[远程命令](/skills/leapmux/references/remote-execution.md)、[浏览器命令](/skills/leapmux/references/browser.md)、[共享记忆](/skills/leapmux/references/memory.md)、[命令详情](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [格式与限制](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [检查命令与完整文件](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [审查的 schema](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [交叉质询](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## 向智能体提供本文档 {#give-an-agent-these-docs}

没有安装技能的智能体可以阅读 Markdown 格式的文档。[llms.txt](/llms.txt) 列出了所有页面和所有技能。

## 相关页面 {#related}

- [使用命令行](/docs/cli/cli-guide/)：技能所使用的命令。
- [标签页内的命令](/docs/cli/inside-a-tab/)：标签页中的智能体可以做什么，不能做什么。
- [技能命令](/docs/reference/commands/devtools/)：`leapmux skill` 的所有标志。
