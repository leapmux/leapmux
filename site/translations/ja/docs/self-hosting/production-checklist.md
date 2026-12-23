---
title: "本番環境のチェックリスト"
description: "チームで使い始める前にLeapMux Hubを確認します。アカウント、データベース、管理者、HTTPS、サインイン、Worker、バックアップ、監視の項目があります。"
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

ほかの人がHubを使い始める前に、このチェックリストを確認してください。各項目には、満たすべき条件と、説明ページへのリンクがあります。

Hubがまだない場合は、「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」から始めてください。このガイドに従うと、「ガイドに記載」と示した項目が完了します。最初の3つのセクションは、順序が重要です。管理者がいない新しいHubは、最初に開いた人のものになるためです。

```mermaid
flowchart LR
    People["ブラウザー、LeapMux Desktop、<br/>leapmuxコマンド"]
    Workers["Worker"]
    subgraph Server["Hubのサーバー"]
        Proxy["リバースプロキシ<br/>ポート80と443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("データベースと<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Workerも含めて、すべての接続はプロキシを経由します。Workerはポートを開く必要がありません。プロキシを経由しない限り、Hubには接続できません。

## サーバーを準備する {#prepare-the-server}

- [ ] **アカウント:** Hubは専用のアカウントで動作し、`root`で動作することはありません。このアカウントに`sudo`が必要なのは、サービスをインストール、起動、再起動するときだけです。作業の後にこの権限を取り除いてあります。（ガイドに記載）
- [ ] **データベース:** サーバーが1台の場合は、SQLiteで十分です。マネージドバックアップを使いたい場合は、PostgreSQLを選んでください。LeapMuxには、後でデータを移すコマンドがありません。「[データベースを選ぶ](/docs/self-hosting/configuration/#choose-a-database)」を参照してください。
- [ ] **アドレス:** 設定ファイルの`listen`が`127.0.0.1:4327`になっていて、Hubに接続できるのはプロキシだけです。（ガイドに記載）
- [ ] **ディスク上のシークレット:** 設定ファイルにデータベースのパスワードがある場合、ファイルのモードは`0600`です。`encryption.key`は、LeapMux自身が保護します。

## Hubを公開する前に {#before-the-hub-is-reachable}

- [ ] **管理者:** 最初の管理者を作成してあります。[`leapmux recover create-admin`](/docs/self-hosting/recover/)で作成してください。設定ファイルで別のデータベースまたはデータディレクトリを選択している場合は、`--config <file>`を追加してください。（ガイドに記載）
- [ ] **自動起動:** サービスに`--startup=boot`を設定してあります。サーバーを一度再起動し、Hubが再び動作していることを`leapmux daemon hub status`で確認してください。「[サービスとして実行する](/docs/self-hosting/services/)」を参照してください。（ガイドに記載）

## HTTPS {#https}

- [ ] **プロキシ:** HubにはHTTPS対応の専用のホスト名があり、プロキシは`/metrics`をブロックしています。「[リバースプロキシ](/docs/self-hosting/reverse-proxy/)」を参照してください。（ガイドに記載）
- [ ] **Hubの設定:** **Public base URL**、**Secure cookies**、**Trusted reverse proxies**を、[この順序で](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)設定してあります。最後の設定がないと、Hubにはすべてのユーザーのアドレスがプロキシのアドレスに見えるため、1人がパスワードを間違え続けると、全員がサインインできなくなることがあります。（ガイドに記載）

## ユーザー {#people}

- [ ] **アカウント:** ユーザーがアカウントを取得する方法を決めてあります。サインアップは、デフォルトではオフです。[自分でアカウントを作成する](/docs/self-hosting/admin-cli/)か、[サインインプロバイダー](/docs/self-hosting/sign-in-providers/)を使うか、**Preferences → Administration → Sign-Up & Access**で**Open sign-up**をオンにしてください。
- [ ] **2人目の管理者:** 1人目の管理者が対応できない場合に備えて、`leapmux admin user grant-admin <user>`で別のユーザーに管理者権限を付与してあります。
- [ ] **メール:** ユーザーが、忘れたパスワードを自分で再設定できるようにする必要がある場合は、Hubがメールを送信できるように設定してあります。**Preferences → Administration → Email (SMTP)**\ で**SMTP relay**を設定してください。
- [ ] **セキュリティ:** [管理者向けのチェックリスト](/docs/security/authentication/)と、[Hubから見える情報](/docs/security/trust-model/)を確認済みです。
- [ ] **Worker:** Workerは1つのアカウントだけに属するため、[各自が自分のWorkerを登録](/docs/machines/outbound-worker/)します。サーバーでは、各Workerに`--startup=boot`を設定します。
- [ ] **エージェントの権限:** `root`として動作するWorkerはありません。各Workerのアカウントは、パスワードなしでは`sudo`を使えません。使えると、そのマシンのすべてのエージェントが[`root`になれる](/docs/security/trust-model/#what-an-agent-can-reach)ためです。（ガイドに記載）

## 運用 {#operation}

- [ ] **バックアップ:** ジョブが、データベースと`encryption.key`を一緒にコピーし、暗号化して別のマシンに保存しています。テストとして、コピーを1つ復元してあります。エージェントとの会話はHubにはないため、Workerもバックアップしてください。「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」を参照してください。
- [ ] **稼働状況:** 監視ツールが[`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)にリクエストを送信し、応答が`200`でない場合に通知します。[LeapMuxはクラッシュ後にサービスを再起動しない](/docs/self-hosting/services/#after-a-crash)ため、この監視が必要です。
- [ ] **メトリクス:** Prometheusが、サーバー上で`http://127.0.0.1:4327/metrics`を読み取っています。まず、次のメトリクスを監視してください。
  - `leapmux_active_workers`: 接続中のWorkerの数
  - `leapmux_connections_refused_total`: Hubが拒否した接続の数（ユーザーが上限に達した場合など）
  - `leapmux_sendq_pool_overcommits_total`: 増え続ける場合は、[低速な接続のためのメモリ](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)が不足しています。
- [ ] **ログ:** Hubは、現在の起動分と、その前の10回の起動分のログを保持します。保持するのは、[1回の起動につき最大12 MiB](/docs/self-hosting/services/#check-status-and-logs)です。それ以上必要な場合は、別のシステムにログを収集してください。

## 結果をテストする {#test-the-result}

自分のコンピューターで、Hubのホスト名を指定して次のコマンドを実行してください。

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

最初のコマンドは`ok`を出力します。2つ目のコマンドは`404`または`403`を出力します。最後のコマンドは、メッセージがWorkerとの間を往復する時間を出力します。

## 関連ページ {#related}

- [サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/): Hubが起動しない場合や、Hubに接続できない場合の対処方法です。
- [コンテナーで実行する](/docs/self-hosting/containers/): 同じHubを、DockerまたはComposeで実行します。
- [設定リファレンス](/docs/self-hosting/configuration-reference/): すべてのキー、ヘルスチェック用エンドポイント、メトリクスの一覧です。
