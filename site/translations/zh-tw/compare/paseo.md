---
title: "LeapMux 與 Paseo"
description: "比較 LeapMux 與 Paseo（適用於程式開發代理程式的開放原始碼環境）：帳號、中繼伺服器、SSH、代理程式，以及各自更適合的使用情境。"
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

Paseo 是適用於程式開發代理程式的開放原始碼開發環境。daemon（背景服務）在存放程式碼的機器上執行。桌面應用程式、網頁應用程式、手機應用程式與命令列工具都會連線至該 daemon。在這些頁面介紹的工具中，Paseo 與 LeapMux 最為接近：兩者都讓代理程式留在您選擇的機器上，也都有傳輸端對端加密流量的中繼伺服器。

本頁關於 Paseo 的說明，均依據其網站、文件與儲存庫在 {{< compare-checked >}}的內容。

## 主要差異 {#the-main-difference}

Paseo 將您的裝置連接至一或多個 daemon。一個 daemon 可以有多個帳號，您也可以邀請權限受限的團隊成員。同一個 daemon 的所有帳號會共用該 daemon 的工作空間。獨立程式 Paseo Hub 可以從 GitHub、Linear、Slack、Discord、排程與 webhook 啟動代理程式。Paseo 還提供編輯器、差異評論、pull request、語音功能與外掛程式。

在單一電腦上使用，或使用透過 SSH 連線的機器時，LeapMux 不需要另外架設伺服器。如果機器位於 NAT 後方，或有多人使用，您需要架設一台伺服器。您的裝置與執行代理程式的機器都會連線至該伺服器，每個人各自登入，並擁有私人的工作空間。LeapMux 有檔案檢視器，但沒有編輯器，也沒有外掛程式。LeapMux 提供在網頁瀏覽器中也能使用的瀏覽器分頁、可保存的報告，以及浮動視窗。

兩種工具都不會傳送使用情況報告。

## 概念對照 {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## 適合選擇 Paseo 的情況 {#choose-paseo-when}

- 您需要更多代理程式。Paseo 內建 11 種代理程式，提供收錄 37 種以上 ACP 代理程式的清單，並支援自訂提供者。LeapMux 支援 {{< agent-provider-count >}} 種代理程式。
- 您需要支援語音輸入與推播通知的 iOS 與 Android 原生應用程式。LeapMux 沒有手機應用程式，但可以在手機的瀏覽器中使用。
- 您需要遠端存取，但不想架設任何伺服器。Paseo 營運的中繼伺服器不需要帳號。
- 您希望團隊成員可以查看並使用相同的工作空間。LeapMux 的工作空間一律為私人。
- 您希望在代理程式所在的視窗中，也能使用編輯器、差異評論與 pull request。
- 您希望由 GitHub、Linear、Slack 或 Discord 啟動代理程式，或者需要外掛程式或 TypeScript SDK。LeapMux 在您的機器上提供依排程與檢查觸發的[自動化](/docs/automations/)，但沒有 webhook 或聊天整合功能。
- 您希望新的 worktree 能執行設定指令碼，或取得 `.env` 等 Git 忽略的檔案。LeapMux 只會根據 Git 的內容建立 worktree。
- 您需要開放原始碼授權。Paseo 採用 Apache 2.0 授權，LeapMux 則是[原始碼可用（source-available）](/docs/reference/legal/)。

## 適合選擇 LeapMux 的情況 {#choose-leapmux-when}

- 您希望以自行架設的中繼伺服器，作為連線至 NAT 後方機器的標準方式。Paseo 也可以使用您架設的中繼伺服器，但其預設的中繼伺服器由 Paseo 營運。新安裝的 Paseo 預設不會啟用中繼功能。
- 您希望多人共用一台伺服器，且每個人都擁有私人的工作空間與自己的登入方式，例如密碼金鑰或公司的登入系統。
- 您希望透過 SSH 新增機器，且不必先在該機器上安裝工具。使用 SSH 時，Paseo 需要您先在該機器上安裝並啟動 daemon。
- 您希望在網頁瀏覽器或手機上使用瀏覽器分頁，並由您與代理程式共同控制。Paseo 的瀏覽器分頁只能在其桌面應用程式中使用。
- 您希望金鑰交換也能防範未來的量子電腦。LeapMux 使用混合式後量子交握，Paseo 的中繼伺服器則使用 X25519。如需詳細資訊，請參閱[密碼學](/docs/security/cryptography/)。
- 您希望在開始使用前，就知道每個代理程式可以使用哪些功能。[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)的每一格都有通過的端對端測試作為依據。

## 從 Paseo 移轉 {#move-from-paseo}

LeapMux 可以直接開啟 Paseo 的 worktree，因為這些都是一般的 Git worktree。如需步驟，請參閱[從 tmux 或其他工具移轉](/docs/getting-started/migrating/)。
