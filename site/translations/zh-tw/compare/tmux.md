---
title: "LeapMux 與 tmux"
description: "從使用程式開發代理程式的角度，比較 LeapMux 與 tmux：具有聊天、差異與 worktree 的 workspace，或單純的終端機，以及各自更適合的使用情境。"
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux` 是終端機多工器，能讓機器上的 shell 持續執行，許多人會在各個窗格中分別執行程式開發代理程式。LeapMux 則是專為程式開發代理程式設計的 workspace，提供各代理程式專屬的聊天、差異檢視與 Git worktree。

本頁關於 `tmux` 的說明，均依據其手冊與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

`tmux` 會顯示每個程式的終端機，但不知道該程式是什麼。此工具可以標示發出響鈴的視窗。如果代理程式透過 OSC 7501 通訊協定回報狀態，開發版還可以顯示 `blocked` 等狀態。

LeapMux 使用每個代理程式的原生通訊協定，因此可以顯示聊天與每次編輯的差異；如果代理程式會提出核准要求，也會一併顯示。LeapMux 知道代理程式是正在工作還是在等待您，並會列出正在等待的代理程式。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

如需日常使用的按鍵與命令，請參閱[日常 tmux 工作對照](/docs/getting-started/migrating/#your-daily-tmux-tasks)。

## 適合選擇 tmux 的情況 {#choose-tmux-when}

- 您需要幾乎每台 Unix 機器都能安裝的小型工具，而且不需要應用程式或網頁。
- 您透過 SSH 在終端機中工作，不需要其他任何功能。
- 您只執行一兩個代理程式，且其本身的終端機介面已經足夠。
- 您需要多年來一直穩定的工具。LeapMux 目前仍為預先發行版。
- 您需要寬鬆的開放原始碼授權。`tmux` 採用 ISC 授權，LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 您執行多個代理程式，難以掌握哪一個正在等待您。
- 您希望 LeapMux 為每個代理程式建立 Git worktree，並在刪除未提交的工作成果之前警告您。
- 您希望以相同的介面檢視所有代理程式的差異，並引用差異中的特定行傳送給代理程式。
- 代理程式在位於 NAT 後方的機器上執行，而您不希望開放 SSH 連接埠。
- 您希望從瀏覽器存取代理程式，在手機上也能存取。
- 您希望指令碼能等待代理程式，並以 JSON 格式讀取其回覆，而不是從畫面讀取。

## 同時使用兩者 {#use-both}

您可以在 LeapMux 的終端機分頁中啟動 `tmux`，因為該分頁是完整的終端機。將 `tmux` 工作階段用於長時間執行的 shell 工作，並以 LeapMux 分頁執行代理程式。

## 從 tmux 移轉 {#move-from-tmux}

如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。您可以繼續先前在 `tmux` 中與代理程式開始的對話。
