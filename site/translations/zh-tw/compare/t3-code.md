---
title: "LeapMux 與 T3 Code"
description: "比較 LeapMux 與 T3 Code（適用於程式開發代理程式的開放原始碼介面）：遠端存取、加密、版面配置，以及各自更適合的使用情境。"
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

T3 Code 是適用於程式開發代理程式的開放原始碼介面。T3 Code 伺服器在存放程式碼的機器上執行，桌面應用程式、網頁應用程式與手機應用程式會顯示相同的討論串。LeapMux 的架構與此類似。主要差異在於從外部連線至您的機器的方式：LeapMux 的中繼伺服器由您自行架設，且經由該伺服器的流量採用端對端加密。

本頁關於 T3 Code 的說明，均依據其網站、文件與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

T3 Code 的設計以一次進行一段對話為核心。每項工作都是一個討論串，每個討論串可以有自己的 Git worktree、終端機、瀏覽器，以及所產生的 pull request。若要從其他裝置存取，T3 Code 提供 T3 Connect。這項服務由 T3 Code 的廠商提供，需要帳號，並使用 Cloudflare 通道。T3 Connect 的文件說明了每段網路連線的加密，但並未說明從您的裝置到您的機器之間的加密。不使用 T3 Connect 時，T3 Code 可以透過 LAN、Tailscale 或 SSH 運作。

LeapMux 的設計以在同一個畫面上使用多個代理程式為核心。分頁透過分割的 tile、網格與浮動視窗共用視窗空間。在單一電腦上使用時，LeapMux 不需要另外架設伺服器。若要從外部存取，您需要架設中繼伺服器，每台機器會主動向外連線至該伺服器。您的應用程式與機器會透過中繼伺服器建立端對端加密連線。若要了解中繼伺服器仍可看到哪些內容，請參閱[信任模型](/docs/security/trust-model/)。

兩種工具都會為您設定 SSH 主機，也都會將瀏覽器分頁從代理程式所在的機器串流至您的裝置。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## 適合選擇 T3 Code 的情況 {#choose-t3-code-when}

- 您需要 iOS 與 Android 的原生應用程式，並在代理程式完成工作或需要回答時收到通知。LeapMux 沒有手機應用程式，但可以在手機的瀏覽器中使用。
- 您需要遠端存取，但不想架設任何伺服器。T3 Connect 需要帳號，最多可免費用於 3 台機器。
- 您希望在代理程式所在的應用程式中，審查並合併 pull request，以及管理 issue。
- 您需要 LeapMux 不支援的代理程式。T3 Code 內建 9 種代理程式，也可以執行 ACP registry 中的代理程式。LeapMux 支援 {{< agent-provider-count >}} 種代理程式。
- 您希望在對話途中更換代理程式，例如從 Claude 換成 Codex。在 LeapMux 中，每個分頁的代理程式固定不變，您需要將工作交接到新的分頁。
- 您希望將對話連同未提交的變更，一起移至另一台機器。
- 您希望新的 worktree 能執行設定指令碼。LeapMux 只會根據 Git 的內容建立 worktree。
- 您開發行動應用程式，並希望在對話旁邊使用裝置模擬器。
- 您需要開放原始碼授權。T3 Code 採用 MIT 授權，LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 代理程式在位於 NAT 後方的機器上執行，而您希望自行架設中繼伺服器，並在應用程式與該機器之間採用端對端加密。使用 T3 Code 時，您需要使用其廠商的 T3 Connect 服務，或 Tailscale 等 VPN。
- 您希望在同一個畫面上使用多個代理程式，以並排方式與浮動視窗顯示。
- 您希望多人共用一台伺服器，且每個人各自登入並擁有私人的 workspace。T3 Code 可以將一個討論串分享給訪客，訪客不需要帳號。這是實驗性功能，連結的有效期間為 24 小時。
- 您希望新的代理程式啟用核准機制。T3 Code 的新討論串一開始就具有完整存取權，但可以透過一項設定變更此行為。LeapMux 絕不會自行停用核准機制，但[少數代理程式](/docs/agents/permissions/#what-a-new-agent-can-do)（例如 Pi）一律不會要求核准。
- 您不希望傳送任何使用情況報告。除非您停用此功能，否則 T3 Code 會傳送使用事件；LeapMux 則不會傳送任何報告。
- 您希望在開始使用前，就知道每個代理程式可以使用哪些功能。[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)的每一格都有通過的端對端測試作為依據。

## 從 T3 Code 移轉 {#move-from-t3-code}

LeapMux 可以直接開啟 T3 Code 的 worktree，因為這些都是一般的 Git worktree。如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。
