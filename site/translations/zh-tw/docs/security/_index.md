---
title: "安全性"
description: "LeapMux 伺服器看得到與看不到哪些資料、登入與權杖的運作方式、各項機密資訊的儲存位置，以及裝置遭竊時的處理方式。"
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

本區段的頁面適合架設與維護 Hub 的人，以及負責審查 Hub 的人閱讀。如果您只在一台電腦上使用 LeapMux，只需閱讀 [Solo 模式](/docs/security/trust-model/#solo-mode)區段即可。

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="信任模型" icon="shield-check" subtitle="Hub 看得到與看不到哪些資料，以及加密無法防範哪些風險。" >}}
  {{< card link="/docs/security/authentication/" title="登入與權限提升" icon="key" subtitle="誰可以登入、LeapMux 為何會再次要求驗證，以及存取權的有效期間。" >}}
  {{< card link="/docs/security/end-access/" title="終止存取權" icon="shield-exclamation" subtitle="裝置遭竊後的處理方式，以及如何終止特定一種存取權。" >}}
  {{< card link="/docs/security/encryption-and-data/" title="加密與資料" icon="database" subtitle="所有存放資料的檔案與資料表、各自的保護方式，以及如何輪替金鑰。" >}}
  {{< card link="/docs/security/cryptography/" title="密碼學" icon="lock-closed" subtitle="加密連線的交握、演算法、限制與金鑰格式。" >}}
{{< /cards >}}

若要回報安全漏洞，請依照[安全性政策](https://github.com/leapmux/leapmux/blob/main/SECURITY.md)的說明進行。請勿建立公開的 issue。
