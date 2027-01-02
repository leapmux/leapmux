---
title: "需要您處理的分頁"
description: "在各個工作空間中找到等待回應的代理程式，在側邊欄回應核准要求，審查變更，並在單一裝置上停用回合結束音效。"
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

左側邊欄的 **Workspaces** 下方會列出正在等待您回應的代理程式。您可以直接在這裡核准命令，不必離開目前的聊天。

{{< screenshot src="attention-list" alt="Workspaces 下方，Refunds 工作空間中的 Check retries 要求執行 go test ./...。Telemetry 工作空間中的 Trace retention 正在等待回應。" caption="按一下 Allow 或 Deny，決定是否允許執行命令。按一下 Trace retention，即可在聊天中回答問題。" >}}

## 查看清單 {#read-the-list}

按一下清單中的分頁即可開啟該分頁，或按 `⌘J` / `Ctrl+J` 跳到清單中的下一個分頁。在 Windows 或 Linux 上，如果焦點在終端機中，請按 `Ctrl+Shift+J`。這個快速鍵會略過沒有對應分頁的項目，例如關於共享記憶的提問。

**Workspaces** 旁的鈴鐺會顯示項目數量。按一下鈴鐺即可隱藏或顯示清單。清單為空時，鈴鐺會消失。

清單涵蓋所有未封存的工作空間，一開始最多顯示 4 個項目。按一下 **Show N More**，即可查看其餘項目。

| 順序 | 顯示的項目 |
| --- | --- |
| 1 | 等待您授予權限、回答問題或核准計畫的代理程式 |
| 2 | [關於共享記憶的提問](#review-changes-to-memory-roles-and-launch-defaults)、[自動化警示](/docs/automations/runs/#notifications-and-attention)，以及代理程式變更內容後顯示的審查卡片 |
| 3 | 錯誤與已結束的終端機 |
| 4 | 已完成的回合、設為 **Tell Me** 且已完成的自動化執行，以及終端機的新輸出 |

一個回合從您傳送訊息開始，到代理程式送出最後一則回覆為止。對於畫面上已顯示的分頁，清單會略過該分頁的錯誤與更新，但仍會顯示需要您回應的要求。

清單通常會略過[已靜音與已委派的分頁](/docs/workspace/tabs/#tab-notifications)。下列兩種情況仍可能需要您回應。

- 已委派的子分頁正在等待核准或答覆，而父分頁已停止或持續閒置。
- [自動化執行](/docs/automations/runs/#notifications-and-attention)正在等待您的回應，即使您已將該分頁設為靜音也一樣。

## 開啟總覽 {#open-overview}

按 `⇧⌘O` / `Ctrl+Shift+O`，在命令選擇區選取 **Toggle Overview**，或在工作空間區段的選單中選取 **Overview**。選取 **Current Workspace** 或 **All Workspaces** 即可變更顯示範圍。

按一下 **Open in Tab**，即可讓總覽與工作內容並排顯示。分頁會保留您選取的顯示範圍與時間區間。

總覽會集中顯示需要您處理的項目、正在工作的代理程式與近期活動摘要。在 **Since you were away (digest)** 中選取 **Last Visit**、**1h**、**24h** 或 **7d**。摘要會統計線上 Worker 的活動，包括已完成的回合、待辦事項、自動化執行與已記錄的用量。

{{< screenshot src="workspace-overview" alt="Overview 中的 Needs attention、Active & working 與 Since you were away (digest) 區段。" >}}

在命令列中，可以使用 `leapmux tree` 查看目前狀態，並使用 `leapmux digest --since 24h` 查看近期活動。

## 回應代理程式 {#answer-an-agent}

先查看分頁標題下方的命令或檔名，再做決定。

- **Allow** 會核准該動作，**Deny** 會拒絕該動作，**Deny & Stop** 則會拒絕該動作並結束回合。
- 按一下 **Allow** 旁的箭頭，即可查看核准選項。選取其中一項，就會核准該動作，並變更此工作階段後續使用的權限模式。
- 如果代理程式要變更檔案，或側邊欄無法完整顯示要求，**Allow** 的位置會顯示 **Review…**。先在對話方塊中查看要求，再做決定。如果 LeapMux 未取得該要求的部分引數，請按一下 **Open Chat**。

若為提問或計畫，請按一下分頁標題，然後在聊天中回應。若要了解各種核准方式的適用範圍，請參閱[從側邊欄回應](/docs/agents/permissions/#answer-from-the-sidebar)。

## 審查共享記憶、角色與啟動預設值的變更 {#review-changes-to-memory-roles-and-launch-defaults}

審查卡片上的變更都已生效。您審查變更時，代理程式可以繼續工作。

代理程式變更角色、指示、共享記憶設定或[啟動預設值](/docs/agents/permissions/#launch-defaults)時，即使共享記憶已停用，也會顯示審查卡片。[共享記憶條目的高影響變更](/docs/workspace/shared-memory/#review-what-agents-change)與[自動化的變更](/docs/automations/runs/#when-an-agent-changes-an-automation)也會顯示審查卡片。

按一下 **Review…**，即可比較目前狀態與版本 1，並查看較早的版本。如果變更後選用的是 **Bypass** 或不經詢問就會執行的代理程式，卡片與對話方塊中都會顯示琥珀色警告。

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults 對話方塊，顯示琥珀色的 Bypass 警告、目前的預設值，以及各個較早版本的 Restore 按鈕" caption="先查看目前的權限，再決定是否還原為較早的版本。" >}}

只有您可以清除或延後審查卡片。無法延後 **Deleted Automation** 卡片。清除自動化的審查卡片也會刪除為該次變更儲存的先前版本。

- 若要保留變更，請按一下卡片上的 **×** 或對話方塊中的 **Dismiss**。
- 若要復原變更，請按一下 **Restore**。如果有多個較早的版本可供還原，請按一下 **Restore…**，然後選擇其中一個版本。還原已刪除的角色時，也會一併還原隨該角色刪除的條目。
- 若要移除新建的條目或角色，請按一下 **Delete**。如果新角色已有條目，或建立後又經過編輯，會先顯示審查對話方塊。

啟用共享記憶後，遇到下列兩種情況之一時，LeapMux 會等您回答問題後才進行變更。

- 如果代理程式發起了將已確認的條目寫入 `AGENTS.md` 或 `CLAUDE.md` 的工作，預設分支包含該條目的文字後，LeapMux 會詢問您如何處理該條目。請為共享記憶中的該條目選擇 **Keep** 或 **Delete**。這兩種操作都不會變更檔案。
- 如果 Git checkout 改為指向另一個遠端儲存庫，請選擇 **Start Empty**，或按一下 **Review…**，先比較兩個儲存庫，再決定是否保留共享記憶。

## 隱藏或移除項目 {#hide-or-remove-an-item}

按一下鬧鐘圖示，即可將要求隱藏 30 分鐘。若要選擇其他時間，請按一下鬧鐘旁的箭頭，然後選擇 **2 Hours** 或 **Until Tomorrow at 9:00**。

{{< screenshot src="attention-snooze" alt="Trace retention 的鬧鐘選單提供 30 Minutes、2 Hours 與 Until Tomorrow at 9:00" caption="延後要求會暫時隱藏該要求。代理程式仍會等待您的回應。" >}}

如果分頁中有新的動態，或代理程式再次編輯同一個項目，已延後的項目可能會提早重新出現。

- 按一下 **×** 即可清除更新。要求會留在清單中，直到有人回應或代理程式取消要求為止。
- 按一下 **Clear Done** 即可移除已完成的回合與終端機的新輸出。已延後的項目仍會重新出現。

當清單中的項目超過 4 個，且其中至少有 1 個已完成的回合或 1 筆終端機的新輸出時，就會顯示 **Clear Done**。如果清單隱藏了其他類型的項目，請先按一下 **Show N More**。

## 查看尚未審查的變更 {#see-what-you-did-not-review}

如果至少有 3 個工作空間包含您尚未[標記為已檢視](/docs/guides/review-a-change/)的變更，**Workspaces** 區段中的通知會顯示尚未審查的行數。按一下通知，然後選擇工作空間，即可查看其中已變更的檔案。[已釘選的工作空間](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不計入。

## 回合結束時播放音效 {#hear-when-a-turn-ends}

當代理程式完成回合、等待回應或結束執行時，LeapMux 可以播放音效。只有您最後使用的瀏覽器分頁或桌面視窗會播放音效，每分鐘最多 1 次。

已靜音的分頁不會播放音效。已委派的分頁只有在核准要求或問題需要您回應時，才會播放音效。若要了解 LeapMux 在哪些其他情況下不會播放音效，請參閱[通知（Notifications）](/docs/preferences/settings/#notifications)。

如果 **Workspaces** 旁的鈴鐺畫有斜線，表示音效已停用。若只想讓一部裝置靜音，請在該裝置上變更設定。

1. 開啟 **Preferences → Notifications**。
2. 按一下 **Turn-end sound** 旁的 **Account default**，然後選擇 **Override on This Device**。如果略過此步驟，就會變更整個帳號的音效設定。
3. 選擇 **None**。

{{< screenshot src="attention-sound" alt="Turn-end sound 旁的 Account default 選單顯示 Use Account Default 與 Override on This Device" caption="先選擇 Override on This Device，再選取 None。" >}}

## 使用命令列 {#use-the-command-line}

列出需要您處理的分頁。這個命令會列出已靜音與已委派的分頁，並略過已延後的分頁。加上 `--json`，即可查看每個分頁的通知模式。

```sh
leapmux tab list --attention
```

將 `<tab>` 替換為分頁 ID。第一個命令會將該分頁從清單中隱藏 2 小時。第二個命令會清除更新。您無法清除仍需回應的要求。

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

請使用下列[命令](/docs/reference/commands/memory/)處理與共享記憶、角色和啟動預設值有關的提問與審查卡片。自動化卡片有[專用命令](/docs/reference/commands/automations/)。

| 工作 | 命令 |
| --- | --- |
| 列出審查卡片 | `leapmux memory notices` |
| 清除卡片或復原變更 | `leapmux memory dismiss <notice>` 或 `leapmux memory revert <notice>` |
| 還原已刪除的角色及其條目 | `leapmux role restore <role>` |
| 列出提問 | `leapmux memory requests` |
| 回答問題 | `leapmux memory approve <change>` 或 `leapmux memory deny <change>` |
| 延後卡片或提問 | `leapmux memory snooze <id>` |

## 相關頁面 {#related}

- [權限與核准](/docs/agents/permissions/)：決定代理程式詢問您的頻率。
- [管理工作空間](/docs/workspace/workspaces/)：在側邊欄中尋找分頁，並依儲存庫將工作空間分組。
- [鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令選擇區尋找核准要求、分頁或檔案。
