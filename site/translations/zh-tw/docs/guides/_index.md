---
title: "指南"
description: "從頭到尾完成一項工作：平行執行代理程式、審查變更、修正頁面、檢查合併後的成果、從 CI 執行代理程式、架設 Hub，或開發應用程式。"
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

每份指南都會帶您從頭到尾完成一項工作。如果您尚未在 LeapMux 中啟動過代理程式，請從[快速入門](/docs/getting-started/quick-start/)開始。

## 與代理程式協作 {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="平行執行代理程式" icon="view-grid" subtitle="將一項工作分配給兩個代理程式，各自使用專屬的 worktree，再合併結果。" >}}
  {{< card link="/docs/guides/review-a-change/" title="審查變更並傳送評論" icon="document-text" subtitle="查看差異，將個別程式碼行連同評論傳回給代理程式，然後提交。" >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="點選頁面元素並修正" icon="globe-alt" subtitle="在開發伺服器的頁面中按一下有問題的地方，並傳送給代理程式。" >}}
  {{< card link="/docs/guides/second-opinion-review/" title="取得第二意見" icon="users" subtitle="讓另一家公司的代理程式審查變更。" >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="合併前驗證平行工作" icon="check-circle" subtitle="測試多個分支合併後的變更，並讓您的分支維持原狀。" >}}
{{< /cards >}}

## 自動化與架設 {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="建立自動化" icon="clock" subtitle="依排程或在檢查失敗時，在您自己的機器上執行代理程式。" >}}
  {{< card link="/docs/guides/automations-and-roles/" title="使用角色將例行工作自動化" icon="sparkles" subtitle="結合儲存庫角色、啟動預設值、共享記憶與自動化，處理 CI、摘要與 pull request 分類。" >}}
  {{< card link="/docs/guides/run-in-ci/" title="從 CI 執行代理程式" icon="refresh" subtitle="在 CI 作業中使用您自己的機器進行建置，並由代理程式審查。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="在自己的伺服器上架設 Hub" icon="server" subtitle="從一台全新的 Linux 伺服器開始，完成 HTTPS、管理員帳號與兩個 Worker 的設定。" >}}
  {{< card link="/docs/guides/build-an-app/" title="以 LeapMux 為基礎開發應用程式" icon="code" subtitle="註冊您自己的應用程式、取得權杖，並發出第一個呼叫。" >}}
{{< /cards >}}
