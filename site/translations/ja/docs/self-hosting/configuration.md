---
title: "設定"
description: "LeapMux HubまたはWorkerのオプションの設定方法と、優先される値を説明します。待ち受けアドレス、信頼済みプロキシ、データベース、上限の選び方も扱います。"
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

このガイドでは、HubまたはWorkerのオプションを設定する場所と、同じオプションを2か所で設定した場合に優先される値を説明します。続いて、Hubのアドレス、データベース、上限の選び方を説明します。すべてのオプションの一覧は、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」にあります。

1台のコンピューターだけでLeapMuxを使う場合、設定は必要ありません。

## オプションを設定する2つの場所 {#two-places-for-options}

| | 起動オプション | Hubの設定 |
| --- | --- | --- |
| 例 | 待ち受けアドレス、データディレクトリ、データベース、Workerのすべてのオプション | 公開アドレス、サインアップ、メール、信頼済みプロキシ、上限 |
| 保存場所 | 設定ファイル、環境変数、フラグ | Hubのデータベース |
| 変更方法 | ファイルを編集して再起動 | **Preferences → Administration**、または`leapmux admin settings` |
| 変更が反映される時点 | 再起動後 | すぐに反映（[2つの例外](/docs/self-hosting/configuration-reference/#hub-settings)あり） |

## 起動オプションを設定する {#set-a-startup-option}

1. モードの設定ファイルを作成するか、既存のファイルを開きます。モードは`hub`、`worker`、`solo`、`dev`のいずれかです。

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. オプションを追加します。たとえば、`~/.config/leapmux/hub/hub.yaml`に次のように書きます。

   ```yaml
   log_level: debug
   ```

3. LeapMuxを再起動します。`worker`、`solo`、`dev`では、再起動すると実行中のエージェントとシェルが終了するため、重要なものが動作していないことを確認してください。

   ```bash
   leapmux daemon hub restart
   ```

4. 結果を確認します。`Readiness`の行に`ready`と表示されます。

   ```bash
   leapmux daemon hub status
   ```

LeapMuxは、認識できないキーがあってもメッセージを表示しません。オプションが効かない場合は、まずスペルを確認してください。

Windowsでは、ファイルは`%APPDATA%\leapmux\<mode>\<mode>.yaml`です。すべてのファイルの場所は、「[CLIリファレンス](/docs/reference/cli-reference/)」に記載しています。

### 別のファイルまたはデータディレクトリを使う {#use-another-file-or-another-data-directory}

別の場所にあるファイルを使うには、`--config <path>`を指定します。設定ファイルの場所を変えても、データディレクトリの場所は変わりません。ファイル内の`data_dir`、または`--data-dir`で設定してください。

データディレクトリによって、インスタンスが識別されます。`status`、`logs`、`restart`など、以後のすべてのコマンドに、同じ`--config`または`--data-dir`を指定してください。これらのコマンドは、同じOSアカウントで実行してください。`sudo`を使うと、デフォルトのディレクトリが`root`のものになるため、別のインスタンスが対象になるか、インスタンスが見つかりません。

`leapmux recover`が設定ファイルを使うのは、`--config`で指定した場合だけです。設定ファイルでデータディレクトリ、データベース、または鍵ファイルの場所を変更している場合は、デフォルトの設定ファイルであっても、`--config`を指定してください。理由は、「[Hubを選択する](/docs/self-hosting/recover/#select-the-hub)」で説明しています。

## 優先される値 {#which-value-wins}

複数の場所でオプションを設定した場合、LeapMuxは次の順で最初に見つかった値を使います。

1. フラグ（例: `--log-level debug`）
2. 環境変数（例: `LEAPMUX_HUB_LOG_LEVEL=debug`）
3. 設定ファイル
4. デフォルト値

多くの管理者が戸惑う規則が2つあります。

- **バックグラウンドサービスは、フラグを記憶します。** `leapmux daemon hub start`または`restart`にフラグを指定すると、LeapMuxはそのフラグを保存します。以後の起動では、常にそのフラグが設定ファイルより優先されます。サービスでは、設定ファイルを使うことをお勧めします。保存されたフラグを変更する方法は、「[サービスとして実行する](/docs/self-hosting/services/)」で説明しています。
- **バックグラウンドサービスには、シェルの環境変数が引き継がれません。** `--environment-file`でファイルを指定してください。「[サービスとして実行する](/docs/self-hosting/services/)」を参照してください。

## 例: PostgreSQLを使うHub {#example-a-hub-with-postgresql}

このHubは、前段にHTTPS対応の[リバースプロキシ](/docs/self-hosting/reverse-proxy/)があるため、同じマシンからの接続だけを受け付けます。コマンドは、Hubを実行するOSアカウントで実行してください。

1. 設定ファイルを作成します。パスワードを書き込むため、このアカウントだけがファイルを読み取れるようにします。

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. ファイルをエディターで開き、次の行を追加します。パスワードと、データベースのホストを置き換えてください。パスワードに特殊文字が含まれる場合は、URLと同じ形式で書きます。たとえば、`@`は`%40`と書きます。

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. 管理者を作成します。`--config`を指定しないと、アカウントは、PostgreSQLではなく新しいSQLiteデータベースに作成されます。

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Hubを起動します。デフォルトの設定ファイルは、フラグを指定しなくても読み込まれます。

   ```bash
   leapmux daemon hub start --startup=boot
   ```

この場合も、Hubは鍵ファイル`encryption.key`を、このマシンのデータディレクトリに保存します。データベースと一緒に[バックアップ](/docs/self-hosting/upgrade-backup-remove/)してください。

チームで使うためのそのほかの手順は、「[本番環境のチェックリスト](/docs/self-hosting/production-checklist/)」にあります。Dockerを使う場合は、「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。

## 例: 小規模なマシンのWorker {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

再起動すると、このWorkerはエージェントを1つずつ順番に起動するため、複数のエージェントが同時にメモリを使い切ることを防げます。ブラウザータブは開きません。Hubのアドレスは、[登録時](/docs/machines/outbound-worker/)に保存されるため、このファイルにはありません。

## 待ち受けアドレス {#listen-addresses}

`listen`は、Hubが待ち受けるアドレスの一覧です。各項目には、TCPアドレス、または同じマシンのプログラムが使うローカルソケットを指定します。

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| モード | デフォルトのアドレス | サインインが必要なユーザー |
| --- | --- | --- |
| `hub`、`dev` | `:4327`（マシンのすべてのネットワーク） | すべてのユーザー |
| `solo` | `127.0.0.1:4327`（このコンピューターだけ） | Webブラウザーを使うすべてのユーザー（パスワードの設定後） |

- **指定した一覧は、デフォルトを置き換えます。** `listen: ["127.0.0.1:8080"]`と指定すると、Hubはポート4327では待ち受けません。
- **Hubには、必ずローカルソケットがあります。** 一覧にローカルソケットがない場合は、LeapMuxがデフォルトのソケットを追加します。ソケットだけを指定すると、TCPは無効になります。
- **`solo`のローカルソケットでは、サインインは不要です。** ただし、使えるのは、LeapMuxを実行しているOSアカウントだけです。`hub`と`dev`では、ローカルソケットを使うプログラムもサインインする必要があります。
- **別のソケットを選んだ場合:** `leapmux`コマンドはそのソケットを自動的には見つけられません。`--hub unix:/home/leapmux/hub.sock`を指定してください。ソケットのディレクトリは、あらかじめ作成しておく必要があります。Windowsでは、ソケットは名前付きパイプ（`npipe:<name>`）です。
- **LeapMuxが「the default local socket of the Hub … is … bytes」と表示した場合:** ソケットのパスがシステムの上限より長くなっています。環境変数`LEAPMUX_RUNTIME_DIR`に、パスがより短いディレクトリを設定してください。

使用中のアドレスを確認するには、`leapmux admin network status`を実行します。

`solo`では、再起動せずに、アプリでアドレスを追加できます。「[スマートフォンや別のコンピューターで使う](/docs/machines/phone-and-other-devices/)」を参照してください。

## 信頼済みリバースプロキシ {#trusted-reverse-proxies}

リバースプロキシの背後では、すべての接続がプロキシから届きます。プロキシは、ユーザーの実際のアドレスをヘッダーでHubに伝えます。このようなヘッダーはどのクライアントでも送信できるため、信頼済みプロキシを指定するまで、Hubはヘッダーを無視します。

プロキシが`X-Forwarded-For`ではなく`Forwarded`ヘッダーを書き込む場合は、プロキシを追加する前に、[そのヘッダーを選択](#how-the-hub-reads-the-headers)してください。先に選択しないと、Hubはクライアントが書き込んだ`X-Forwarded-For`を読み取るため、クライアントが自分のアドレスを自由に決められてしまいます。

プロキシのアドレスを、**Preferences → Administration → Network Access → Trusted reverse proxies**で追加するか、次のコマンドで追加します。

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

これにより、Hubは、レート制限とセッションの一覧で実際のアドレスを使います。また、ユーザーがHTTPSで接続したことを認識し、Secure属性付きのCookieを設定します。その時点で、Secure属性付きのCookieをまだ持たずにサインインしている人は全員、もう一度サインインする必要があります。そのため、[プロキシのページにある順序](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)に従って、先に公開アドレスを設定してください。

項目は、次の形式で指定できます。

| 形式 | 例 |
| --- | --- |
| 1つのアドレス | `192.0.2.10`、`2001:db8::10` |
| ネットワーク | `192.168.0.0/24`、`2001:db8::/64` |
| 範囲 | `192.168.0.1-192.168.0.100`、または短縮形の`192.168.0.1-100` |
| プロバイダー | `cloudflare`、`cloudfront` |

一覧に指定できるのは最大32項目で、項目同士の範囲が重なってはいけません。

{{< callout type="warning" >}}
`cloudflare`と`cloudfront`を指定すると、自分のアカウントだけでなく、そのプロバイダーのすべての顧客を信頼することになります。自分のディストリビューションからの接続だけをサーバーで許可するか、プロバイダー側で、オリジンへのリクエストの認証を有効にしてください。
{{< /callout >}}

2つのプロバイダーのアドレス範囲は、LeapMuxに組み込まれています。LeapMuxが新しいアドレス範囲をダウンロードすることはないため、足りないアドレスは自分で追加してください。

### Hubがヘッダーを読み取る方法 {#how-the-hub-reads-the-headers}

- Hubは、`trusted_proxy_header`で選択したヘッダーだけを読み取ります。デフォルトは、`X-Forwarded-For`と`X-Forwarded-Proto`の組み合わせで、ほとんどのプロキシがこの2つを書き込みます。
- プロキシが代わりに`Forwarded`を書き込む場合は、**Preferences → Administration → Network Access → Header of the trusted proxies**で選択するか、`leapmux admin settings set trusted_proxy_header forwarded`を実行してください。この操作は、プロキシのアドレスを追加する前に行ってください。プロキシは、このヘッダーを必ず置き換える必要があります。そうしないと、クライアントが自分のアドレスを自由に決められてしまいます。
- アドレスの一覧は右から左へ読み取り、信頼していない最初のアドレスを使います。
- ヘッダーの形式が正しくない場合や、ヘッダー内のすべてのアドレスを信頼している場合、Hubはユーザーのアドレスを特定できません。その場合に、もう一方のヘッダーを試すことはありません。

## データベースを選ぶ {#choose-a-database}

`storage.type`で、Hubのデータベースを選択します。テーブルは、Hubの起動時にLeapMuxが作成し、更新します。ある種類から別の種類へデータを移すコマンドはないため、ユーザーを招待する前に決めてください。

| `storage.type` | 適している場合 |
| --- | --- |
| `sqlite`（デフォルト） | 1台のサーバーでHubを実行する場合。ほかのプログラムは必要ありません。 |
| `postgres` | マネージドバックアップなどのために、外部のデータベースを使いたい場合。チームに最も適しています。 |
| `mysql` | チームですでにMySQLを運用している場合 |
| `cockroachdb`、`yugabytedb`、`tidb` | チームですでにこのデータベースを運用している場合。TiDBでは、[追加の準備](/docs/self-hosting/configuration-reference/#mysql-and-tidb)が必要です。 |

各データベースのアドレスの形式は、「[設定リファレンス](/docs/self-hosting/configuration-reference/#storage-backends)」で確認できます。

{{< callout type="warning" >}}
**1つのデータベースにつき、Hubは1つだけ実行してください。** PostgreSQLを使う場合も、2つ目のHubは起動しません。外部のデータベースを使うとバックアップは充実しますが、負荷を分散するために2つ目のHubを追加することはできません。
{{< /callout >}}

[クラッシュした後](/docs/self-hosting/services/#after-a-crash)は、30秒待ってからHubを起動してください。`solo`モードと`dev`モードは、自動的に待機します。

## ユーザーごとの上限 {#limits-for-each-user}

`limits`は、1人のユーザーが接続などを開きすぎた場合に、Hubを保護するための設定です。ほとんどのチームが、デフォルトの上限に達することはありません。

- **`max_connections_per_user`:** デフォルトは`32`です。Webアプリのウィンドウは、Workerの数にかかわらず、開いている間は2つの接続を使います。したがって、デフォルト値では16個のウィンドウを開けます。実行中の`leapmux`コマンドとトンネルも数に含まれます。ブラウザータブまたはコンピュータータブを表示しているウィンドウは、映像用の接続をもう1つ開きます。Hubはこの接続を別に数え、同じ上限を適用します。ユーザーがいずれかの上限に達すると、Hubはその種類の次の接続を拒否し、開いている接続は維持します。
- **`max_workers_per_user`:** デフォルトは`64`です。LeapMuxがSSHで接続するマシンも数に含まれます。上限に達したユーザーは、これ以上マシンを追加できません。

次のコマンドは、最大64個の接続を許可します。`0`を指定すると、上限がなくなります。

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Hubは、低速な接続が使えるメモリも制限します。制限する量はHubが自動的に決めます。変更が必要になる場合については、「[低速な接続のためのメモリ](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)」で説明しています。

## 関連ページ {#related}

- [設定リファレンス](/docs/self-hosting/configuration-reference/): すべてのキー、フラグ、設定の一覧です。
- [リバースプロキシ](/docs/self-hosting/reverse-proxy/): Hubの前段でHTTPSに対応する方法と、テスト済みの設定ファイルを紹介しています。
- [サービスとして実行する](/docs/self-hosting/services/): バックグラウンドサービスを起動、停止、変更します。
- [信頼モデル](/docs/security/trust-model/): Hubから見える情報を説明しています。
