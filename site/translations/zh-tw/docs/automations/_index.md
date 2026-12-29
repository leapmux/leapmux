---
title: "自動化"
description: "依排程或在檢查失敗時執行程式開發代理程式，查看執行紀錄與清理作業，並還原代理程式對自動化所做的變更。"
type: docs
weight: 5
sidebar:
  open: false
source_blob: 1a64e3ed07fac77d0e323fe0aad91444465b26e0
---

自動化（**Automation**）會依排程或在檢查命令失敗時，在您的其中一台機器上啟動程式開發代理程式。每個自動化在左側邊欄中都有專屬的工作空間，並會保留其執行清單。

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="建立自動化" icon="clock" subtitle="選擇機器、資料夾、排程或檢查、條件與通知選項。" >}}
  {{< card link="/docs/automations/checks/" title="檢查與條件" icon="terminal" subtitle="撰寫檢查命令與 Only if 條件，包含正確的結束代碼、shell 與經測試的範例。" >}}
  {{< card link="/docs/automations/runs/" title="執行、清理與代理程式的變更" icon="collection" subtitle="查看執行狀態、控制保留在磁碟上的數量，並還原代理程式對自動化所做的變更。" >}}
  {{< card link="/docs/guides/automations-and-roles/" title="使用角色將例行工作自動化" icon="sparkles" subtitle="完整指南：結合儲存庫角色、啟動預設值、共享記憶與 3 個自動化 YAML 範例。" >}}
{{< /cards >}}
