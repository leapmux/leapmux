---
title: "共享記憶與角色"
description: "讓不同廠商的代理程式使用同一份記憶：儲存事實、審查代理程式的變更、為代理程式指定角色，並匯入您現有的筆記。"
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

共享記憶包含事實與指示，LeapMux 中的所有代理程式都會讀取，不論來自哪家廠商。本頁說明如何啟用共享記憶、如何使用其中的條目，以及 LeapMux 將這些內容儲存在哪裡。

一個**條目**就是一項事實，例如「測試資料庫需要使用連接埠 5433」。大多數條目由代理程式儲存，您也可以自行新增。**指示**則是由您核准或撰寫的規則，例如「絕不可推送至 main」。

## 啟用共享記憶 {#turn-the-shared-memory-on}

新帳號的共享記憶預設為停用。

1. 開啟 **Preferences → Memory**。
2. 啟用 **Shared memory**。

開關的說明文字會指出有哪些變化：

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days.（LeapMux 啟動的代理程式會共用一份記憶。啟用期間，在 LeapMux 中啟動的 Claude Code、Codex 與 Muse Code 不會使用自身的記憶功能。在 LeapMux 以外，一切維持不變。如果代理程式已在執行，其自身的記憶功能要到下次啟動時才會改變。代理程式所做的高影響變更會顯示在需要您關注的分頁中，且每項變更在 30 天內皆可還原。）

其他代理程式都會保留各自的設定。例如，如果您啟用了 Grok Build 或 Oh My Pi 的記憶功能，該功能在 LeapMux 中也會維持啟用。

如果您之後停用共享記憶，LeapMux 會保留條目。

{{< screenshot src="memory-preferences" alt="Memory 區段，包含 Shared memory 開關、匯入功能，以及保存共享記憶的機器" caption="Preferences → Memory" >}}

## 查看與變更條目 {#read-and-change-the-entries}

開啟 **Workspaces** 旁的 **`⋯`** 選單，然後選擇 **Memory…**。您也可以在[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中選擇 **Open Memory**。

{{< screenshot src="memory" alt="左側是共享記憶的各個層級，右側是某個儲存庫的指示與條目" caption="某個儲存庫的條目" >}}

LeapMux 會在分頁中開啟 **Memory**。將此分頁放在聊天或檔案旁，即可對照指示與工作內容。您可以在此分頁中查看條目的歷程記錄、編輯角色或審查匯入內容。各個工作空間可以顯示同一份共享記憶中的不同條目。如果 LeapMux 無法開啟分頁，就會改為開啟對話方塊。

左側的清單會顯示各個層級。**層級**決定哪些代理程式會取得條目：

| 層級 | 會取得條目的代理程式 |
| --- | --- |
| **You** | 每台機器上的所有代理程式 |
| 儲存庫 | 在該儲存庫中工作的所有代理程式，不論位於您的哪一台機器上 |
| 工作空間 | 該工作空間中的所有代理程式 |
| 角色 | 具有該[角色](#give-an-agent-a-role)的所有代理程式 |

如果兩個條目互相矛盾，LeapMux 會告訴代理程式以適用範圍較小的條目為準，順序為工作空間、角色、儲存庫，最後是 **You**。`AGENTS.md` 的優先順序高於沒有 **Confirmed** 標記的條目。

層級只用於整理共享記憶，不會隔離您的代理程式：可以執行命令的代理程式，也能讀取與變更其他儲存庫的條目。每項變更在 {{< duration account-store-retention >}}內都可以復原。

- **Add Entry** 會在您目前查看的層級中新增條目。
- **Edit** 會變更條目。變更後，**Confirmed** 標記表示您已核准其文字。文字欄位的操作方式與聊天的 composer 相同，但在此處按 `Enter` 一律會換行。若要儲存，請按 `⌘Enter` / `Ctrl+Enter`。
- **Move To** 會將條目移至其他層級。選取多個條目，即可一起移動。
- **Undo** 會復原條目的上次變更，適用於有 **New** 標記的條目。這項變更是代理程式在您上次查看共享記憶之後進行的。
- **History…** 會顯示先前的版本，以及每個版本由誰撰寫。
- 清單結尾的 **Deleted** 包含您可以還原的條目。

LeapMux 會將已刪除的條目與先前的版本保留 {{< duration account-store-retention >}}。一個層級最多可包含 500 個條目，一個條目的文字最多為 4,096 個位元組。

如果條目較長，其他代理程式通常只會看到標題與第一句話，因此請在這兩處都寫明重要事實。其他代理程式也會看到條目上次撰寫或確認的日期。如果條目是代理程式在某個分支上撰寫的，在該分支合併之前，其他代理程式也會看到該分支的名稱。匯入的筆記會保留其在原程式中的撰寫日期。

執行中的代理程式會在下一次收到輸入時，一併取得變更。代理程式目前已取得的內容，會顯示在其 [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) 的 **Memory** 列中。

## 審查代理程式的變更 {#review-what-agents-change}

代理程式對共享記憶、角色、指示、共享記憶設定與啟動預設值所做的變更都會立即生效，較早的版本則會在 {{< duration account-store-retention >}}內保持可還原狀態。只要 LeapMux 辨識出文字含有密碼、權杖（token）或金鑰，一律會拒絕該文字，並移除不可見字元，讓您與代理程式讀到相同的文字。

在 **Repository** 或 **Workspace** 層級中，一般的未確認條目會在 **Memory…** 中顯示 **New** 標記與一鍵 **Undo** 按鈕。高影響變更則會在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片：

- **角色、指示、共享記憶設定與啟動預設值：**\ 代理程式的每一次建立、編輯或刪除都會顯示卡片，即使在共享記憶已停用時也是如此。
- **高影響條目：**\ 代理程式對 **You** 條目、**Role** 條目、**Confirmed** 條目的每一次變更，將條目移至 **You** 或 **Role**，已刪除分支的整理刪除或移動，或是對已有使用中卡片的條目所做的任何後續變更。

{{< screenshot src="memory-question" alt="Tabs That Need You 中的 New Entry: Token rotation 審查卡片，包含 Review…、Snooze、Dismiss 與 Delete 按鈕" caption="高影響的代理程式變更會在 Tabs That Need You 中顯示審查卡片。" >}}

[需要您處理的分頁](/docs/workspace/attention/)中的每張卡片，都能讓您在不中斷代理程式的情況下進行處理：

- **Review…** 會開啟對話方塊，顯示目前狀態、自版本 1 以來的累計變更，以及每個較早的版本與各自的 **Restore** 按鈕。按一下 **Show Source** 可查看指示的 Markdown 原始碼。按一下 **Acknowledge** 可保留目前狀態並清除卡片。
- **Restore**（若有兩個以上較早的版本，則顯示 **Restore…**）會將目標還原為較早的版本。還原 **Deleted Role** 會一併還原該角色與隨之刪除的所有條目（會略過您先前已還原或移至其他位置的條目）。
- **Delete** 會移除新建的條目或角色。如果新角色已有條目或後續編輯，**Delete** 會先開啟審查對話方塊，避免在未察覺的情況下遺失內容。
- **Snooze** 會將卡片隱藏 30 分鐘、2 小時或直到明天 9:00，而 **×**（Dismiss）則會清除卡片並保留目前狀態。只有您能清除或延後卡片、連結儲存庫或匯入筆記。

{{< screenshot src="role-approval-dialog" alt="已變更的 Reviewer 角色審查對話方塊，顯示 Bypass 警告、目前的角色欄位、Changes since version 1、附有各版本 Restore 按鈕的 Earlier versions，以及 Acknowledge。" caption="在 Review… 中檢視已變更的角色時，會顯示 Bypass 警告、累計差異與各版本的 Restore。" >}}

在命令列中，執行 `leapmux memory notices` 可列出使用中的審查卡片，執行 `leapmux memory notices <notice>` 可查看差異與較早的版本，執行 `leapmux memory revert <notice>` 或 `leapmux role restore <role>` 可還原較早的版本，執行 `leapmux role list --deleted` 可查看可還原的已刪除角色，執行 `leapmux memory dismiss <notice>` 或 `leapmux memory snooze <notice>` 則可清除或延後卡片。

## 為代理程式指定角色 {#give-an-agent-a-role}

角色是您只需定義一次的職務，例如「Reviewer」（審查者）。角色包含指示、選用的 **When to use it** 說明，以及 **Starts with** 下方依序排列的代理程式清單。角色的指示與條目會提供給具有該角色的所有代理程式。

1. 開啟共享記憶，然後在左側的清單中選擇 **New Role…**。
2. 輸入 **Name**、選用的 **When to use it** 說明與 **Instructions**。
3. 在 **Starts with** 下方選擇程式、模型、推理強度與權限，或將某個選項維持為 **Not set**，讓啟動器使用您的[啟動預設值](/docs/agents/permissions/#launch-defaults)或啟動器自己上次的選擇。
4. 在啟動器中，按一下訊息輸入框上方的 **No Role**，然後選擇角色。

{{< screenshot src="role-dialog" alt="Edit Role 表單，其中包含 Name、When to use it、Instructions，以及 Starts with 下方的代理程式" caption="Edit Role：名稱、使用時機、指示，以及 Starts with 下方依序排列的代理程式清單" >}}

啟動器會自動填入角色的選項。若要為執行中的代理程式更換角色，請在其分頁上按一下滑鼠右鍵，然後選擇 **Role**。代理程式會在下一次收到輸入時取得新的指示，但會保留原本的程式與模型。

即使共享記憶已停用，角色仍可使用。此時，具有該角色的代理程式會取得指示，但不會取得條目。所有代理程式仍可使用命令讀取全部角色及其指示，並變更角色、指示、共享記憶設定或啟動預設值；每項變更都會在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片。

如果需要獨立的意見，也可以讓新的代理程式[在不使用工作空間記憶的情況下啟動](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)。

### 為角色設定多個代理程式 {#give-a-role-several-agents}

一個角色最多可在 **Starts with** 下方依優先順序列出 10 個代理程式。

- 按一下 **Add Agent** 可新增一列，並可使用拖曳控點，或 **`⋯`** 選單中的 **Move Up** 與 **Move Down** 調整列的順序。
- 開啟某一列的 **`⋯`** 選單，即可設定 **More Agent Options**、限制哪些 **Machines** 可以執行該代理程式（確切名稱，或含 `*` 與 `?` 的模式），或將 **Systems** 限制為 macOS、Linux 或 Windows。
- 使用角色開啟一個代理程式時，LeapMux 會選取清單中第一個已安裝且允許在該機器上執行的代理程式。在啟動器中開啟角色選單，並選擇 **Agents of** `<role>` 下方的項目，即可選取該角色的其他代理程式。
- 對於帳號角色，如果角色中的每個代理程式都只允許同一台確切指定的機器，啟動器會自動選取該機器。儲存庫角色不會變更已選取的機器。
- [`/leapmux-review` 與 `/leapmux-council`](/docs/cli/agent-skills/) 等 Agent Skills 會讀取 **When to use it**，並可從同一個角色中依序開啟多個就緒的代理程式。

### 在儲存庫中共用角色 {#share-roles-in-a-repository}

將 `.leapmux/conf/roles.yaml` 放在 Git checkout 的最上層，即可與團隊共用角色：

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **讀取哪個資料夾：**\ LeapMux 會在建立新的 worktree 或分支之前，從代理程式的工作資料夾讀取 `.leapmux/conf/roles.yaml`。Git 以外的資料夾與 Scratch 資料夾沒有儲存庫角色。
- **兩處都有同名角色：**\ 如果您的帳號中也有同名角色（不區分大小寫），以名稱指定角色時會優先使用您帳號中的角色。兩個角色都會出現在清單中，使用完整 ID `id:repository:<name>` 即可選取儲存庫角色。
- **沒有獨立的共享記憶：**\ 儲存庫角色沒有角色層級的共享記憶。請改用 `--level repository` 儲存專案的事實。
- **變更會套用於新的代理程式：**\ 執行中的代理程式會保留啟動時取得的指示。編輯 `.leapmux/conf/roles.yaml` 後，變更會套用於新的代理程式，以及重新指定該角色的代理程式。
- **檔案限制與錯誤：**\ 該檔案必須是一般檔案，且大小最多為 256 KB。語法或結構描述（schema）錯誤會顯示發生錯誤的行號，且不會隱藏您帳號中的角色。

儲存庫角色可以不經額外確認就設定 **Bypass permissions**。使用不受信任儲存庫中的角色之前，請先參閱[並非由您撰寫的內容](/docs/security/trust-model/#content-that-you-did-not-write)。

## 匯入您現有的筆記 {#import-the-notes-that-you-have}

許多代理程式都會保留自己的筆記。只有在您匯入這些筆記之後，其他代理程式才看得到。

1. 在 **Memory** 或 **Preferences → Memory** 中按一下 **Import Memories…**。
2. 選擇機器與程式。
3. 選取筆記，為每則筆記選擇層級，然後按一下 **Import**。

LeapMux 絕不會變更或刪除這些程式的檔案。再次匯入時，LeapMux 會辨識出您先前已匯入的筆記。

| 程式 | 筆記的存放位置 |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` 與 `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`，以及儲存庫中的 `.agents/memory/` |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | 其 `memories` 資料夾中的 `learned.md` |
| Command Code | `~/.commandcode/taste/`，以及儲存庫中的 `.commandcode/taste/` |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux 無法匯入 GitHub Copilot 的筆記，因為此程式將筆記保存在 GitHub 上。

## 定期整理 {#tidy-up-regularly}

隨著共享記憶不斷累積，您可以設定一個自動化，用來審查條目、合併重複項目、對照儲存庫檢查過時的事實，並標記已過期的條目。

1. 開啟共享記憶（**Workspaces** 旁的 **`⋯`** → **Memory…**）。
2. 在 **Memory** 的側邊欄中按一下 **Tidy Up Regularly…**。**New Automation** 表單隨即開啟，並已預先填入整理排程、指示與權限。
3. 選擇機器、代理程式與排程，然後按一下 **Create Automation**。

若要從命令列建立此自動化，請執行 `leapmux memory tidy`（加上 `--dry-run` 可先預覽）。

整理共享記憶的自動化的運作方式如下：

- **只有在變更夠多時才執行：**\ 在排程執行前，LeapMux 會檢查自上次整理以來是否至少有 10 個條目發生變更。如果變更的條目少於 10 個，就不會啟動執行。
- **會顯示審查卡片的項目：**\ 整理代理程式可以直接編輯或刪除未確認的條目；至於已確認的條目、使用者層級的條目、角色層級的條目，或與已刪除分支相關聯的條目，其變更會立即生效並在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片，讓您在 {{< duration account-store-retention >}}內審查或還原。
- **費用：**\ 每次執行都會使用您的訂閱方案或 API 金鑰啟動一個程式開發代理程式工作階段，並跨儲存庫讀取內容以驗證事實。
- **跨儲存庫可見範圍：**\ 單一整理代理程式能看到該機器上您所有儲存庫的共享記憶，因此該代理程式可以將某個儲存庫的事實移至另一個儲存庫。
- **暫停或隨需執行：**\ 開啟側邊欄中該自動化工作空間的 **`⋯`** 選單，即可選擇 **Pause** 或 **Run Now**；也可以從命令列執行 `leapmux automation pause <automation>` 或 `leapmux automation run <automation>`。

## 將條目寫入 AGENTS.md {#write-entries-into-agentsmd}

如果您的團隊與 LeapMux 以外的代理程式也需要某項事實，請將其移至 `AGENTS.md`。

1. 在共享記憶中開啟該儲存庫，然後按一下 **Incorporate into AGENTS.md…**。啟動器隨即開啟，並帶入這項工作與新的 worktree。
2. 選擇代理程式，然後按一下 **Send**。代理程式會在自己的分支上，將仍然正確的條目寫入該檔案。
3. 審查該分支，然後合併。

當預設分支包含條目的文字時，LeapMux 就會刪除該條目。如果這項工作不是由您，而是由代理程式發起的，LeapMux 會先針對每個有 **Confirmed** 標記的條目詢問您。在 {{< duration account-store-retention >}}內，您仍然可以在 **Deleted** 下找到已刪除的條目。

## 共享記憶與標題的儲存位置 {#where-leapmux-keeps-the-memory-and-the-titles}

您的每台機器都會保存完整的共享記憶與您所有工作空間的標題，並以可直接讀取的文字存放在其 Worker 的 `worker.db` 檔案中。Hub 只負責將變更從一台機器傳遞至其他機器，而且無法讀取傳遞的內容。若要了解這項保護的範圍，請參閱[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

- **必須有一台機器在線上。**\ 否則，應用程式只會顯示最後已知的標題與條目，您也無法變更這些內容。
- **新的機器**會從另一台在線上的機器取得副本。在取得副本之前，只能儲存新的條目與新工作空間的標題。如果您的其他機器已不存在，請在 LeapMux 中[移除這些機器](/docs/machines/workers/#remove-a-machine)。之後，新的機器會以現有的內容繼續運作。
- **曾經離線的機器**會在恢復連線後取得變更。如果離線超過 {{< duration account-store-retention >}}，則會取得完整的副本。
- **您移除的機器**會在磁碟上保留其副本，但不會再取得任何變更。如果這是您唯一的機器，您會失去共享記憶與標題，除非您[重新註冊同一台機器](/docs/self-hosting/managing-workers/#remove-a-worker)。

**Preferences → Memory → Where LeapMux keeps it** 會列出這些機器，並指出哪些機器已是最新狀態。

### 保留備份 {#keep-a-backup}

第二台機器就是所有內容的備份。如果您只有一台機器，請不時執行下列其中一項操作：

- **將共享記憶儲存為檔案。**\ 在任何層級的 **`⋯`** 選單中選擇 **Export All…**。該檔案包含條目、指示、角色與已連結的儲存庫，但不包含先前的版本、已刪除的條目與標題。若要重新匯入該檔案，請按一下 **Import Memories…**，然後在程式清單中選擇 **Exported File…**。
- **[備份 Worker](/docs/self-hosting/upgrade-backup-remove/)。**\ 只有 `worker.db` 的副本才會一併包含工作空間的標題。

## 個別代理程式的限制 {#limits-of-single-agents}

- **Command Code** 會取得共享記憶，但只有在使用 **Bypass permissions** 時才能儲存條目。在另一種模式中，Command Code 會拒絕所有需要權限的命令。
- **Codex 與 Muse Code** 在沙盒停用網路時，必須在沙盒以外執行 `leapmux`，因此會徵求同意。除了 Windows 機器以外，LeapMux 本身會[允許單純的 `leapmux memory` 命令](/docs/agents/permissions/#answer-an-approval-prompt)。您會看到其他所有核准要求。
- **代理程式的子代理程式**不會自動取得共享記憶，但 Codex、Antigravity CLI 與 DeepSeek Harness 除外。子代理程式可以使用 `leapmux memory list` 讀取共享記憶。

## 使用命令列 {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

如需所有命令的清單，請參閱[記憶與角色命令](/docs/reference/commands/memory/)。

## 如果發生問題 {#if-something-goes-wrong}

### 兩個儲存庫需要共用條目 {#two-repositories-should-share-their-entries}

LeapMux 會依據遠端（remote）辨識儲存庫。當您變更 checkout 的遠端時，LeapMux 會詢問您是否要保留條目。如果是分叉（fork）或鏡像儲存庫，請在該儲存庫的 **`⋯`** 選單中選擇 **Same Repository As…**。之後，兩個儲存庫的代理程式都會讀取兩者的條目。

### 條目顯示「Not sent yet」（尚未傳送） {#an-entry-shows-not-sent-yet}

這台機器無法連線至 Hub，或仍在等待另一台機器提供共享記憶的副本，因此目前還沒有任何其他機器或代理程式取得該條目。連線恢復或取得副本後，LeapMux 就會傳送該條目。

## 相關頁面 {#related}

- [需要您處理的分頁](/docs/workspace/attention/)：審查代理程式所做的變更並回應它們的提問。
- [啟動代理程式](/docs/agents/start-an-agent/)：選擇程式、模型與角色。
- [封存或刪除工作空間](/docs/workspace/archive-and-delete/)：決定如何處理工作空間的條目。
