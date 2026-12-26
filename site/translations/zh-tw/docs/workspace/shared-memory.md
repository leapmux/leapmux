---
title: "共享記憶與角色"
description: "讓不同廠商的代理程式使用同一份記憶：儲存事實、決定代理程式可以新增哪些內容、為代理程式指定角色，並匯入您現有的筆記。"
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

共享記憶包含事實與指示，LeapMux 中的所有代理程式都會讀取，不論來自哪家廠商。本頁說明如何啟用共享記憶、如何使用其中的條目，以及 LeapMux 將這些內容儲存在哪裡。

一個**條目**就是一項事實，例如「測試資料庫需要使用連接埠 5433」。大多數條目由代理程式儲存，您也可以自行新增。**指示**則是只有您能撰寫的規則，例如「絕不可推送至 main」。

## 啟用共享記憶 {#turn-the-shared-memory-on}

新帳號的共享記憶預設為停用。

1. 開啟 **Preferences → Memory**。
2. 啟用 **Shared memory**。

開關的說明文字會指出有哪些變化：

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start.（LeapMux 啟動的代理程式會共用一份記憶。啟用期間，在 LeapMux 中啟動的 Claude Code、Codex、GitHub Copilot 與 Muse Code 不會使用自身的記憶功能。在 LeapMux 以外，一切維持不變。如果代理程式已在執行，其自身的記憶功能要到下次啟動時才會改變。）

其他代理程式都會保留各自的設定。例如，如果您啟用了 Grok Build 或 Oh My Pi 的記憶功能，該功能在 LeapMux 中也會維持啟用。

如果您之後停用共享記憶，LeapMux 會保留條目。

{{< screenshot src="memory-preferences" alt="Memory 區段，包含 Shared memory 開關、Smart 與 Bypass 的選項、匯入功能，以及保存共享記憶的機器" caption="Preferences → Memory" >}}

## 查看與變更條目 {#read-and-change-the-entries}

開啟 **Workspaces** 旁的 **`⋯`** 選單，然後選擇 **Memory…**。您也可以在[命令選擇區](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)中選擇 **Open Memory**。

{{< screenshot src="memory" alt="左側是共享記憶的各個層級，右側是某個儲存庫的指示與條目" caption="某個儲存庫的條目" >}}

左側的清單會顯示各個層級。**層級**決定哪些代理程式會取得條目：

| 層級 | 會取得條目的代理程式 |
| --- | --- |
| **You** | 每台機器上的所有代理程式 |
| 儲存庫 | 在該儲存庫中工作的所有代理程式，不論位於您的哪一台機器上 |
| 工作空間 | 該工作空間中的所有代理程式 |
| 角色 | 具有該[角色](#give-an-agent-a-role)的所有代理程式 |

如果兩個條目互相矛盾，LeapMux 會告訴代理程式以適用範圍較小的條目為準，順序為工作空間、角色、儲存庫，最後是 **You**。`AGENTS.md` 的優先順序高於沒有 **Confirmed** 標記的條目。

- **Add Entry** 會在您目前查看的層級中新增條目。
- **Edit** 會變更條目。變更後，**Confirmed** 標記表示您已核准其文字。文字欄位的操作方式與聊天的 composer 相同，但在此處按 `Enter` 一律會換行。若要儲存，請按 `⌘Enter` / `Ctrl+Enter`。
- **Move to** 會將條目移至其他層級。選取多個條目，即可一起移動。
- **Undo** 會復原條目的上次變更，適用於有 **New** 標記的條目。這項變更是代理程式在您上次查看共享記憶之後進行的。
- **History…** 會顯示先前的版本，以及每個版本由誰撰寫。
- 清單結尾的 **Deleted** 包含您可以還原的條目。

LeapMux 會將已刪除的條目與先前的版本保留 {{< duration account-store-retention >}}。一個層級最多可包含 500 個條目，一個條目的文字最多為 4,096 個位元組。

執行中的代理程式會在下一次收到輸入時，一併取得變更。代理程式目前已取得的內容，會顯示在其 [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) 的 **Memory** 列中。

## 決定代理程式可以變更的內容 {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory** 有兩種模式：

- **Smart** 是預設值。代理程式儲存關於儲存庫或工作空間的事實時，不會詢問您。如果條目將提供給所有代理程式或某個角色，或代理程式要變更已確認的條目，則會先詢問您。
- **Bypass** 會讓代理程式不經詢問就儲存、變更與刪除條目。

這項模式完全不會影響代理程式可以執行哪些操作。如需相關說明，請參閱[權限與核准](/docs/agents/permissions/)。在這兩種模式中，只要 LeapMux 辨識出文字含有密碼、權杖（token）或金鑰，就會拒絕該文字。代理程式絕對無法變更指示、角色或這些設定。

{{< screenshot src="memory-question" alt="代理程式想要新增條目時的提問，包含 Deny 與 Allow 按鈕，以及 Allow 旁的選單" caption="代理程式要新增適用於所有代理程式的條目時，會先詢問您。" >}}

提問會出現在[需要您處理的分頁清單](/docs/workspace/attention/)中。代理程式不會停下來等待您的回應，而是繼續工作，並在下一次收到輸入時得知您的回應。

- **Allow** 會儲存條目，並將其標示為已確認。
- 選擇 **Allow** 旁選單中的 **Allow for This Workspace Only**，會將文字儲存為此工作空間的條目。如果代理程式原本想變更某個條目，對此工作空間以外的所有代理程式而言，該條目會維持原狀。此時會出現訊息，說明舊的條目會保留，其中的 **Undo** 按鈕則會刪除新的條目。
- 同一個選單中的 **Edit Before Allowing…** 可讓您先變更文字，再允許。若要將條目儲存到其他層級，請改用命令 `leapmux memory approve <change> --level <level>` 回應。命令 `leapmux memory requests` 會列出等待您決定的變更。
- **Deny** 不會儲存任何內容。若要告訴代理程式原因，請按一下提問本身，然後在對話方塊中輸入原因。

## 為代理程式指定角色 {#give-an-agent-a-role}

角色是您只需定義一次的職務，例如「Reviewer」（審查者）。角色可以為新的代理程式選取程式、模型、推理強度與權限。角色的指示與條目會提供給具有該角色的所有代理程式。

1. 開啟共享記憶，然後在左側的清單中選擇 **New Role…**。
2. 輸入名稱與指示。**Starts with** 下的每個選項都可以維持 **Not set**。此時，啟動器會沿用自己上次的選擇。
3. 在啟動器中，按一下訊息輸入框上方的 **No Role**，然後選擇角色。

啟動器會自動填入角色的選項。若要為執行中的代理程式更換角色，請在其分頁上按一下滑鼠右鍵，然後選擇 **Role**。代理程式會在下一次收到輸入時取得新的指示，但會保留原本的程式與模型。

即使共享記憶已停用，角色仍可使用。此時，具有該角色的代理程式會取得指示，但不會取得條目。所有代理程式仍可使用命令讀取全部角色及其指示，但無法讀取共享記憶中的其他內容。

如果需要獨立的意見，也可以讓新的代理程式[在不使用工作空間記憶的情況下啟動](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)。

## 匯入您現有的筆記 {#import-the-notes-that-you-have}

許多代理程式都會保留自己的筆記。只有在您匯入這些筆記之後，其他代理程式才看得到。

1. 開啟 **Preferences → Memory**，然後按一下 **Import Their Memories…**。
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

## 將條目寫入 AGENTS.md {#write-entries-into-agentsmd}

如果您的團隊與 LeapMux 以外的代理程式也需要某項事實，請將其移至 `AGENTS.md`。

1. 在共享記憶中開啟該儲存庫，然後按一下 **Incorporate into AGENTS.md…**。啟動器隨即開啟，並帶入這項工作與新的 worktree。
2. 選擇代理程式，然後按一下 **Send**。代理程式會在自己的分支上，將仍然正確的條目寫入該檔案。
3. 審查該分支，然後合併。

當預設分支包含條目的文字時，LeapMux 就會刪除該條目。如果這項工作不是由您，而是由代理程式發起的，LeapMux 會先針對每個有 **Confirmed** 標記的條目詢問您，但 **Bypass** 模式除外。在 {{< duration account-store-retention >}}內，您仍然可以在 **Deleted** 下找到已刪除的條目。

## 共享記憶與標題的儲存位置 {#where-leapmux-keeps-the-memory-and-the-titles}

您的每台機器都會保存完整的共享記憶與您所有工作空間的標題，並以可直接讀取的文字存放在其 Worker 的 `worker.db` 檔案中。Hub 只負責將變更從一台機器傳遞至其他機器，而且無法讀取傳遞的內容。若要了解這項保護的範圍，請參閱[信任模型](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

- **必須有一台機器在線上。**\ 否則，應用程式只會顯示最後已知的標題與條目，您也無法變更這些內容。
- **新的機器**會從另一台在線上的機器取得副本。在取得副本之前，只能儲存新的條目與新工作空間的標題。如果您的其他機器已不存在，請在 LeapMux 中[移除這些機器](/docs/machines/workers/#remove-a-machine)。之後，新的機器會以現有的內容繼續運作。
- **曾經離線的機器**會在恢復連線後取得變更。如果離線超過 {{< duration account-store-retention >}}，則會取得完整的副本。
- **您移除的機器**會在磁碟上保留其副本，但不會再取得任何變更。如果這是您唯一的機器，您會失去共享記憶與標題，除非您[重新註冊同一台機器](/docs/self-hosting/managing-workers/#remove-a-worker)。

**Preferences → Memory → Where LeapMux keeps it** 會列出這些機器，並指出哪些機器已是最新狀態。

### 保留備份 {#keep-a-backup}

第二台機器就是所有內容的備份。如果您只有一台機器，請不時執行下列其中一項操作：

- **將共享記憶儲存為檔案。**\ 在任何層級的 **`⋯`** 選單中選擇 **Export All…**。該檔案包含條目、指示、角色與已連結的儲存庫，但不包含先前的版本、已刪除的條目與標題。若要重新匯入該檔案，請按一下 **Import Their Memories…**，然後在程式清單中選擇 **Exported File…**。
- **[備份 Worker](/docs/self-hosting/upgrade-backup-remove/)。**\ 只有 `worker.db` 的副本才會一併包含工作空間的標題。

## 個別代理程式的限制 {#limits-of-single-agents}

- **Command Code** 會取得共享記憶，但只有在使用 **Bypass permissions** 時才能儲存條目。在另一種模式中，Command Code 會拒絕所有需要權限的命令。
- **Codex 與 Muse Code** 在沙盒停用網路時，必須在沙盒以外執行 `leapmux`，因此會徵求同意。除了 Windows 機器以外，LeapMux 本身會[允許單純的 `leapmux memory` 命令](/docs/agents/permissions/#answer-an-approval-prompt)。您會看到其他所有核准要求。
- **代理程式的子代理程式**不會自動取得共享記憶，但 Codex、Antigravity CLI 與 DeepSeek Harness 除外。子代理程式可以使用 `leapmux memory list` 讀取共享記憶。

## 使用命令列 {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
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

- [需要您處理的分頁](/docs/workspace/attention/)：回應代理程式的提問。
- [啟動代理程式](/docs/agents/start-an-agent/)：選擇程式、模型與角色。
- [封存或刪除工作空間](/docs/workspace/archive-and-delete/)：決定如何處理工作空間的條目。
