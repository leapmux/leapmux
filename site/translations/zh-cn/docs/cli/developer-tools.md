---
title: "设置开发者工具"
description: "在应用中或使用 leapmux setup，在您的每台机器上安装 leapmux 命令、shell 自动补全和 Agent Skills，并了解如何修复或移除它们。"
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

开发者工具包括供您自己的终端使用的 `leapmux` 命令，以及供智能体使用的 Agent Skills。本页介绍如何安装、修复和移除它们。LeapMux 会为您在机器上的账户安装这些工具：

| 开关 | 安装的内容 | 位置 |
| --- | --- | --- |
| **Terminal** | `leapmux`、`lmx`，以及用于 Bash、Zsh、Fish、PowerShell、Nushell 和 Elvish 的自动补全 | `~/.local/bin`。在 Windows 上：`%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills`，以及 LeapMux 找到的各个智能体的文件夹，例如 `~/.claude/skills` |

在 macOS 和 Linux 上，LeapMux 以符号链接的形式安装这两个命令。`lmx` 指向同一文件夹中的 `leapmux`。如果 LeapMux Desktop 和 Worker 在同一操作系统账户下运行，两者会共用这两个符号链接。如果两者使用同一构建版本，无论启动哪一个，shell 运行的都是原来那份 `leapmux`。

## 在应用中安装 {#install-them-in-the-app}

每台机器连接时，LeapMux 都会检查该机器上的开发者工具。默认情况下，如果两个开关中有任意一个未开启，或工具需要修复（例如文件缺失或过时），就会显示提示栏。LeapMux 会跳过离线或无法访问的机器。

选择 **Review…**，即可在 **Preferences → Developer Tools** 中查看需要处理的机器。如果 LeapMux Desktop 显示 **Set Up**，点击该按钮即可一步启用这台电脑上缺少的工具。可以[关闭设置提醒](/docs/preferences/settings/#developer-tools)，而不更改工具。

1. 打开 **Preferences → Developer Tools**。列表中显示您的 Worker，即为您运行智能体的机器。LeapMux Desktop 还会显示您正在使用的电脑。
2. 为机器开启 **Terminal**、**Coding agents** 或两者。如果有多台机器，**Turn On Terminal for All** 和 **Turn On Coding Agents for All** 可以为所有机器开启相应的开关。
3. 在该机器上打开一个新的终端窗口，然后运行 `leapmux --version`。

{{< screenshot src="preferences-devtools" alt="Developer Tools 页面，其中一行是 Linux 机器，另一行是 Windows 机器。每一行都有 Terminal 和 Coding agents 开关，Windows 所在的行还显示 1 issue 和 Fix (1) 按钮。" caption="每台机器占一行。当开关已开启且有内容需要修复时，会出现 Fix 按钮。" >}}

- **修复：**\ **Fix** 修复一个开关，**Fix All** 修复所有内容。按钮上的数字表示 LeapMux 将替换多少个文件。LeapMux 会先为每个文件保存一份副本，**Changes** 会列出这些副本。
- **更新：**\ LeapMux Desktop 和每个 Worker 都会在启动时更新各自的工具。如果已开启 **Coding agents**，它们会更新由 LeapMux 管理的技能，并保留您编辑过的副本。如果您以后安装了另一个智能体，请点击 **Fix**，将技能添加到该智能体的文件夹中。
- **移除：**\ 关闭开关。LeapMux 会移除自己的文件，并保留您修改过的文件。
- **Shell 启动：**\ LeapMux 会在 shell 的启动文件中添加一行。如需查看该行，请打开机器所在的行，然后选择 **Show Startup Line**。如果您删除了该行，只有在您选择 **Add It Back** 后，LeapMux 才会重新添加。对于 Fish，LeapMux 会改为添加文件。

## 从 shell 安装 {#install-them-from-a-shell}

`leapmux setup` 可以在运行它的电脑上完成相同的操作。它会显示计划，并在进行更改之前征求您的确认：

```sh
leapmux setup
```

- 添加 `terminal` 或 `agents` 可以只设置其中一项，添加 `--off` 则会将其移除。
- `--dry-run` 只显示计划，`--yes` 会跳过确认。
- `--force` 还会替换您修改过的文件。它会先保存副本。
- `leapmux setup status` 显示哪些项已开启，以及哪些内容需要修复。

如需设置其他 Worker，请使用应用中的开关。也可以在 shell 中使用 `leapmux setup --worker name:build-box`，但这需要通过 `--scope "worker:setup"` 单独登录。该登录会取代您的常规登录，因此完成后请不带 `--scope` 重新登录。

[命令参考](/docs/reference/commands/devtools/)列出了所有标志。如需自行加载自动补全，请使用 `leapmux completion <shell>` 输出的脚本。

## 如果出现问题 {#if-something-goes-wrong}

- **在 Windows 上，Terminal 开关报告存在另一个 `leapmux` 程序：**\ LeapMux 不会替换不是由它安装的程序。请将该程序移到别处，然后重新开启开关。
- **Shell 找不到 `leapmux`：**\ 打开一个新的终端窗口。如果仍然找不到，请在 LeapMux 的终端标签页中运行 `leapmux setup status`。

## 相关页面 {#related}

- [使用命令行](/docs/cli/cli-guide/)：登录并运行第一批命令。
- [Agent Skills](/docs/cli/agent-skills/)：智能体借助技能可以完成的工作。
