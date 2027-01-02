---
title: "使用角色將例行工作自動化"
description: "結合儲存庫角色、啟動預設值、共享記憶與自動化，自動修正失敗的 CI、傳送晨間摘要，並分類處理 Dependabot pull request。"
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

本指南將[儲存庫角色](/docs/workspace/shared-memory/#share-roles-in-a-repository)、[啟動預設值](/docs/agents/permissions/#launch-defaults)、[共享記憶](/docs/workspace/shared-memory/)與[自動化](/docs/automations/)整合成一套用於 Git 儲存庫的例行自動化設定。完成後，您的機器會自動監看 `main` 上的 CI、在平日早晨傳送摘要，並自行分類處理 Dependabot pull request。

## 開始之前 {#before-you-begin}

您需要：

- 一台在線上的機器（Worker），且已安裝並登入至少一個程式開發代理程式。
- 該機器上的一個 Git checkout（例如 `~/src/payments-api`），且已登入 GitHub CLI（`gh`）。
- 已在 **Preferences → Memory** 中啟用[共享記憶](/docs/workspace/shared-memory/#turn-the-shared-memory-on)，讓每次執行共用儲存庫事實與指示。
- 已在 **Preferences → Agents** 中為 **New automations** 設定[啟動預設值](/docs/agents/permissions/#launch-defaults)（預設為 **Smart** 權限）。角色只會覆寫自身設定的欄位，其餘設定由啟動預設值提供。

## 1. 在 `.leapmux/conf/roles.yaml` 中定義可重複使用的角色 {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

在儲存庫最上層建立 `.leapmux/conf/roles.yaml`，讓每個自動化與團隊成員都能共用相同的角色。每個角色都會列出 `when`（讓代理程式與技能知道何時選用該角色）、`instructions`，以及依優先順序排列的 `agents` 備援清單。LeapMux 會啟動清單中第一個已安裝且允許在該機器上執行的代理程式。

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

確認 LeapMux 能正確讀取該檔案且沒有錯誤：

```sh
leapmux role list --dir ~/src/payments-api
```

畫面會顯示 `CI Fixer`、`Reviewer` 與 `Morning Digest`，來源均為 `repository`。

## 2. 撰寫 3 個自動化檔案 {#2-write-three-automation-files}

將每個自動化儲存為 YAML 檔案。請將 `~/src/payments-api` 替換為 Worker 上 checkout 的路徑，並將 `zone` 改為您的 IANA 時區。

在自動化檔案中，`agent.worktree` 會設定 **Create New Worktree** 的 **Branch prefix**。LeapMux 會在每次執行的分支名稱後方加上日期與時間，因此 `worktree: automation/ci` 會建立以 `automation/ci-` 開頭的分支。

### 修正 `main` 上失敗的 CI {#fix-broken-ci-on-main}

這個自動化會每 10 分鐘輪詢一次 `main` 上的 CI。如果 `gh` 失敗，檢查會以 `126` 結束（因此網路中斷絕不會喚醒代理程式）；當 CI 通過，或已有 `automation/ci-*` pull request 正在等待審查時，則以 `0` 結束；當 CI 失敗時，則以 `1` 結束。設定 `notify_when_done: false` 後，正常完成的執行不會出現在側邊欄中，除非代理程式呼叫 `leapmux notify`。

儲存為 `ci-fixer.yaml`：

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

### 平日早晨的儲存庫摘要 {#weekday-morning-repository-digest}

這個自動化會在平日 `09:00` 執行，並搭配最多 15 分鐘的隨機延遲（`random_delay: 15m`）。設定 `notify_when_done: true` 後，摘要準備完成時，已完成的執行就會出現在[需要您處理的分頁](/docs/workspace/attention/)中。

儲存為 `morning-digest.yaml`：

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

### 使用 `only_if` 分類處理 Dependabot pull request {#triage-dependabot-pull-requests-with-only_if}

這個自動化只有在至少有一個開啟中的 Dependabot pull request 時，才會在每天 `09:00` 執行。在 `only_if` 中，結束代碼 `0` 會啟動執行，`1` 會略過執行，而若 `gh` 失敗，`2` 會回報錯誤。

儲存為 `dependabot-triage.yaml`：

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

## 3. 測試、建立並執行自動化 {#3-test-create-and-run-the-automations}

在建立之前，先測試每個檔案。`leapmux automation test --file <path>` 會驗證 YAML、確認角色能正確解析，並在未啟動代理程式的情況下執行每個 `check` 與 `only_if` 命令：

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

確認每個命令都印出預期的結束代碼與輸出。接著在您的 Worker 上建立這些自動化：

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

手動啟動一次執行，不必等待排程即可驗證完整流程：

```sh
leapmux automation run "Morning repository digest"
```

每個自動化都會在左側邊欄中顯示為獨立的工作空間，而這次手動執行會在 **Morning repository digest** 中開啟一個分頁。

## 4. 查看執行與審查代理程式的變更 {#4-inspect-runs-and-review-agent-changes}

- **查看執行：**\ 開啟左側邊欄中自動化工作空間的 **`⋯`** 選單，然後選擇 **Show Runs…**（或執行 `leapmux automation runs "Fix CI on main"`），即可查看每次執行的狀態、執行時間與保留的 worktree，或是使用 **Pause** 暫停，或觸發 **Run Now** 立即執行。
- **審查代理程式對自動化的變更：**\ 如果代理程式建立、編輯或刪除了自動化，[需要您處理的分頁](/docs/workspace/attention/)會顯示 **New Automation**、**Changed Automation** 或 **Deleted Automation**。按一下 **Review…** 即可查看每個變更的欄位，或按一下 **Restore** 還原為較早的版本。
- **審查代理程式對角色與啟動預設值的變更：**\ 當代理程式建立、編輯或刪除帳號角色、編輯指示、切換共享記憶，或變更啟動預設值時，該變更會立即生效，並在 **Tabs That Need You** 中顯示一張卡片。按一下 **Review…** 即可查看累計變更與較早的版本，按一下 **Restore** 即可還原（包括還原隨角色一併刪除的條目），或按一下 **Acknowledge** 保留目前狀態。
- **讓代理程式撰寫新的自動化：**\ 在 **Preferences → Developer Tools** 中安裝 [Agent Skills](/docs/cli/agent-skills/)，接著在任何代理程式分頁中呼叫 `/leapmux-automations`，並描述您需要的排程或檢查。代理程式會撰寫 YAML、使用 `leapmux automation test --file <path>` 測試每個檢查，並為您建立該自動化。

## 後續步驟 {#next-steps}

- [建立自動化](/docs/automations/create-an-automation/)：**New Automation** 表單中的每個選項。
- [檢查與條件](/docs/automations/checks/)：結束代碼、shell 規則與更多經測試的範例。
- [執行、清理與代理程式的變更](/docs/automations/runs/)：保留數量、worktree 清理與資料夾信任。
- [共享記憶與角色](/docs/workspace/shared-memory/)：帳號角色、共享記憶層級與 **Tidy Up Regularly…**。
