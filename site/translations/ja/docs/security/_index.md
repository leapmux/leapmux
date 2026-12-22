---
title: "セキュリティ"
description: "LeapMuxのサーバーから見えるものと見えないもの、サインインとトークンの仕組み、各シークレットの保存場所、デバイスを盗まれたときの対処を説明します。"
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

このセクションは、Hubを運用する人と、Hubのセキュリティを審査する人に向けたものです。1台のコンピューターだけでLeapMuxを使う場合は、「[Soloモード](/docs/security/trust-model/#solo-mode)」だけを読めば十分です。

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="信頼モデル" icon="shield-check" subtitle="Hubから見えるものと見えないもの、暗号化では防げないものを説明します。" >}}
  {{< card link="/docs/security/authentication/" title="サインインと権限の昇格" icon="key" subtitle="サインインできる人、LeapMuxが本人確認を再度求める理由、アクセス権の有効期間を説明します。" >}}
  {{< card link="/docs/security/end-access/" title="アクセス権を取り消す" icon="shield-exclamation" subtitle="盗難に遭ったときの対処と、アクセス権を種類ごとに取り消す方法を説明します。" >}}
  {{< card link="/docs/security/encryption-and-data/" title="暗号化とデータ" icon="database" subtitle="データを保存するすべてのファイルとテーブル、それぞれの保護方法、鍵のローテーション方法を説明します。" >}}
  {{< card link="/docs/security/cryptography/" title="暗号技術" icon="lock-closed" subtitle="暗号化されたチャネルのハンドシェイク、アルゴリズム、制限、鍵の形式を説明します。" >}}
{{< /cards >}}

脆弱性を報告する場合は、[セキュリティポリシー](https://github.com/leapmux/leapmux/blob/main/SECURITY.md)に従ってください。公開のissueは作成しないでください。
