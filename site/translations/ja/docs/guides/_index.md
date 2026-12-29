---
title: "ガイド"
description: "1つのタスクの手順を最初から最後まで説明します。エージェントの並列実行、変更のレビュー、ページの修正、統合した作業の検証、CIからのエージェントの実行、Hubの運用、アプリの作成を取り上げます。"
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

各ガイドでは、1つのタスクの手順を最初から最後まで説明します。LeapMuxでまだエージェントを起動したことがない場合は、「[クイックスタート](/docs/getting-started/quick-start/)」から始めてください。

## エージェントと作業する {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="エージェントを並列で実行する" icon="view-grid" subtitle="1つのタスクを、それぞれ専用のworktreeを使う2つのエージェントに分担させ、結果をマージします。" >}}
  {{< card link="/docs/guides/review-a-change/" title="変更をレビューしてコメントを送る" icon="document-text" subtitle="差分を読み、特定の行をコメント付きで送り返し、コミットします。" >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="ページの要素を指定して修正する" icon="globe-alt" subtitle="開発サーバーのページで問題のある箇所をクリックし、エージェントに送ります。" >}}
  {{< card link="/docs/guides/second-opinion-review/" title="セカンドオピニオンを得る" icon="users" subtitle="別の会社のエージェントに変更をレビューさせます。" >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="マージ前に並列作業を検証する" icon="check-circle" subtitle="複数のブランチの変更を統合してテストします。ブランチ自体は変更しません。" >}}
{{< /cards >}}

## 自動化と運用 {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="オートメーションを作成する" icon="clock" subtitle="自分のマシンで、スケジュールに従って、またはチェックが失敗したときにエージェントを実行します。" >}}
  {{< card link="/docs/guides/automations-and-roles/" title="ロールを使って定期作業を自動化する" icon="sparkles" subtitle="リポジトリのロール、起動時のデフォルト、共有メモリ、オートメーションを組み合わせて、CI対応、ダイジェスト送信、プルリクエストのトリアージを自動化します。" >}}
  {{< card link="/docs/guides/run-in-ci/" title="CIからエージェントを実行する" icon="refresh" subtitle="CIジョブで、自分のマシンを使ってビルドし、エージェントからレビューを受けます。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="自分のサーバーでHubを運用する" icon="server" subtitle="初期状態のLinuxサーバーから始めて、HTTPS、管理者、2つのWorkerを用意します。" >}}
  {{< card link="/docs/guides/build-an-app/" title="LeapMuxと連携するアプリを作る" icon="code" subtitle="独自のアプリを登録し、トークンを取得して、最初のAPI呼び出しを行います。" >}}
{{< /cards >}}
