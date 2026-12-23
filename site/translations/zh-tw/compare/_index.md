---
title: "比較"
description: "比較 LeapMux 與 tmux、Orca、Herdr、cmux、T3 Code 及 Paseo：各工具的簡介、可執行的代理程式數量，以及各自更適合的使用情境。"
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

能平行執行程式開發代理程式的工具有好幾種，LeapMux 是其中之一。本區段比較 LeapMux 與其中 6 種工具。每個頁面都會說明在哪些情況下，另一種工具是更好的選擇。

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux 與 tmux" icon="terminal" subtitle="許多人用來執行代理程式的終端機多工器" >}}
  {{< card link="/compare/orca/" title="LeapMux 與 Orca" icon="view-grid" subtitle="在 Git worktree 中平行執行代理程式的開放原始碼桌面應用程式" >}}
  {{< card link="/compare/herdr/" title="LeapMux 與 Herdr" icon="collection" subtitle="適用於終端機代理程式的開放原始碼應用程式與終端機多工器" >}}
  {{< card link="/compare/cmux/" title="LeapMux 與 cmux" icon="desktop-computer" subtitle="用於終端機、代理程式聊天與瀏覽器分頁的原生 Mac 應用程式" >}}
  {{< card link="/compare/t3-code/" title="LeapMux 與 T3 Code" icon="chat-alt-2" subtitle="適用於代理程式的開放原始碼桌面、網頁與手機介面" >}}
  {{< card link="/compare/paseo/" title="LeapMux 與 Paseo" icon="device-mobile" subtitle="適用於代理程式的開放原始碼環境，支援桌面、網頁與手機" >}}
{{< /cards >}}

## 簡短結論 {#the-short-answer}

如果代理程式在您自己的機器上執行、其中部分機器位於 NAT 後方，而且您希望自行架設中繼伺服器，請選擇 **LeapMux**。如果多人要共用一台伺服器，且每個人各自登入並擁有私人的 workspace，LeapMux 也是合適的選擇。

在下列情況下，其他工具是更好的選擇：

- **您需要開放原始碼授權。**\ 這 6 種工具的應用程式都採用開放原始碼授權。LeapMux 則是原始碼可用（source-available）。
- **您需要原生的手機應用程式。**\ Orca、Herdr、cmux、T3 Code 與 Paseo 都有手機應用程式，其中 Orca 與 cmux 的應用程式處於 Beta 階段。LeapMux 可以在手機的瀏覽器中使用。
- **您希望在代理程式所在的介面中同時具備 pull request 與編輯器功能。**\ Orca、T3 Code 與 Paseo 都提供這兩項功能。LeapMux 則兩者都沒有：pull request 由代理程式或 `gh` 建立。
- **您希望為每個新的 worktree 執行設定指令碼。**\ Orca、T3 Code 與 Paseo 會執行這類指令碼。Orca 與 Paseo 還會複製 Git 忽略的檔案，例如 `.env`。LeapMux 只會根據 Git 的內容建立 worktree。
- **您需要擁有龐大社群的成熟產品。**\ LeapMux 目前仍為預先發行版，而且經常變更。

## 代理程式的數量 {#the-number-of-agents}

LeapMux 為 {{< agent-provider-count >}} 種代理程式提供聊天檢視，且[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)的每一格都有自動化端對端測試作為依據。其他任何命令列代理程式則在終端機分頁中執行。部分工具支援更多代理程式：

- Orca 支援設定 42 種代理程式，並為其中 20 種提供結構化聊天。
- Paseo 內建 11 種代理程式，並提供一份清單，收錄 37 種以上支援 Agent Client Protocol（ACP）的代理程式。
- T3 Code 內建 9 種代理程式，並可執行 ACP registry 中的任何代理程式。
- Herdr、cmux 與 `tmux` 可以在終端機中執行任何代理程式。Herdr 的終端機應用程式會顯示 27 種代理程式的狀態，cmux 則會以聊天形式顯示支援 ACP 的代理程式。

## 各工具簡介 {#what-each-tool-is}

{{< compare-table >}}

關於其他工具的說明，均轉述自各工具的網站、文件與儲存庫在 {{< compare-checked >}}的內容。這些產品會持續變更，因此請先查看各工具的網站，再做決定。

## 後續步驟 {#next-steps}

- [快速入門](/docs/getting-started/quick-start/)：約 5 分鐘即可並排執行 2 個代理程式。
- [從 tmux 或其他工具移轉](/docs/getting-started/migrating/)：將現有的工作一併移轉。
- [信任模型](/docs/security/trust-model/)：了解中繼伺服器可以看到與無法看到哪些內容。
