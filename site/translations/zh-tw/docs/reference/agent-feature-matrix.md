---
title: "代理程式功能矩陣"
description: "在一份表格中比較 LeapMux 支援的程式開發代理程式：各代理程式可以使用哪些功能、無法使用哪些功能，以及 LeapMux 為偵測代理程式而尋找的命令。"
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

本頁顯示各個程式開發代理程式可以使用哪些 LeapMux 功能。LeapMux 可以執行 {{< agent-provider-count >}} 種程式開發代理程式。每一種都提供聊天功能，並會在執行時顯示工具呼叫。

{{< agent-logos >}}

如果只想查看單一代理程式，請開啟該代理程式的頁面，例如 [Claude Code](/agents/claude-code/) 或 [Codex](/agents/codex/)。每個頁面都說明設定步驟、新代理程式的權限模式，以及該代理程式的限制。如需所有代理程式的清單，請參閱[支援的代理程式](/agents/)。

## 如何閱讀矩陣 {#how-to-read-the-matrix}

- 每個儲存格中的符號表示該功能是否可以使用。第一個表格上方的圖例說明各個符號。
- 按一下功能的名稱，即可在表格下方閱讀該功能的定義。
- 按一下 `†`，即可閱讀關於該代理程式，或關於該代理程式這項功能的備註。

每個儲存格中的支援狀態均由 LeapMux 的維護者標示，並有自動化的端對端測試佐證。如果限制只屬於代理程式的某個版本，備註會註明該版本。

## 功能矩陣 {#feature-matrix}

{{< matrix >}}

## LeapMux 尋找的命令 {#commands-that-leapmux-looks-for}

只要執行代理程式的機器上有下列其中一個命令，LeapMux 就會在 launcher 中列出對應的代理程式。每個代理程式都連結至其頁面。

{{< agent-commands >}}

LeapMux 會透過您的登入 shell 尋找命令，因此在 shell 設定檔中定義的命令也有效。如果代理程式沒有出現，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)。
