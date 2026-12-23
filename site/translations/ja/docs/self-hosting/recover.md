---
title: "アクセスを回復する"
description: "leapmux recoverを使って、LeapMux Hubの最初の管理者の作成、誰もサインインできないときのパスワードの再設定、鍵やデータベースの修復を行う方法を説明します。"
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover`は、サインインせずにHubを修復するコマンドです。最初の管理者を作成するときや、サインインできる管理者がいないときに使います。Hubが稼働していて、管理者がサインインできる間は、代わりに[`leapmux admin`](/docs/self-hosting/admin-cli/)を使ってください。

これらのコマンドは、データベースと鍵ファイルを直接開きます。Hubのホストで、Hubを実行しているOSアカウントを使って実行してください。このアカウントを使える人は誰でもHubを制御できるため、アカウントへのアクセスを制限してください。

## Hubを選択する {#select-the-hub}

どのコマンドも、正しいデータベースを見つける必要があります。指定するオプションは、Hubの実行方法によって異なります。

| Hub | 各コマンドに追加するオプション |
| --- | --- |
| `leapmux daemon hub`（デフォルトのデータディレクトリと、デフォルトのデータベースであるSQLite） | なし |
| `leapmux daemon hub`（設定ファイルで`data_dir`、`storage`、または`encryption_key_path`を設定している場合） | `--config <file>` |
| `leapmux daemon hub`（独自の`--data-dir`を指定している場合） | 同じ`--data-dir` |
| `leapmux up`、またはSoloモードのLeapMux Desktop | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **`--config`を指定しない場合:** コマンドは、データディレクトリの`hub.db`と`encryption.key`を開きます。デフォルトの設定ファイル（`~/.config/leapmux/hub/hub.yaml`など）または`LEAPMUX_HUB_`で始まる環境変数が、別のデータベース、鍵ファイル、またはデータディレクトリを選択している場合、コマンドは停止します。メッセージには、代わりに実行すべきコマンドがそのまま表示されます。`listen`など、ほかのオプションだけを設定した設定ファイルが原因で、コマンドが停止することはありません。
- **`--config`を指定する場合:** コマンドは、Hubと同じように、設定ファイルと`LEAPMUX_HUB_`で始まる環境変数を読み取ります。PostgreSQL、MySQL、またはほかのデータベースサーバーを使うHubを操作する方法は、これだけです。SoloモードとDevモードでは、Hubのファイルが`hub/`にあるため、`--data-dir`も追加してください。

コマンドは、別の場所にある設定ファイルや、`leapmux daemon hub start`に指定したストレージのフラグを認識しません。その設定ファイルを`--config`で指定するか、先にフラグを設定ファイルに書き込んでください。

{{< callout type="warning" >}}
SoloモードとDevモードでは、Hubのファイルは、データディレクトリ内の`hub/`ディレクトリに保存されます。

その1つ上の、`/hub`が付かないディレクトリは、正しい場所ではありません。そこを指定するとコマンドは停止し、代わりに実行すべきコマンドがメッセージにそのまま表示されます。
{{< /callout >}}

## 最初の管理者を作成する {#create-the-first-administrator}

新しいHubでは、ほかの人が接続できるようになる前に、この操作を行ってください。行わないと、最初にHubを開いた人が管理者になります。

```bash
leapmux recover create-admin alice
```

コマンドを実行すると、パスワードの入力を求められ、`Created administrator "alice"`というメッセージと、アカウントを保存したデータベースが出力されます。このコマンドは、Hubを初めて起動する前にも、Hubの稼働中にも使えます。その後、ブラウザーでこのアカウントを使ってサインインしてください。

- スクリプトでは、`--password-stdin`を使って、標準入力からパスワードを渡してください。`--password`に指定したパスワードは、マシンのほかのユーザーに見えます。
- 管理者がすでにいる場合、このコマンドは実行できません。ほかのアカウントは、[`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account)で作成してください。

## パスワードを再設定する {#reset-a-password}

{{< callout type="warning" >}}
この操作を行うと、アカウントのすべてのパスキーが削除され、すべてのセッションとすべてのアプリの認証情報が無効になります。
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

コマンドを実行すると、新しいパスワードの入力を求められます。Hubを停止する必要はありません。稼働中のHubは、数秒以内に古いセッションを終了します。

Soloモードのアカウント名は`solo`です。

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## すべてのコマンド {#all-commands}

| コマンド | Hubの稼働中の実行 | 機能 |
| --- | --- | --- |
| `create-admin <username>` | 可能 | 最初の管理者を作成します。 |
| `reset-password <user>` | 可能 | 新しいパスワードを設定し、アカウントの既存のアクセスをすべて無効にします。 |
| `encryption-key rotate` | 可能。コマンドの実行後にHubを再起動してください。 | `encryption.key`に新しい鍵バージョンを追加します。 |
| `encryption-key reencrypt` | 可能。ただし、先に`rotate`を実行し、Hubを再起動しておく必要があります。 | すべてのデータを最新の鍵バージョンに移行します。 |
| `encryption-key remove <version>` | 可能。コマンドの実行後にHubを再起動してください。 | どのデータも保護していない古い鍵バージョンを削除します。 |
| `encryption-key rotate-pepper --yes` | 可能。次の再起動から有効になります。 | Hubのすべての認証情報を無効にします。 |
| `db path` | 可能 | SQLiteファイルのパスを出力します。Hubが別のデータベースを使っている場合も、このパスを出力します。 |
| `db version` | 可能 | データベーススキーマの現在のバージョンと、最新のバージョンを出力します。 |
| `db migrate` | 先にHubを停止してください。 | スキーマを最新のバージョンに更新します。Hubは起動のたびにこの処理を行うため、このコマンドが必要になることはほとんどありません。 |

鍵に関するコマンドの完全な手順は、「[暗号化鍵をローテーションする](/docs/security/encryption-and-data/#rotate-the-encryption-key)」と「[すべての認証情報を一度に失効させる](/docs/security/encryption-and-data/#end-every-credential-at-once)」にあります。すべてのフラグの一覧は、[`leapmux recover`](/docs/reference/commands/recover/)にあります。

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>`に古いバージョンを指定すると、そのスキーマに戻り、データが削除される場合があります。`--to 0`を指定すると、すべてのテーブルが削除されます。どちらも、`--yes`を追加しない限り実行されません。先に[バックアップ](/docs/self-hosting/upgrade-backup-remove/)を作成してください。
{{< /callout >}}

## 問題が起きた場合 {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`:** Hubは、このコマンドとは別のデータベースを使っています。ヒントに表示されたコマンドを実行してください。
- **`encryption key file ... is missing, but the database already contains encrypted data`:** `create-admin`が、既存のデータベース用に新しい鍵を作成することはありません。[鍵ファイルを復元](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)してください。
- **`no encryption key file at ...`:** コマンドが誤ったディレクトリを参照しているか、Hubが一度も起動していません。「[Hubを選択する](#select-the-hub)」でディレクトリを確認してください。
- **`verify keyring`:** 鍵ファイルが、このデータベースのものではありません。「[復元後にHubが起動しない](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)」を参照してください。
- **`an administrator already exists`:** その管理者に対して`reset-password`を使ってください。

## 関連ページ {#related}

- [稼働中のHubを管理する](/docs/self-hosting/admin-cli/): 日常的な作業を説明しています。
- [暗号化とデータ](/docs/security/encryption-and-data/): 鍵ファイルについて説明しています。
- [サインインとデータの問題を解決する](/docs/troubleshooting/auth-and-data/): サインインに失敗した場合の対処方法です。
