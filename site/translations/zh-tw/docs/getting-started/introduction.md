---
title: "LeapMux 是什麼"
description: "LeapMux 可以在您自己的電腦上並排執行多個程式開發代理程式。了解 LeapMux 提供什麼、不是什麼，以及開始之前需要準備什麼。"
type: docs
weight: 1
source_blob: c1bbdb0606bf71db28d49e31ef36bcef74632587
---

LeapMux 可以在您自己的電腦上並排執行多個程式開發代理程式。您可以透過桌面應用程式或網頁瀏覽器，在同一個視窗中操作所有代理程式。

{{< screenshot src="hero-workspace" alt="LeapMux 視窗：左側為 workspace 清單，中央為一個代理程式的聊天與差異，差異下方為終端機，右側為已變更的檔案" caption="一個 workspace，包含多個代理程式、差異檢視、多個終端機與已變更的檔案。" >}}

## LeapMux 解決的問題 {#the-problem-that-it-solves}

在終端機中執行一個程式開發代理程式並不成問題。但增加到三、四個時，代理程式會覆寫彼此的檔案，您也會忘記哪個終端機屬於哪個分支，還會漏掉正在等待您回答的代理程式。重新啟動之後，一切都必須重新設定。

## LeapMux 提供的功能 {#what-you-get}

- **{{< agent-provider-count >}} 種代理程式共用一個介面：**\ Claude Code、Codex、OpenCode 與[其他支援的代理程式](/agents/)使用相同的聊天介面，差異、提問與核准要求都顯示在相同的位置。
- **每個代理程式都有專屬的資料夾與分支：**\ LeapMux 可以在 git worktree 中啟動每個代理程式。git worktree 是同一個儲存庫的第二個資料夾。
- **工具就在聊天旁邊：**\ 終端機、差異、瀏覽器分頁與已儲存的報告會在 tile 中開啟，並可由您自行排列。
- **工作可以接續：**\ 重新啟動之後，分頁、版面配置與對話仍會保留。
- **在一個視窗中使用所有機器：**\ 代理程式也可以在伺服器或另一台電腦上執行，而且您可以從手機回覆代理程式。您與代理程式之間的流量採用端對端加密。
- **自動化：**\ 透過 `leapmux` 命令，指令碼或代理程式可以啟動其他代理程式、等待其完成，並讀取回覆。

## LeapMux 不是什麼 {#what-leapmux-is-not}

- **不是 AI 模型，也不是訂閱服務：**\ LeapMux 執行的是您已安裝並登入的代理程式，使用的是您自己的訂閱與 API 金鑰。
- **不是雲端服務：**\ LeapMux 將程式碼與聊天內容保留在您自己的電腦上，且不傳送遙測資料。代理程式仍會與各自的模型提供者通訊，就像在終端機中執行時一樣。
- **不是共用的編輯器：**\ 團隊可以使用同一台 LeapMux 伺服器，但每個人只能看到自己的 workspace。
- **不是沙盒：**\ 代理程式對電腦的存取權，與在終端機中執行時相同。worktree 會將兩個代理程式的檔案分開，但不會限制代理程式。

## 使用前須知 {#what-to-expect}

- 代理程式工作時，執行代理程式的電腦必須保持喚醒狀態。
- 若要為每個代理程式提供專屬的 worktree，則需要 Git。沒有 Git 時，代理程式仍可以在任何資料夾中工作。
- LeapMux 目前仍為預先發行版。命令與設定可能因版本而異。

## 讓程式開發代理程式完成設定 {#let-your-coding-agent-set-it-up}

如果您的終端機中已有可以使用的程式開發代理程式，可以讓代理程式為您設定 LeapMux。請提供下列提示詞：

{{< copy-prompt label="請程式開發代理程式設定 LeapMux" >}}
請閱讀 https://leapmux.dev/agent-guide.md，協助我為我的機器選擇合適的 LeapMux 部署方式、安裝 LeapMux，並啟動我的第一個工作階段，讓多個程式開發代理程式平行工作。
{{< /copy-prompt >}}

## 後續步驟 {#next-steps}

- [快速入門](/docs/getting-started/quick-start/)：安裝 LeapMux，約 5 分鐘即可執行 2 個代理程式。
- [從 tmux 或其他工具移轉](/docs/getting-started/migrating/)：了解您目前慣用的操作在 LeapMux 中如何進行。
