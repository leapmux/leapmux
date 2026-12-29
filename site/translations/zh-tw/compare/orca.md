---
title: "LeapMux 與 Orca"
description: "比較 LeapMux 與 Orca（可平行執行程式開發代理程式的開放原始碼桌面應用程式）：遠端機器、代理程式、中繼伺服器，以及各自更適合的使用情境。"
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

Orca 是開放原始碼的桌面應用程式，可以並排執行多個程式開發代理程式，每個代理程式都在各自的 Git worktree 中工作。LeapMux 的用途相同。主要差異在於中繼伺服器：使用 LeapMux 時，中繼伺服器由您自行架設，並將位於 NAT 後方的機器連接至桌面應用程式與任何瀏覽器。

本頁關於 Orca 的說明，均依據其網站、文件與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

Orca 將更多開發工作整合到單一應用程式中。Orca 提供程式碼編輯器、差異行的附註、pull request、issue、外掛程式，以及從聊天應用程式接收工作的機器人。Orca 有手機應用程式，也有可以與您自己的 Orca 伺服器配對的網頁用戶端。

LeapMux 則更專注於代理程式與機器本身。在單一電腦上使用時，LeapMux 不需要另外架設伺服器。如果機器位於 NAT 後方，您需要架設中繼伺服器，每台機器會主動向外連線至該伺服器。螢幕與機器之間的流量採用端對端加密，並使用混合式後量子交握。若要了解中繼伺服器可以看到與無法看到哪些內容，請參閱[信任模型](/docs/security/trust-model/)。

兩種工具都能在您的電腦上執行代理程式、透過 SSH 設定遠端機器，並顯示可由代理程式控制的瀏覽器分頁。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## 適合選擇 Orca 的情況 {#choose-orca-when}

- 您需要更多代理程式。Orca 支援設定 42 種代理程式，並為其中 20 種提供結構化聊天。LeapMux 支援 {{< agent-provider-count >}} 種代理程式。
- 您需要支援推播通知與聽寫的 iOS 與 Android 應用程式。Orca 的應用程式處於 Beta 階段。LeapMux 沒有手機應用程式，但可以在手機的瀏覽器中使用。
- 您希望使用機器人，從 Slack、Discord、Telegram、GitHub、Linear 或 webhook 接收工作。LeapMux 提供依排程與檢查觸發的[自動化](/docs/automations/)，但沒有聊天整合功能或 webhook。
- 您希望在同一個應用程式中使用編輯器、差異行的附註、pull request 或外掛程式。
- 您希望新的 worktree 能執行設定指令碼，或取得 `.env` 等 Git 忽略的檔案。LeapMux 只會根據 Git 的內容建立 worktree。
- 您需要開放原始碼授權。Orca 採用 MIT 授權，LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。
- 您需要已正式發行且擁有龐大社群的產品。LeapMux 目前仍為預先發行版。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 代理程式在位於 NAT 後方的機器上執行，而您希望不使用 VPN，就能從任何瀏覽器連線至該機器。Orca 也有網頁用戶端，但需要能連線至 Orca 伺服器的網路路徑，例如 Tailscale。
- 您希望自行架設中繼伺服器。Orca 也有端對端加密的中繼伺服器，但該伺服器由 Orca 營運，需要 Orca 帳號，且只有手機應用程式會使用。
- 代理程式在 SSH 主機上執行，而您希望在這些主機上也能使用與自己電腦相同的聊天介面。在 Orca 中，SSH 主機上的聊天顯示的是代理程式的終端機，而不是 Orca 的結構化聊天。
- 您希望新的代理程式啟用核准機制。Orca 啟動的大多數代理程式都不會提出核准要求，但可以透過一項設定變更此行為。LeapMux 絕不會自行停用核准機制，但[少數代理程式](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）一律不會要求核准。
- 您希望多人共用一台伺服器，且每個人各自登入並擁有私人的工作空間。
- 您不希望傳送任何使用情況報告。除非您停用此功能，否則 Orca 會傳送產品使用事件；LeapMux 則不會傳送任何報告。
- 您希望在開始使用前，就知道每個代理程式可以使用哪些功能。[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)的每一格都有通過的端對端測試作為依據。

## 從 Orca 移轉 {#move-from-orca}

LeapMux 可以直接開啟 Orca 的 worktree，因為這些都是一般的 Git worktree。如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。
