---
title: "エージェント"
description: "LeapMuxでコーディングエージェントを使う方法を説明します。起動、チャット、メッセージのキュー、承認リクエストへの応答、再起動とフォーク、コストの確認を扱います。"
type: docs
weight: 3
sidebar:
  open: false
source_blob: 38c0fcf488f4e4eb8fbda05614fd6d0da57c37a8
---

エージェントのタブでは、Claude CodeやCodexなど、コーディングエージェントの実際のコマンドラインプログラムが動作します。LeapMuxは、その会話、ツール呼び出し、質問を表示します。エージェントは、マシンにインストール済みのプログラムと、既存のサインインをそのまま使用します。

LeapMuxは、{{< agent-provider-count >}}種類のエージェントに対応しています。各エージェントのセットアップ方法と、使用できる機能については、[エージェントのページ](/agents/)を参照してください。

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="エージェントを起動する" icon="play" subtitle="フォルダー、エージェント、モデルを選択し、最初のメッセージを送ります。" >}}
  {{< card link="/docs/agents/chat/" title="エージェントとチャットする" icon="chat" subtitle="ファイルの送信、エージェントの停止、作業内容の確認、モデルの変更ができます。" >}}
  {{< card link="/docs/agents/side-chats/" title="サイドチャットで質問する" icon="question-mark-circle" subtitle="会話はそのままで、コードや返信について質問します。" >}}
  {{< card link="/docs/agents/input-queue/" title="メッセージのキューへの追加、予約、実行中のターンへの指示" icon="clock" subtitle="エージェントの作業中でも、メッセージをすぐに送ったり、後で送るように予約したりできます。" >}}
  {{< card link="/docs/agents/permissions/" title="権限と承認" icon="shield-check" subtitle="エージェントが確認を求める理由と、その頻度を増減する方法を説明します。" >}}
  {{< card link="/docs/agents/restart-and-fork/" title="再起動、再開、フォーク" icon="refresh" subtitle="新しいバージョンを読み込んだり、以前のセッションを続けたり、別の方向を試したりします。" >}}
  {{< card link="/docs/agents/transcript-navigation/" title="長いチャットで目的の場所を見つける" icon="view-list" subtitle="プロンプト、エラー、最初の新着メッセージに移動します。" >}}
  {{< card link="/docs/agents/usage/" title="使用量と上限" icon="chart-bar" subtitle="トークン数、コスト、プランの上限を確認します。" >}}
  {{< card link="/docs/agents/hermes-gateway/" title="Hermesゲートウェイを再起動する" icon="server" subtitle="Hermesのタブのセッションを実行するサービスを再起動します。" >}}
{{< /cards >}}
