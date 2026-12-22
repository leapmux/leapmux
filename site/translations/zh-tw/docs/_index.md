---
title: "文件"
description: "使用 LeapMux 執行您的第一批編碼代理程式，再找到下一項工作的頁面：更多機器、命令列、團隊伺服器，或需要解決的問題。"
type: docs
weight: 1
toc: false
source_blob: 56233ac8a270b0610918e8db41432e59fecedd96
---

LeapMux 可以在您自己的電腦上並排執行多個編碼代理程式，並在桌面應用程式或網頁瀏覽器中顯示這些代理程式。如果您是第一次使用，請從這裡開始：

{{< cards cols="1" >}}
  {{< card link="/docs/getting-started/quick-start/" title="在這台電腦上執行兩個代理程式" icon="sparkles" subtitle="安裝 LeapMux，在同一個儲存庫中為兩個代理程式指派工作，然後審查結果。大約需要 5 分鐘。" >}}
{{< /cards >}}

## 從您的工作開始 {#start-from-your-task}

{{< cards >}}
  {{< card link="/docs/getting-started/choose-a-setup/#more-machines" title="新增另一台機器" icon="server" subtitle="在伺服器或第二台電腦上執行代理程式，可以透過 SSH 連線，機器也可以位於防火牆後方。" >}}
  {{< card link="/docs/machines/phone-and-other-devices/" title="使用手機或平板電腦" icon="device-mobile" subtitle="在其他裝置的瀏覽器中開啟相同的代理程式。" >}}
  {{< card link="/docs/getting-started/migrating/" title="從 tmux 或其他工具移轉" icon="switch-horizontal" subtitle="了解如何使用 LeapMux 完成您目前的工作。" >}}
  {{< card link="/docs/cli/cli-guide/" title="使用命令列" icon="terminal" subtitle="從指令碼啟動代理程式、等待代理程式完成，並讀取回覆。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="為團隊架設 LeapMux" icon="users" subtitle="設定支援 HTTPS 的伺服器，並為每個人建立帳號。" >}}
  {{< card link="/docs/troubleshooting/" title="解決問題" icon="question-mark-circle" subtitle="依據畫面上顯示的內容，找出應該先檢查的項目。" >}}
{{< /cards >}}

## 所有章節 {#all-sections}

- [開始使用](/docs/getting-started/)：安裝 LeapMux、執行第一批代理程式，並選擇部署方式。
- [指南](/docs/guides/)：從頭到尾完成一項工作，例如審查或 CI 作業。
- [代理程式](/docs/agents/)：啟動代理程式、聊天、回答代理程式的問題，並掌握用量。
- [Workspace](/docs/workspace/)：排列分頁與 tile，並使用 worktree、檔案、終端機與瀏覽器分頁。
- [機器與裝置](/docs/machines/)：新增機器，並了解哪些項目會繼續執行。
- [偏好設定與帳號](/docs/preferences/)：變更設定、快速鍵與登入方式。
- [命令列與技能](/docs/cli/)：使用 `leapmux` 命令，並讓代理程式學會使用此命令。
- [自架](/docs/self-hosting/)：在伺服器上執行 LeapMux 供其他人使用。
- [安全性](/docs/security/)：了解加密保護哪些內容，以及不保護哪些內容。
- [疑難排解](/docs/troubleshooting/)：找出問題的原因。
- [參考資料](/docs/reference/)：查詢命令、代理程式功能或術語。

編碼代理程式可以閱讀 Markdown 格式的文件。請提供 [llms.txt](/llms.txt) 給代理程式，其中列出所有頁面。
