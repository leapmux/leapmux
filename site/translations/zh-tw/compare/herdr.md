---
title: "LeapMux 與 Herdr"
description: "比較 LeapMux 與 Herdr（適用於程式開發代理程式的開放原始碼應用程式與多工器）：聊天或終端機、中繼伺服器或 SSH，以及各自更適合的使用情境。"
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr 是一組開放原始碼程式，適用於在終端機中執行的程式開發代理程式。Herdr 應用程式是原生的桌面應用程式。Herdr TUI 則是較早推出的獨立程式，在終端機中執行。LeapMux 以另一種方式完成類似的工作：LeapMux 使用每個代理程式本身的通訊協定，並透過您架設的中繼伺服器，連線至位於 NAT 後方的機器。

本頁關於 Herdr 的說明，均依據其網站、文件與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

Herdr 在真正的終端機中執行每個代理程式，並保留代理程式原本的介面。Herdr 透過 SSH 連線至其他機器，不需要帳號，也不需要中繼伺服器。代理程式可以改寫 Herdr 應用程式的版面配置、面板與選單。

LeapMux 為所有代理程式提供相同的聊天介面，並顯示每次編輯的差異；如果代理程式會提出核准要求，也會一併顯示。LeapMux 同樣可以透過 SSH 連線至其他機器，不需要帳號。如果機器位於 NAT 後方，該機器會主動向外連線至您架設的中繼伺服器。經由中繼伺服器的流量採用端對端加密。若要了解中繼伺服器仍可看到哪些內容，請參閱[信任模型](/docs/security/trust-model/)。

兩種工具都會為您設定 SSH 主機，也都能在您的電腦進入睡眠時，讓主機上的代理程式繼續執行。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## 適合選擇 Herdr 的情況 {#choose-herdr-when}

- 您希望每個代理程式都使用自己的終端機介面，且介面保持原樣。
- 您需要 iPhone、iPad 或 Android 應用程式，能列出需要您處理的代理程式，並支援聽寫。LeapMux 沒有手機應用程式，但可以在手機的瀏覽器中使用。
- 您希望手機透過 SSH 直接連線至每台機器，中間不經過伺服器。使用 LeapMux 時，手機會透過 LeapMux 伺服器的網址連線。
- 您希望透過由代理程式撰寫的版面配置與 mod，或透過 Herdr TUI 的外掛程式，改變用戶端本身。
- 您需要開放原始碼授權。Herdr 採用 Apache 2.0 授權，LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 您希望以相同的聊天介面使用 {{< agent-provider-count >}} 種代理程式，並能引用差異傳送給代理程式。
- 代理程式在位於 NAT 後方的機器上執行，而您不希望在該機器上開放 SSH 連接埠。
- 您希望在瀏覽器中使用完整的介面，且不必在眼前的電腦上安裝任何軟體。
- 您希望多人共用一台伺服器，且每個人各自登入並擁有私人的 workspace。
- 您希望使用由您與代理程式共同控制的瀏覽器分頁，並將報告保留為 [artifact](/docs/workspace/artifacts/)。
- 您希望在指令碼中，要求代理程式的回覆符合 JSON 結構描述（schema）。兩種工具都有等待代理程式並輸出 JSON 的命令。
- 您不希望傳送任何使用情況報告。除非您停用此功能，否則 Herdr 應用程式每天會傳送一份匿名報告；LeapMux 則不會傳送任何報告。

## 從 Herdr 移轉 {#move-from-herdr}

LeapMux 可以直接開啟 Herdr 的 worktree，因為這些都是一般的 Git worktree。如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。
