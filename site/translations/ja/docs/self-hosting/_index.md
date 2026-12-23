---
title: "セルフホスト"
description: "チームまたは自分のマシン向けにLeapMux Hubを運用する方法を説明します。セットアップ、HTTPSでの公開、アカウントとWorkerの管理、バックアップ、アップグレードを扱います。"
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

このセクションは、Hubを運用する人を対象としています。Hubは、チームのメンバーや自分のマシンが接続するサーバーです。LeapMux Desktopまたは`leapmux up`を使い、1台のコンピューターでLeapMuxを利用する場合は、読む必要はありません。

まず、「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」から始めてください。初期状態のサーバーから始めて、HTTPSに対応したHubと2つのWorkerを用意するまでの手順を説明しています。その後、ほかの人がサインインする前に、「[本番環境のチェックリスト](/docs/self-hosting/production-checklist/)」を使って確認してください。

## Hubをセットアップして実行する {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="本番環境のチェックリスト" icon="check-circle" subtitle="チームがHubを使い始める前に満たしておく条件を確認します。" >}}
  {{< card link="/docs/self-hosting/run-modes/" title="実行モード" icon="server" subtitle="hub、worker、solo、devの各モードで動作するものと、サインインが必要なユーザーを確認します。" >}}
  {{< card link="/docs/self-hosting/services/" title="サービスとして実行する" icon="play" subtitle="ログイン時またはシステム起動時の自動起動、状態、ログ、保存された設定を扱います。" >}}
  {{< card link="/docs/self-hosting/containers/" title="コンテナーで実行する" icon="cube" subtitle="DockerとCompose、エージェントを追加した独自のイメージ、実行ユーザーを扱います。" >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="アップグレード、バックアップ、削除" icon="refresh" subtitle="データの保存、新しいバージョンのインストール、古いバージョンへの戻し方を説明します。" >}}
{{< /cards >}}

## Hubを設定する {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="設定" icon="cog" subtitle="オプションを設定する場所、優先される値、データベースの選び方を説明します。" >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="設定リファレンス" icon="document-text" subtitle="すべてのオプション、設定、ヘルスチェック用エンドポイント、メトリクスの一覧です。" >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="リバースプロキシ" icon="globe-alt" subtitle="Caddy、nginx、Traefik、HAProxy、ApacheのいずれかでHTTPSに対応します。" >}}
{{< /cards >}}

## ユーザーとマシンを管理する {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Workerを管理する" icon="chip" subtitle="スクリプトからのマシンの登録と、マシンの移動・削除を行います。" >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Workerのブラウザー対応" icon="desktop-computer" subtitle="ブラウザータブを使えるようにマシンを準備します。" >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="サインインプロバイダー" icon="key" subtitle="GitHub、Google、Apple、または会社のアカウントでサインインできるようにします。" >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="アプリの認可" icon="shield-check" subtitle="ユーザーにアクセスを要求できるアプリを決めます。" >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="稼働中のHubを管理する" icon="terminal" subtitle="アカウントの作成、セッションの終了、トークンの発行を行います。" >}}
  {{< card link="/docs/self-hosting/recover/" title="アクセスを回復する" icon="support" subtitle="最初の管理者を作成するときや、誰もサインインできないときに使います。" >}}
{{< /cards >}}

Hubをほかの人に公開する前に、「[信頼モデル](/docs/security/trust-model/)」も読んでください。Hubから見える情報を説明しています。

## 項目ごとの変更場所 {#where-to-change-what}

LeapMuxを管理する手段は3つあります。アプリと`leapmux admin`を使うには、稼働中のHubと、サインインできる管理者が必要です。`leapmux recover`には、どちらも必要ありません。サーバー上で、Hubのファイルを直接操作します。

| 作業 | アプリでの操作 | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| サインアップ、メール、上限など、Hubの設定を変更する | **Preferences → Administration** | `settings`、`captcha`、`rate-limit` | 不可 |
| 待ち受けアドレスを確認する | `solo`モードの場合に限り、**Network Access** | `network status` | 不可 |
| サインインプロバイダーをセットアップする | 不可 | `idp` | 不可 |
| すべてのユーザー向けのアプリを管理する | **Hub-Wide Apps** | `app` | 不可 |
| アカウントを作成、変更、削除する | 不可 | `user` | 最初の管理者を作成する`create-admin`と、`reset-password` |
| ほかのユーザーのセッションとトークンを無効にする | 不可 | `session`、`api-token`、`delegation-token` | 不可 |
| Workerと登録キーを管理する | 自分のものに限り、**Workers**セクション | すべてのユーザーを対象とする`worker` | 不可 |
| 暗号化鍵を変更する | 不可 | 不可 | `encryption-key` |
| データベーススキーマを確認または更新する | 不可 | 不可 | `db` |

`hub`モードと`dev`モードでは、待ち受けアドレスを[設定ファイル](/docs/self-hosting/configuration/)で変更します。
