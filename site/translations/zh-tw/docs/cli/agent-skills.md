---
title: "Agent Skills"
description: "讓您的程式開發代理程式學會使用 LeapMux：將任務拆分給多個代理程式、徵求第二意見、交接工作，以及發布 artifact。說明如何安裝與更新。"
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

有了 Agent Skills，一個代理程式就能在 LeapMux 中完成您手動進行的操作：啟動其他代理程式、等待這些代理程式、回答提問，並整合工作成果。技能是包含指示的文字檔，程式開發代理程式會在需要時讀取。LeapMux 內含 8 個技能。

## 可以提出的要求 {#what-you-can-ask-for}

請先[安裝技能](#install-the-skills)。接著，將如下的訊息傳送給 LeapMux 中的代理程式：

| 目的 | 訊息範例 | 結果 |
| --- | --- | --- |
| 更快完成大型任務 | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | 每個代理程式都有自己的 worktree，並在子分頁中開啟。您的代理程式會審查並測試整合後的結果。 |
| 取得第二意見 | `/leapmux-review --role Reviewer Review the change on this branch against main` | 由一或多個來自[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)或不同模型廠商的代理程式查看變更（傳入 `--role <role>`、`--reviewers 2` 或 `--provider`）。您的代理程式會彙整並檢查回報的每個問題。 |
| 釐清難以判斷的問題 | `/leapmux-council --role Architect Why does this test fail only on Linux?` | 兩個以上的代理程式（您指定的提供者、角色中所有就緒的代理程式且最多 `--members <n>` 個，或不同廠商的候選提供者）同時研究該問題。您的代理程式會將這些答案與程式碼對照比較。 |
| 改由另一個代理程式繼續 | `/leapmux-handoff --provider codex Finish the tests` | 新的代理程式開啟時會附上工作摘要，而您的代理程式會停止。 |
| 保存計畫、報告或設計稿 | `/leapmux-artifacts Write a migration plan` | 結果會以 [artifact](/docs/workspace/artifacts/) 的形式開啟，並保留各個版本。 |
| 依排程或在檢查失敗時執行工作 | `/leapmux-automations Fix CI when main breaks` | 您的代理程式會撰寫 YAML 格式的自動化、測試其檢查命令，並將自動化儲存到 Worker 上。 |
| 了解 LeapMux 或排除其中的問題 | `/leapmux-help Why is my machine offline?` | 您的代理程式會閱讀這份文件，並進行不會變更任何內容的檢查。 |

多個代理程式協同工作時，每個代理程式都可以在[自己的分頁標題旁顯示狀態](/docs/cli/inside-a-tab/#tell-the-user-what-happens)，說明目前正在執行的工作。內建技能會在每個回合結束時清除這些暫時顯示的狀態。負責協調的代理程式在分頁上顯示的數字只反映目前階段的進度。例如，`2/3 reviews` 表示 3 個負責審查的代理程式中，已有 2 個提交報告。負責協調的代理程式還需要檢查報告中指出的問題。

第八個技能 `leapmux` 說明 `leapmux` 命令。其他技能都會使用此技能。當您提出其他要求時，例如「Open a terminal and start the dev server」（開啟終端機並啟動開發伺服器），代理程式也會讀取此技能。

- 如果您的代理程式不認得以 `/` 開頭的訊息，請使用一般的文字：「Use the leapmux-delegate skill to split this task.」（使用 leapmux-delegate 技能拆分這項任務。）
- 由技能啟動的代理程式會遵循您為 **Agents that an agent opens** 設定的[啟動預設值](/docs/agents/permissions/#launch-defaults)（預設為 **Smart** 權限），除非所選取的角色或明確指定的旗標另行設定。
- 如果您既未指定 `--provider` 也未指定 `--role`，`/leapmux-review` 與 `/leapmux-council` 會先查看您各個角色的 **When to use it** 說明，若無符合的角色再改用不同廠商的候選提供者。
- 這些技能會使用 `leapmux` 命令。LeapMux Desktop 的 `.AppImage` 不包含此命令，因此技能在其中無法運作。

如需完整範例，請參閱[平行執行代理程式](/docs/guides/parallel-agents/)與[取得第二意見](/docs/guides/second-opinion-review/)。

## 在自己的技能中顯示里程碑 {#show-milestones-in-your-own-skills}

告訴代理程式這項任務有哪些里程碑。若要了解如何回報里程碑，包括技能呼叫其他技能或等待核准時的做法，請參閱[分頁狀態指南](/skills/leapmux/references/tab-status.md)。即使您從未安裝過技能，CLI 也內含這份指南。

您可以將下列規則加入代理程式的指示檔，例如 `AGENTS.md`。

> 如果操作手冊或任務說明列出了要在分頁上顯示的里程碑，且環境變數 `LEAPMUX_CONTROL_SOCK` 已設定且值不為空，請執行 `leapmux guide tab-status`，並遵循回報里程碑的規則。只有在自己的分頁中執行該任務的代理程式才能回報進度。

接著，在技能或任務說明中列出要讓代理程式回報的里程碑。以下以發布新版本為例。

> 以 `release` 的身分回報進度。進度為 0% 時顯示 `Preparing`。驗證期間顯示 `Verifying`，並根據已完成的檢查項目數，將進度從 20% 逐步調整至 80%。開始發布時顯示 `Publishing`，進度為 80%。只有在發布成功後，才顯示 `Released` 並將進度設為 100%。

代理程式會執行設定狀態的命令。最終結果會一直顯示在分頁上，直到有人取代或清除該筆狀態、分頁關閉，或該分頁所屬的 Worker 停止執行為止。

## 安裝技能 {#install-the-skills}

在 **Preferences → Developer Tools** 中，為每台執行代理程式的機器啟用 **Coding agents** 開關。如需操作步驟，以及如何修復或移除技能的說明，請參閱[設定開發者工具](/docs/cli/developer-tools/)。接著啟動新的代理程式，因為執行中的代理程式不一定會讀取新的技能。

{{< screenshot src="preferences-agent-skills" alt="Preferences 中的 Developer Tools 頁面，顯示一台機器的 Terminal 與 Coding agents 開關" caption="Coding agents 開關會在此機器上安裝所有技能。" >}}

### 只安裝部分技能 {#install-only-some-of-them}

`leapmux skill install` 可以更精確地控制安裝方式：

```sh
# 兩個技能，適用於您的所有專案
leapmux skill install leapmux-review leapmux

# 所有技能，僅適用於目前資料夾中的儲存庫
leapmux skill install --all --scope project

# 在另一台機器上安裝所有技能，並自動更新
leapmux skill install --all --worker name:build-box --auto-sync
```

在下列情況下，LeapMux 會在啟動時更新家目錄中的副本：該機器的 **Coding agents** 開關已啟用，或您是以 `--worker` 與 `--auto-sync` 安裝技能。在其他所有情況下，請在更新 LeapMux 之後再次執行命令；儲存庫中的技能則一律需要如此。`leapmux skill status` 會顯示哪些副本已過時。

### 技能的安裝位置 {#where-the-skills-go}

| `--target` | 資料夾 | 未指定 `--target` 時是否使用 |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | 一律使用 |
| `claude` | `~/.claude/skills`，或 `CLAUDE_CONFIG_DIR` 中的 `skills` | `~/.claude` 存在時使用 |
| `codex` | `~/.codex/skills` | 資料夾存在時使用 |
| `antigravity` | `~/.gemini/config/skills` | 資料夾存在時使用 |
| `hermes` | `~/.hermes/skills`，或 `HERMES_HOME` 中的 `skills` | 資料夾存在時使用 |
| `dir:<path>` | 您在自己的電腦上選擇的資料夾 | 一律不使用 |

使用 `--scope project` 時，資料夾位於儲存庫中，例如 `.agents/skills` 與 `.claude/skills`。提交這些資料夾，即可與您的團隊共用技能。

### 不透過 LeapMux 安裝 {#install-without-leapmux}

`npx skills add leapmux/leapmux` 會從 GitHub 儲存庫安裝技能。這些技能是該儲存庫中的最新版本，可能會說明您的 LeapMux 尚未提供的功能。

## 變更技能 {#change-a-skill}

您可以編輯已安裝的檔案。LeapMux 不會取代您變更過的檔案，因此也不會更新該檔案。

- 若要比較您的副本與原始版本，請執行 `leapmux skill diff leapmux-review`。在應用程式中，請在 **Developer Tools** 中展開該機器的列，然後選取 **View Diff**。
- 若要恢復為原始版本，請在應用程式中選取 **Reset to Bundled**，或執行 `leapmux skill install leapmux-review --force`。應用程式會先為您的副本建立備份。
- 若要移除技能，請執行 `leapmux skill uninstall leapmux-review`。加上 `--dry-run`，即可先查看命令會移除的內容。

## 閱讀技能 {#read-a-skill}

`leapmux skill show leapmux-review` 會在 shell 中輸出技能。`leapmux guide` 會輸出 `leapmux` 技能或其中一個區段。您也可以在這裡閱讀所有技能：

| 技能 | 技能的其他頁面 |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [選擇代理程式](/skills/leapmux/references/choose-agents.md)、[分頁狀態](/skills/leapmux/references/tab-status.md)、[監督代理程式](/skills/leapmux/references/supervise-agents.md)、[Worktree](/skills/leapmux/references/worktree-coordination.md)、[整合成果的檢查](/skills/leapmux/references/integration-verification.md)、[遠端命令](/skills/leapmux/references/remote-execution.md)、[瀏覽器命令](/skills/leapmux/references/browser.md)、[共享記憶](/skills/leapmux/references/memory.md)、[命令詳細資訊](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [格式與限制](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [檢查命令與完整檔案](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [審查用的結構描述（schema）](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [交叉質詢](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## 將這份文件提供給代理程式 {#give-an-agent-these-docs}

沒有這些技能的代理程式可以閱讀 Markdown 格式的文件。[llms.txt](/llms.txt) 列出所有頁面與所有技能。

## 相關頁面 {#related}

- [使用命令列](/docs/cli/cli-guide/)：這些技能所使用的命令。
- [分頁內的命令](/docs/cli/inside-a-tab/)：分頁中的代理程式可以與無法執行的操作。
- [技能命令](/docs/reference/commands/devtools/)：`leapmux skill` 的所有旗標。
