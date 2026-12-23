---
title: "コマンドラインとスキル"
description: "leapmuxコマンドを使って、シェルやスクリプトからLeapMuxを操作したり、ほかのマシンでコマンドを実行したり、エージェント自身がLeapMuxを使えるようにしたりできます。"
type: docs
weight: 7
sidebar:
  open: false
source_blob: 23bc55ef60e36e166b289b63088ebaeff948b1e8
---

`leapmux`コマンドを使うと、アプリで行う操作をシェルで実行できます。このコマンドは、自分のターミナルでもスクリプトでも使えます。エージェントも、ほかのエージェントを起動するときなどに使います。初めて使う場合は、「[コマンドラインを使う](/docs/cli/cli-guide/)」から始めてください。

{{< cards >}}
  {{< card link="/docs/cli/cli-guide/" title="コマンドラインを使う" icon="terminal" subtitle="コマンドを使えるようにし、サインインして、最初のコマンドを実行し、出力を読み取ります。" >}}
  {{< card link="/docs/cli/developer-tools/" title="開発者ツールをセットアップする" icon="adjustments" subtitle="コマンド、補完機能、スキルを各マシンにインストールします。" >}}
  {{< card link="/docs/cli/waits-and-events/" title="エージェント、ターミナル、イベントを待つ" icon="refresh" subtitle="エージェントの準備ができたらスクリプトを続行したり、返信をJSONで受け取ったり、イベントに応じて処理を実行したりできます。" >}}
  {{< card link="/docs/cli/remote-commands/" title="別のマシンでコマンドを実行する" icon="server" subtitle="プログラムを実行したり、ファイルをコピーしたり、SSHでマシンを使ったりできます。" >}}
  {{< card link="/docs/cli/inside-a-tab/" title="タブの中で使うコマンド" icon="template" subtitle="タブがコマンドに提供するものと、一時ファイルの保存場所を確認します。" >}}
  {{< card link="/docs/cli/agent-browser/" title="エージェントにブラウザーを使わせる" icon="globe-alt" subtitle="ページを開き、読み取り、クリックや入力を行い、結果を確認します。" >}}
  {{< card link="/docs/cli/agent-skills/" title="Agent Skills" icon="sparkles" subtitle="1つのエージェントが、タスクを分割したり、レビューを依頼したり、作業を別のエージェントに引き継いだりできるようにします。" >}}
{{< /cards >}}

フラグ、終了コード、変数を調べるには、「[コマンドリファレンス](/docs/reference/commands/)」と「[CLIリファレンス](/docs/reference/cli-reference/)」を使ってください。
