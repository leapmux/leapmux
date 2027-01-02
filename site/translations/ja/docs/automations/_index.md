---
title: "オートメーション"
description: "スケジュールに従って、またはチェックが失敗したときにエージェントを起動したり、ターミナルでコマンドを実行したりできます。実行履歴やクリーンアップの確認方法と、エージェントによる変更の復元方法を説明します。"
type: docs
weight: 5
sidebar:
  open: false
source_blob: 0a06b7f5217adb1f038ae307f4c934bcc0e262c1
---

**Automation**（オートメーション）は、自分のいずれかのマシンでエージェントを起動したり、ターミナルでコマンドを実行したりする機能です。スケジュール、チェック、Webhookのいずれでも実行を開始できます。各オートメーションは左サイドバーに専用のワークスペースを持ち、実行の一覧を保持します。

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="オートメーションを作成する" icon="clock" subtitle="マシン、フォルダー、スケジュールやチェック、条件、通知のオプションを設定します。" >}}
  {{< card link="/docs/automations/checks/" title="チェックと条件" icon="terminal" subtitle="適切な終了コードとシェルを使ってチェックコマンドやOnly if条件を書く方法と、検証済みの例を紹介します。" >}}
  {{< card link="/docs/automations/runs/" title="実行、クリーンアップ、エージェントによる変更" icon="collection" subtitle="実行の確認、ディスクに残す件数の制御、エージェントによる変更の復元方法を説明します。" >}}
  {{< card link="/docs/guides/automations-and-roles/" title="ロールを使って定期作業を自動化する" icon="sparkles" subtitle="リポジトリのロール、起動時のデフォルト、共有メモリ、3つのオートメーションYAMLの例を組み合わせた一連のガイドです。" >}}
{{< /cards >}}
