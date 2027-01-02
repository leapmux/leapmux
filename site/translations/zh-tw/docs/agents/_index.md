---
title: "代理程式"
description: "在 LeapMux 中使用程式開發代理程式：啟動代理程式、與其聊天、將訊息排入佇列、回應核准要求、重新啟動或分叉，以及查看費用。"
type: docs
weight: 3
sidebar:
  open: false
source_blob: 38c0fcf488f4e4eb8fbda05614fd6d0da57c37a8
---

代理程式分頁執行的是程式開發代理程式（例如 Claude Code 或 Codex）真正的命令列程式。LeapMux 會顯示代理程式的對話、工具呼叫與提問。代理程式會使用您機器上已安裝的程式與現有的登入資訊。

LeapMux 支援 {{< agent-provider-count >}} 種代理程式。[代理程式頁面](/agents/)說明如何設定各個代理程式，以及哪些功能可以搭配使用。

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="啟動代理程式" icon="play" subtitle="選擇資料夾、代理程式與模型，然後傳送第一則訊息。" >}}
  {{< card link="/docs/agents/chat/" title="與代理程式聊天" icon="chat" subtitle="傳送檔案、停止代理程式、檢視其工作內容，以及變更模型。" >}}
  {{< card link="/docs/agents/side-chats/" title="在側邊聊天中提問" icon="question-mark-circle" subtitle="針對程式碼或回覆提問，而對話保持不變。" >}}
  {{< card link="/docs/agents/input-queue/" title="訊息排隊、排程傳送與引導代理程式" icon="clock" subtitle="在代理程式工作時傳送訊息，可以立即傳送或稍後傳送。" >}}
  {{< card link="/docs/agents/permissions/" title="權限與核准" icon="shield-check" subtitle="了解代理程式為何會詢問您，以及如何增加或減少詢問。" >}}
  {{< card link="/docs/agents/restart-and-fork/" title="重新啟動、繼續與分叉" icon="refresh" subtitle="載入新版本、繼續先前的工作階段，或嘗試另一個方向。" >}}
  {{< card link="/docs/agents/transcript-navigation/" title="在較長的聊天中尋找特定位置" icon="view-list" subtitle="跳到某則提示詞、某個錯誤，或第一則新訊息。" >}}
  {{< card link="/docs/agents/usage/" title="用量與限額" icon="chart-bar" subtitle="查看 token 用量、費用與各方案的限額。" >}}
  {{< card link="/docs/agents/hermes-gateway/" title="重新啟動 Hermes 閘道" icon="server" subtitle="重新啟動執行 Hermes 分頁的服務。" >}}
{{< /cards >}}
