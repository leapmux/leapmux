---
title: "需要您處理的分頁"
description: "在任何工作空間中找到等待您的代理程式、直接從側邊欄回應、決定共享記憶的變更，並在回合結束時聽到音效。"
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

LeapMux 會在左側邊欄的 **Workspaces** 標題正下方，列出需要您處理的分頁。本頁說明如何查看此清單、如何從清單回應代理程式，以及如何暫時隱藏項目。

## 查看清單 {#read-the-list}

該清單涵蓋您所有未封存的工作空間，並將最緊急的項目列在最前面：

1. 等待權限、回答或計畫核准的代理程式。
2. 關於[共享記憶](#review-changes-to-memory-roles-and-launch-defaults)的提問（已變更的遠端，以及現已收錄於 `AGENTS.md` 的已確認條目）、[自動化警示](/docs/automations/runs/#notifications-and-attention)，以及針對自動化、角色、指示、共享記憶設定、啟動預設值與高影響共享記憶條目的變更後審查卡片。在這些項目等待處理期間，代理程式會繼續工作。
3. 錯誤，以及已結束的終端機。
4. 已完成的回合、設為 **Tell Me** 且已完成的自動化執行，以及終端機中的新活動。回合是代理程式從收到您的訊息到最後一則回覆之間的工作。

按一下項目即可前往其分頁，或按 `⇧⌘A` / `Ctrl+Shift+A` 前往下一個項目。清單最多會顯示 4 個項目。按一下 **Show N More**，即可查看其餘項目。

清單不會顯示目前螢幕上分頁的錯誤或更新。清單也會略過[已靜音與已委派的分頁](/docs/workspace/tabs/#tab-notifications)，除非已委派的子分頁正在等待核准要求或問題的回覆，且其父分頁停止或持續閒置，或是[自動化執行](/docs/automations/runs/#notifications-and-attention)正在等待您的回應。

按一下 **Workspaces** 旁的鈴鐺，即可隱藏或顯示清單。清單為空時，鈴鐺會消失。

## 回應代理程式 {#answer-an-agent}

要求權限的項目會顯示命令或檔案。按一下 **Allow** 或 **Deny** 即可回應。**Allow** 旁的箭頭會開啟選單，其中的選項會允許該動作，接著變更工作階段的權限模式。如需每個按鈕的說明，請參閱[從側邊欄回應](/docs/agents/permissions/#answer-from-the-sidebar)。

如果文字過長而無法在清單中完整顯示，**Allow** 的位置會顯示 **Review…**。如果代理程式要變更檔案，則一律顯示該按鈕。按一下該按鈕會開啟對話方塊，其中顯示完整的文字或變更的內容，您可以在其中允許或拒絕該動作。

若為提問或計畫，請按一下項目，然後在聊天中回應。

## 審查共享記憶、角色與啟動預設值的變更 {#review-changes-to-memory-roles-and-launch-defaults}

當代理程式建立、編輯或刪除角色、編輯指示、變更共享記憶設定、變更[啟動預設值](/docs/agents/permissions/#launch-defaults)，或變更高影響的共享記憶條目（**You**、**Role**、**Confirmed**、移至 **You** 或 **Role**，或已刪除分支的整理變更）時，該變更會立即生效並在此顯示審查卡片，即使在共享記憶已停用時也是如此。這些卡片採用與自動化相同的變更後審查模式：

- **Review…** 會開啟對話方塊，顯示目前狀態、自版本 1 以來的累計變更，以及每個較早的版本與各自的 **Restore** 按鈕。
- **Restore**（若有兩個以上較早的版本，則顯示 **Restore…**）會還原為較早的版本。還原 **Deleted Role** 會一併還原該角色與隨之刪除的所有條目。
- **Delete** 會刪除新建的條目或角色（如果新角色已有條目或後續編輯，會先開啟 **Review…**）。
- **×**（Dismiss）會清除卡片並保留目前狀態；**Snooze** 會將卡片隱藏至指定時間，或直到代理程式再次編輯同一個目標為止。只有您能清除或延後卡片。
- 如果卡片選取了 **Bypass** 或不經詢問就會執行的代理程式，側邊欄與 **Review…** 中都會顯示琥珀色警告。

{{< screenshot src="launch-defaults-approval-dialog" alt="已變更的 Launch defaults 審查對話方塊，顯示 Bypass 警告、New agent tabs、Agents that an agent opens 與 New automations 的目前預設值表格、附有 Restore 的 Earlier versions，以及 Dismiss。" caption="在 Review… 中檢視 Changed Launch Defaults 時，會顯示 Bypass 警告、目前預設值，以及各版本的 Restore。" >}}

啟用共享記憶時，LeapMux 也會在此提出兩個變更前問題：預設分支上的 `AGENTS.md` 現已包含某個已確認的條目時，是否刪除該條目（**Keep** / **Delete**），以及儲存庫的 Git 遠端變更後，是否保留該儲存庫的記憶（**Start Empty** / **Review…**）。請參閱[審查代理程式的變更](/docs/workspace/shared-memory/#review-what-agents-change)。

## 隱藏或移除項目 {#hide-or-remove-an-item}

- 鬧鐘圖示（**Snooze for 30 Minutes**）會將要求隱藏 30 分鐘。旁邊的箭頭還提供 **2 Hours** 與 **Until Tomorrow at 9:00**。如果分頁中有新的動態，該項目會提早重新出現。代理程式不會察覺要求已延後，仍會等待您的回應。
- **×** 會移除不需要回應的項目。要求或提問會留在清單中，直到有人回應，或代理程式將其取消為止。
- **Clear Done** 會從清單中移除已完成的回合與新活動。您使用 **Snooze** 隱藏的項目仍會重新出現。當清單包含超過 4 個項目、至少有一個已完成的回合，且處於已展開狀態，或摺疊的其餘項目只包含已完成的回合時，才會出現此按鈕。

## 查看尚未審查的變更 {#see-what-you-did-not-review}

如果有 3 個或更多工作空間包含您尚未[標記為已檢視](/docs/guides/review-a-change/)的變更，**In Progress** 下方會出現通知，顯示您尚未審查的行數。按一下該通知並選擇一個工作空間，即可開啟其中已變更檔案的清單。[已釘選的工作空間](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不計入。

## 回合結束時播放音效 {#hear-when-a-turn-ends}

當代理程式完成回合、等待您的回應或結束執行時，LeapMux 會播放音效。[已靜音的分頁](/docs/workspace/tabs/#tab-notifications)不會播放音效，已委派的分頁只有在其核准要求或問題需要您回應時，才會播放音效。您可以在 **Preferences → Notifications → Turn-end sound** 中變更音效。如果 **Workspaces** 旁的鈴鐺畫有斜線，表示音效已停用。

只有您最後使用的視窗會播放音效。無論顯示哪個工作空間，每個瀏覽器分頁與每個桌面視窗都各算一個視窗。若要讓某部裝置靜音，請在該裝置上執行下列步驟：

1. 開啟 **Preferences → Notifications**。
2. 按一下 **Turn-end sound** 旁的 **Account default**，然後選擇 **Override on This Device**。如果略過此步驟，您的下一個選擇會套用至您的所有裝置。
3. 選擇 **None**。

## 使用命令列 {#use-the-command-line}

顯示清單、將分頁的項目隱藏 2 小時，或移除該項目：

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

關於共享記憶的審查卡片與提問有專屬的命令：`leapmux memory notices` 會列出使用中的審查卡片，`leapmux memory dismiss <notice>`、`revert <notice>` 與 `snooze <notice>` 用於處理這些卡片，`leapmux role restore <role>` 會還原角色及其已刪除的條目，而 `leapmux memory requests`、`approve`、`deny` 與 `snooze` 則用來處理遠端變更與檔案相符的提問。

`leapmux tab list --attention` 也會列出[已靜音與已委派的分頁](/docs/workspace/tabs/#tab-notifications)，側邊欄的清單則會略過這些分頁。加上 `--json`，即可查看每個分頁的通知模式。

## 相關頁面 {#related}

- [權限與核准](/docs/agents/permissions/)：決定代理程式多常詢問您。
- [管理工作空間](/docs/workspace/workspaces/)：在側邊欄中尋找分頁，並依儲存庫將工作空間分組。
- [鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令選擇區尋找核准要求、分頁或檔案。
