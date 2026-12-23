---
title: "ドキュメント"
description: "LeapMuxで最初のコーディングエージェントを実行し、次の作業に必要なページを見つけます。マシンの追加、コマンドライン、チーム用のサーバー、問題の解決方法を説明しています。"
type: docs
weight: 1
toc: false
source_blob: 56233ac8a270b0610918e8db41432e59fecedd96
---

LeapMuxを使うと、自分のコンピューターで複数のコーディングエージェントを並べて実行し、デスクトップアプリまたはWebブラウザーで表示できます。初めて使う場合は、ここから始めてください。

{{< cards cols="1" >}}
  {{< card link="/docs/getting-started/quick-start/" title="このコンピューターで2つのエージェントを実行する" icon="sparkles" subtitle="LeapMuxをインストールし、1つのリポジトリで2つのエージェントにタスクを任せ、結果をレビューします。所要時間は約5分です。" >}}
{{< /cards >}}

## 目的から探す {#start-from-your-task}

{{< cards >}}
  {{< card link="/docs/getting-started/choose-a-setup/#more-machines" title="別のマシンを追加する" icon="server" subtitle="サーバーや2台目のコンピューターでエージェントを実行します。SSHで接続できるマシンも、ファイアウォールの内側にあるマシンも使えます。" >}}
  {{< card link="/docs/machines/phone-and-other-devices/" title="スマートフォンやタブレットで使う" icon="device-mobile" subtitle="別のデバイスのブラウザーで、同じエージェントを開きます。" >}}
  {{< card link="/docs/getting-started/migrating/" title="tmuxなどのツールから移行する" icon="switch-horizontal" subtitle="現在の作業をLeapMuxで行う方法を確認します。" >}}
  {{< card link="/docs/cli/cli-guide/" title="コマンドラインを使う" icon="terminal" subtitle="スクリプトからエージェントを起動し、完了を待ち、返信を読み取ります。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="チーム用にLeapMuxを運用する" icon="users" subtitle="HTTPSに対応し、ユーザーごとにアカウントを持つサーバーをセットアップします。" >}}
  {{< card link="/docs/troubleshooting/" title="問題を解決する" icon="question-mark-circle" subtitle="画面の表示から問題を特定し、最初に確認すべき点を調べます。" >}}
{{< /cards >}}

## すべてのセクション {#all-sections}

- [はじめに](/docs/getting-started/): LeapMuxをインストールし、最初のエージェントを実行して、構成を選びます。
- [ガイド](/docs/guides/): レビューやCIジョブなど、1つのタスクを最初から最後まで行います。
- [エージェント](/docs/agents/): エージェントを起動し、チャットし、質問に答え、使用量を確認します。
- [Workspace](/docs/workspace/): タブとtileを配置し、worktree、ファイル、ターミナル、ブラウザータブを使います。
- [マシンとデバイス](/docs/machines/): マシンを追加し、何が動き続けるかを確認します。
- [環境設定とアカウント](/docs/preferences/): 設定、ショートカット、サインイン方法を変更します。
- [コマンドラインとスキル](/docs/cli/): `leapmux`コマンドを使い、エージェントにその使い方を教えます。
- [セルフホスト](/docs/self-hosting/): ほかの人が使えるように、サーバーでLeapMuxを実行します。
- [セキュリティ](/docs/security/): 暗号化で保護されるものと、保護されないものを確認します。
- [トラブルシューティング](/docs/troubleshooting/): 問題の原因を見つけます。
- [リファレンス](/docs/reference/): コマンド、エージェントの機能、用語を調べます。

コーディングエージェントは、このドキュメントをMarkdownとして読み取れます。すべてのページの一覧である[llms.txt](/llms.txt)をエージェントに渡してください。
