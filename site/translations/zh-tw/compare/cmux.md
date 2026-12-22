---
title: "LeapMux 與 cmux"
description: "比較 LeapMux 與 cmux（用於終端機、代理程式聊天與瀏覽器分頁的原生 Mac 應用程式）：支援的平台、遠端機器，以及各自更適合的使用情境。"
weight: 4
source_blob: 12ec2ee2a4092b00da7d492600730e42ebed4c97
---

cmux 是原生的 Mac 應用程式，包含終端機、代理程式聊天與 Chromium 瀏覽器分頁。LeapMux 以另一種方式完成類似的工作：LeapMux 是具有網頁介面的伺服器，可在 macOS、Linux 與 Windows 上執行。

本頁介紹的是 cmux NEXT，也就是 cmux.com 作為主要下載項目提供的版本。該版本處於預覽階段，每天都會變更。較舊的版本是 cmux classic，在多個方面有所不同。關於 cmux 的說明，均依據其網站、文件與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

cmux 將所有功能整合到 Mac 上的單一應用程式中。任何代理程式都能在各自的終端機中執行。支援 Agent Client Protocol（ACP）的代理程式還能以聊天形式執行，並顯示其工具呼叫與差異。cmux 會以外框標示每個需要注意的窗格。名為 Chief 的助理可以啟動代理程式，並監看其執行情況。

LeapMux 將介面與機器分開。桌面應用程式與任何瀏覽器都使用相同的介面。代理程式可以在您的電腦上、在 SSH 主機上，或在位於 NAT 後方的機器上執行；位於 NAT 後方的機器會主動向外連線至您架設的中繼伺服器。LeapMux 為所有支援的代理程式提供相同的聊天介面。

兩種工具都能建立 Git worktree、透過 SSH 設定遠端機器，並顯示可由代理程式控制的瀏覽器分頁。無論使用哪一種工具，代理程式都可以在您關閉視窗後繼續執行。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## 適合選擇 cmux 的情況 {#choose-cmux-when}

- 您使用 Mac，並希望使用原生應用程式。cmux 以 Swift 撰寫，採用 Rust 核心，並會讀取您的 Ghostty 設定。
- 您希望在 Mac 上使用瀏覽器分頁，並搭配 Chrome 擴充功能，以及您自己的 Chrome 中的 Cookie。LeapMux 在代理程式所在的機器上執行瀏覽器，且不會匯入 Cookie。
- 您希望立即看出哪個窗格需要您處理。cmux 會以外框標示該窗格。LeapMux 則會在分頁上顯示圓點，並在左側邊欄列出等待您處理的分頁。
- 您希望由廠商代管執行代理程式的機器。cmux 販售雲端機器，LeapMux 則不提供任何代管服務。
- 您需要 iPhone 應用程式。cmux 的應用程式處於 Beta 階段。LeapMux 沒有手機應用程式，但可以在手機的瀏覽器中使用。
- 您需要開放原始碼授權。cmux 應用程式採用 GPL 3.0 或更新版本。LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 您使用 Linux 或 Windows，或者希望在瀏覽器中使用完整的介面。cmux 應用程式需要 Mac。終端機程式 `cmux-tui` 可在 macOS 與 Linux 上執行，並提供網頁介面。cmux 的網站也列出 Windows，但我們找不到相應的 Windows 組建版本。
- 代理程式在位於 NAT 後方的機器上執行，而您希望透過自行架設的中繼伺服器，從任何瀏覽器連線至該機器。cmux 應用程式透過 SSH 或 Tailscale 連線至您的機器。獨立程式 `cmux-tui` 還可以使用 Iroh，或使用由您建置並架設的加密中繼伺服器。
- 您希望自行架設所有伺服器元件，且不需要商業授權。cmux 的大部分伺服器軟體採用 BUSL 1.1，用於正式環境時必須取得商業授權，即使由您自行架設也一樣。LeapMux 允許公司內部使用。
- 您希望多人共用一台伺服器，且每個人各自登入並擁有私人的 workspace。
- 您希望新的代理程式啟用核准機制。cmux 的新聊天一開始就具有完整存取權，但可以透過一項設定變更此行為。LeapMux 絕不會自行停用核准機制，但[少數代理程式](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）一律不會要求核准。
- 您希望在開始使用前，就知道 {{< agent-provider-count >}} 種支援的代理程式各自可以使用哪些功能。[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)的每一格都有通過的端對端測試作為依據。

## 同時使用兩者 {#use-both}

繼續以 cmux 作為終端機，並在 cmux 窗格中使用 `leapmux` 命令，啟動並控制 LeapMux 機器上的代理程式。該命令可以在任何終端機中使用。如需安裝該命令與登入的說明，請參閱[使用命令列](/docs/cli/cli-guide/)。

## 從 cmux 移轉 {#move-from-cmux}

LeapMux 可以直接開啟 cmux 的 worktree，因為這些都是一般的 Git worktree。如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。
