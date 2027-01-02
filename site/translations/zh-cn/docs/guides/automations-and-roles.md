---
title: "使用角色自动化定期任务"
description: "结合仓库角色、启动默认值、共享记忆和自动化，自动修复失败的 CI、发送晨间摘要，并分类审查 Dependabot 拉取请求。"
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

本指南将[仓库角色](/docs/workspace/shared-memory/#share-roles-in-a-repository)、[启动默认值](/docs/agents/permissions/#launch-defaults)、[共享记忆](/docs/workspace/shared-memory/)和[自动化](/docs/automations/)组合为一套面向 Git 仓库的定期自动化方案。完成后，您的机器会自动监控 `main` 上的 CI、在每个工作日早上发送摘要，并自动分类审查 Dependabot 拉取请求。

## 开始之前 {#before-you-begin}

您需要：

- 一台在线的机器（Worker），其中已安装并登录至少一个编程智能体。
- 该机器上的一个 Git checkout，例如 `~/src/payments-api`，且 GitHub CLI（`gh`）已登录。
- 在 **Preferences → Memory** 中开启[共享记忆](/docs/workspace/shared-memory/#turn-the-shared-memory-on)，以便各次运行共享仓库的事实和指令。
- 在 **Preferences → Agents** 中为 **New automations** 配置[启动默认值](/docs/agents/permissions/#launch-defaults)（默认为 **Smart** 权限）。角色只会覆盖其自身设置的字段，其余字段由启动默认值提供。

## 1. 在 `.leapmux/conf/roles.yaml` 中定义可复用的角色 {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

在仓库顶层目录中创建 `.leapmux/conf/roles.yaml`，让所有自动化和团队成员共用相同的角色。每个角色都包含 `when`（供智能体和技能判断何时选用它）、`instructions` 以及按顺序排列的 `agents` 备选列表。LeapMux 会启动列表中第一个已安装且允许在该机器上运行的智能体。

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

验证 LeapMux 读取该文件时没有报错：

```sh
leapmux role list --dir ~/src/payments-api
```

输出中会显示来源为 `repository` 的 `CI Fixer`、`Reviewer` 和 `Morning Digest`。

## 2. 编写三个自动化文件 {#2-write-three-automation-files}

将每个自动化保存为一个 YAML 文件。将 `~/src/payments-api` 替换为您的 checkout 在 Worker 上的路径，并将 `zone` 改为您的 IANA 时区。

在自动化文件中，`agent.worktree` 用于设置 **Create New Worktree** 的 **Branch prefix**。LeapMux 会在每次运行的分支名称末尾附加日期和时间，因此 `worktree: automation/ci` 会创建以 `automation/ci-` 开头的分支。

### 修复 `main` 上失败的 CI {#fix-broken-ci-on-main}

此自动化每 10 分钟轮询一次 `main` 上的 CI。如果 `gh` 失败，检查会以退出码 `126` 退出（避免网络中断唤醒智能体）；当 CI 通过，或已有 `automation/ci-*` 拉取请求等待审查时，以退出码 `0` 退出；当 CI 失败时，以退出码 `1` 退出。使用 `notify_when_done: false` 时，安静完成的运行不会出现在侧边栏中，除非智能体调用 `leapmux notify`。

保存为 `ci-fixer.yaml`：

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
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
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### 工作日晨间仓库摘要 {#weekday-morning-repository-digest}

此自动化在工作日的 `09:00` 运行，并附加最长 15 分钟的随机延迟（`random_delay: 15m`）。使用 `notify_when_done: true` 时，摘要生成完毕后，已完成的运行会显示在[需要您处理的标签页](/docs/workspace/attention/)中。

保存为 `morning-digest.yaml`：

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### 使用 `only_if` 分类审查 Dependabot 拉取请求 {#triage-dependabot-pull-requests-with-only_if}

此自动化仅在至少存在一个未关闭的 Dependabot 拉取请求时，于每天 `09:00` 运行。在 `only_if` 中，退出码 `0` 会启动运行，`1` 会跳过本次运行，而在 `gh` 失败时返回 `2` 则会报告错误。

保存为 `dependabot-triage.yaml`：

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. 测试、创建并运行自动化 {#3-test-create-and-run-the-automations}

创建自动化之前，先测试每个文件。`leapmux automation test --file <path>` 会校验 YAML、检查角色是否能正确解析，并在不启动智能体的情况下运行每条 `check` 和 `only_if` 命令：

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

确认每条命令都输出了预期的退出码和内容，然后在 Worker 上创建这些自动化：

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

手动启动一次运行，无需等待定时计划即可验证完整流程：

```sh
leapmux automation run "Morning repository digest"
```

每个自动化都会在左侧边栏中显示为独立的工作空间，这次手动运行会在 **Morning repository digest** 中打开一个标签页。

## 4. 查看运行并审查智能体的更改 {#4-inspect-runs-and-review-agent-changes}

- **查看运行：**\ 打开左侧边栏中自动化工作空间的 **`⋯`** 菜单并选择 **Show Runs…**（或运行 `leapmux automation runs "Fix CI on main"`），即可查看每次运行的状态、耗时和保留的 worktree，也可以点击 **Pause** 或 **Run Now**。
- **审查智能体对自动化的更改：**\ 如果智能体创建、编辑或删除了自动化，[需要您处理的标签页](/docs/workspace/attention/)会显示 **New Automation**、**Changed Automation** 或 **Deleted Automation**。点击 **Review…** 可查看每个发生更改的字段，点击 **Restore** 可还原早期版本。
- **审查智能体对角色和启动默认值的更改：**\ 当智能体创建、编辑或删除账户角色、编辑指令、切换共享记忆开关或更改启动默认值时，更改会立即生效，并在 **Tabs That Need You** 中显示一张卡片。点击 **Review…** 可查看累计更改和早期版本，点击 **Restore** 可还原（包括还原随角色一并删除的条目），或点击 **Acknowledge** 保留当前状态。
- **让智能体编写新的自动化：**\ 在 **Preferences → Developer Tools** 中安装 [Agent Skills](/docs/cli/agent-skills/)，然后在任意智能体标签页中调用 `/leapmux-automations` 并描述所需的定时计划或检查。智能体会编写 YAML、使用 `leapmux automation test --file <path>` 测试每条检查，并为您创建自动化。

## 后续步骤 {#next-steps}

- [创建自动化](/docs/automations/create-an-automation/)：**New Automation** 表单中的所有选项。
- [检查与条件](/docs/automations/checks/)：退出码、shell 规则以及更多经过测试的示例。
- [运行、清理与智能体的更改](/docs/automations/runs/)：保留数量、worktree 清理以及文件夹信任。
- [共享记忆与角色](/docs/workspace/shared-memory/)：账户角色、记忆层级以及 **Tidy Up Regularly…**。
