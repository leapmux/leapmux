---
title: "需要您處理的分頁"
description: "在任何工作空間中找到等待您的代理程式、直接從側邊欄回應、決定共享記憶的變更，並在回合結束時聽到音效。"
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

LeapMux 會在左側邊欄的 **Workspaces** 標題正下方，列出需要您處理的分頁。本頁說明如何查看此清單、如何從清單回應代理程式，以及如何暫時隱藏項目。

## 查看清單 {#read-the-list}

該清單涵蓋您所有未封存的工作空間，並將最緊急的項目列在最前面：

1. 等待權限、回答或計畫核准的代理程式。
2. 關於[共享記憶](#answer-a-question-about-the-memory)的提問。在這些提問等待回應期間，代理程式會繼續工作。
3. 錯誤，以及已結束的終端機。
4. 已完成的回合，以及終端機中的新活動。回合是代理程式從收到您的訊息到最後一則回覆之間的工作。

按一下項目即可前往其分頁，或按 `⇧⌘A` / `Ctrl+Shift+A` 前往下一個項目。清單最多會顯示 4 個項目。按一下 **Show N More**，即可查看其餘項目。

清單不會顯示目前螢幕上分頁的錯誤或更新，也不會顯示[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)已完成的回合。

按一下 **Workspaces** 旁的鈴鐺，即可隱藏或顯示清單。清單為空時，鈴鐺會消失。

## 回應代理程式 {#answer-an-agent}

要求權限的項目會顯示命令或檔案。按一下 **Allow** 或 **Deny** 即可回應。**Allow** 旁的箭頭會開啟選單，其中的選項會允許該動作，接著變更工作階段的權限模式。如需每個按鈕的說明，請參閱[從側邊欄回應](/docs/agents/permissions/#answer-from-the-sidebar)。

若為提問或計畫，請按一下項目，然後在聊天中回應。

## 回應關於共享記憶的提問 {#answer-a-question-about-the-memory}

在共享記憶的 **Smart** 模式中，代理程式要新增適用於所有代理程式或某個角色的條目，或要變更您已確認的條目時，會先詢問您。項目會顯示新的文字；如果是變更，也會顯示目前的文字。

- **Allow** 會儲存變更，**Deny** 則會拒絕變更。
- **Allow** 旁的箭頭還提供兩個選項。**Edit Before Allowing…** 可讓您先修正文字。**Allow for This Workspace Only** 會將文字儲存給此工作空間的代理程式使用，其他所有代理程式則維持原有的內容。
- 若要了解代理程式詢問的原因，或要在拒絕時附上原因，請按一下該項目。

LeapMux 本身還會詢問另外兩件事：`AGENTS.md` 現在已包含某個已確認的條目時，是否保留該條目，以及儲存庫的遠端（remote）變更後，是否保留該儲存庫的記憶。若要了解如何減少這類提問，請參閱[決定代理程式可以變更的內容](/docs/workspace/shared-memory/#decide-what-agents-may-change)。

## 隱藏或移除項目 {#hide-or-remove-an-item}

- 鬧鐘圖示（**Snooze for 30 Minutes**）會將要求隱藏 30 分鐘。旁邊的箭頭還提供 **2 Hours** 與 **Until Tomorrow at 9:00**。如果分頁中有新的動態，該項目會提早重新出現。代理程式不會察覺要求已延後，仍會等待您的回應。
- **×** 會移除不需要回應的項目。要求或提問會留在清單中，直到有人回應，或代理程式將其取消為止。
- **Clear Done** 會從清單中移除已完成的回合與新活動。您使用 **Snooze** 隱藏的項目仍會重新出現。清單包含超過 4 個項目時，才會出現此按鈕。

## 查看尚未審查的變更 {#see-what-you-did-not-review}

如果有 3 個或更多工作空間包含您尚未[標記為已檢視](/docs/guides/review-a-change/)的變更，**In Progress** 下方會出現通知，顯示您尚未審查的行數。按一下該通知並選擇一個工作空間，即可開啟其中已變更檔案的清單。[已釘選的工作空間](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)不計入。

## 回合結束時播放音效 {#hear-when-a-turn-ends}

當代理程式完成回合、等待您的回應或結束執行時，LeapMux 會播放音效。您可以在 **Preferences → Notifications → Turn-end sound** 中變更音效。如果 **Workspaces** 旁的鈴鐺畫有斜線，表示音效已停用。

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

關於共享記憶的提問有專屬的命令：`leapmux memory requests` 會列出這些提問，`leapmux memory approve <change>`、`deny` 與 `snooze` 則用來回應或隱藏提問。

`leapmux tab list --attention` 也會列出子分頁已完成的回合，這些回合不會顯示在側邊欄中。

## 相關頁面 {#related}

- [權限與核准](/docs/agents/permissions/)：決定代理程式多常詢問您。
- [管理工作空間](/docs/workspace/workspaces/)：在側邊欄中尋找分頁，並依儲存庫將工作空間分組。
- [鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)：使用命令選擇區尋找核准要求、分頁或檔案。
