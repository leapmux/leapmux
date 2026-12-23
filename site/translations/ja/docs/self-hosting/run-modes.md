---
title: "実行モード"
description: "leapmuxコマンドの4つのモード（hub、worker、solo、dev）を比較します。各モードで動作する要素、サインインが必要なユーザー、使える機能を説明します。"
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

`leapmux`コマンドには、4つのモードがあります。LeapMuxのどの要素がマシンで動作し、誰がサインインする必要があるかは、モードによって決まります。このページでは、サーバーを運用する人のために、各モードを比較します。

自分用にLeapMuxを実行する方法だけを知りたい場合は、代わりに「[構成を選ぶ](/docs/getting-started/choose-a-setup/)」を読んでください。

## 4つのモード {#the-four-modes}

| モード | 動作するもの | 用途 |
| --- | --- | --- |
| `hub` | ユーザーがサインインするサーバー。エージェントは実行しません。 | チーム、またはファイアウォールの内側にある自分のマシン |
| `worker` | エージェントとターミナルを実行し、Hubに接続するプログラム | コードがある各マシン |
| `solo` | HubとWorkerを1つにまとめた、1人用のプログラム | 自分のコンピューター |
| `dev` | HubとWorkerを1つにまとめた、アカウント機能のあるプログラム | テスト、またはすべてを1つのコンテナーで実行する場合 |

モードを指定してLeapMuxを起動するには、`leapmux daemon <mode> start`を実行します。たとえば、次のように実行します。

```bash
leapmux daemon hub start
```

`leapmux up`と`leapmux down`は、それぞれ`leapmux daemon solo start`と`leapmux daemon solo stop`の短縮形です。起動したLeapMuxは、[バックグラウンドサービス](/docs/self-hosting/services/)として動作します。[コンテナー](/docs/self-hosting/containers/)では、環境変数`LEAPMUX_MODE`でモードを選択します。

{{< callout type="warning" >}}
`hub`モードまたは`dev`モードの新しいHubは、最初に開いた人のものになります。また、どちらのモードも、デフォルトではマシンのすべてのネットワークで待ち受けます。Hubを起動する前に、[管理者を作成](/docs/self-hosting/recover/#create-the-first-administrator)してください。
{{< /callout >}}

## ネットワークとサインイン {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| 待ち受けアドレス | `:4327`（すべてのネットワーク） | なし | `127.0.0.1:4327`（このコンピューターだけ） | `:4327`（すべてのネットワーク） |
| Webブラウザーでのサインイン | アカウント | | アカウント`solo`のパスワード（最初にアクセスしたときに設定します） | アカウント |
| 同じコンピューターでのローカルソケット経由のサインイン | アカウント | | 不要 | アカウント |
| 再起動なしでのアドレスの追加 | 不可 | | 可能（**Network Access**） | 不可 |

`solo`のローカルソケットを使えるのは、LeapMuxを実行しているOSアカウントだけです。SoloモードのLeapMux Desktopはこのソケットを使い、デフォルトではネットワークポートを開きません。別のデバイスから`solo`のインスタンスに接続する方法については、「[スマートフォンや別のコンピューターで使う](/docs/machines/phone-and-other-devices/)」を参照してください。

## 各モードの機能 {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| 登録不要の専用Worker | なし | あり | あり |
| [ほかのWorker](/docs/machines/outbound-worker/)の接続 | 可能 | 可能 | 可能 |
| 複数のアカウント | 可能 | 不可 | 可能 |
| 新しいユーザーによるサインアップ | デフォルトでオフ | 不可 | デフォルトでオン |
| [パスキー](/docs/security/authentication/)と[サインインプロバイダー](/docs/self-hosting/sign-in-providers/) | 対応 | 非対応 | 対応 |
| メール、アカウントの回復、ボット対策 | 対応 | 非対応 | 対応 |
| [アプリからのアクセス](/docs/self-hosting/app-authorization/) | 対応 | 対応 | 対応 |
| [PostgreSQL、MySQL、そのほかのデータベース](/docs/self-hosting/configuration/) | 対応 | 対応 | 対応 |

複数の人で使う場合は、`hub`を使い、Workerは別のマシンで実行してください。`dev`モードでは、エージェントがHubと同じOSアカウントで動作するため、Hubのデータベースと鍵を読み取れてしまいます。

## 各モードのファイル {#files-of-each-mode}

各モードには、専用の設定ファイルとデータディレクトリがあります。

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- 設定ファイルは省略できます。詳しくは、「[設定](/docs/self-hosting/configuration/)」で説明しています。
- `solo`と`dev`では、データディレクトリの中に`hub/`と`worker/`の各ディレクトリがあります。データをコピーまたは移動するときは、両方を一緒に扱ってください。
- データディレクトリは、1つのモードに属します。`solo`のデータを使って`hub`を起動することはできません。データを変換するコマンドもありません。

Windowsも含めたすべてのパスの一覧は、「[CLIリファレンス](/docs/reference/cli-reference/)」にあります。

## 関連ページ {#related}

- [自分のサーバーでHubを運用する](/docs/guides/host-a-hub/): `hub`と2つのWorkerを、最初から最後までセットアップします。
- [サービスとして実行する](/docs/self-hosting/services/): 各モードの自動起動、状態、ログ、設定について説明しています。
- [設定リファレンス](/docs/self-hosting/configuration-reference/): 各モードのすべてのオプションの一覧です。
- [`leapmux daemon`](/docs/reference/commands/daemon/): 各モードのすべてのコマンドとフラグの一覧です。
