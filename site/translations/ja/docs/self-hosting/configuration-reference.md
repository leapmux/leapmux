---
title: "設定リファレンス"
description: "LeapMuxのHubとWorkerのすべてのキー、フラグ、環境変数、Hubの各設定と指定できる範囲、ヘルスチェック用エンドポイント、すべてのメトリクスを掲載しています。"
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

このページには、LeapMuxのHubとWorkerのすべてのオプションを、デフォルト値と指定できる範囲とともに掲載しています。オプションを指定する場所と、どの値が優先されるかについては、「[設定](/docs/self-hosting/configuration/)」で説明しています。

スクリプトでは、同じ表を[`/config-reference.json`](/config-reference.json)からJSONとして読み取れます。

{{< table-filter placeholder="キー、フラグ、メトリクスで絞り込み..." >}}

## 表の読み方 {#how-to-read-the-tables}

- **設定ファイルのキー:** YAML形式の設定ファイルに書くキーです。ドットを含むキーは入れ子になっています。たとえば`storage.type`は、`storage`の下の`type`です。
- **CLIフラグ:** [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/)のフラグです。
- **環境変数:** キーを大文字にし、接頭辞を付けたものです。`hub`、`solo`、`dev`の接頭辞は`LEAPMUX_HUB_`なので、`log_level`は`LEAPMUX_HUB_LOG_LEVEL`になります。Workerの接頭辞は`LEAPMUX_WORKER_`です。ドットを含むキーには環境変数がありません。`LEAPMUX_HUB_LISTEN`には、複数のアドレスをカンマ区切りで指定できます。

### 時間の指定方法 {#durations}

`agent_startup_timeout`などのキーには、`30s`、`1h30m`、`2d12h`のように、単位を付けた数値を指定します。使用できる単位は`ns`、`us`、`ms`、`s`、`m`、`h`、`d`、`w`です。単位のない数値は秒数とみなされます。

`timeouts`など、Hubのデータベースにある設定には、秒数を単位なしの数値で指定します。

## Hubの設定項目 {#hub-configuration}

`hub`、`solo`、`dev`の各モードは、次のオプションを読み取ります。

### サーバーのオプション {#server-options}

| 設定ファイルのキー | CLIフラグ | デフォルト | 意味 |
| --- | --- | --- | --- |
| `listen` | `--listen`（複数回指定可） | `:4327`。`solo`では`127.0.0.1:4327` | Hubが接続を待ち受けるアドレスです。「[待ち受けアドレス](/docs/self-hosting/configuration/#listen-addresses)」を参照してください。 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | データベース、鍵、ロックファイルを保存するディレクトリです。 |
| `encryption_key_path` | `--encryption-key-path`（`hub`だけ） | `{data_dir}/encryption.key` | 暗号化の鍵と、トークンのペッパー（pepper）を保存するファイルです。絶対パスを使用してください。 |
| `log_level` | `--log-level` | `info` | `debug`、`info`、`warn`、`error`のいずれかです。 |
| `dev_frontend` | `--dev-frontend` | *（空）* | Frontendの開発サーバーのURLです。LeapMux自体を開発する場合にだけ使用します。 |

- **相対パス:** `data_dir`の相対パスは、設定ファイルがあるディレクトリを起点とします。LeapMuxは、`encryption_key_path`と`storage.sqlite.path`を、書かれたとおりに使用します。この2つでは`~`も置き換えないため、必ず絶対パスを書いてください。
- **`solo`と`dev`:** Hubは`<data_dir>/hub/`を使用し、そのWorkerは`<data_dir>/worker/`を使用します。そのため、データベースは`<data_dir>/hub/hub.db`、鍵ファイルは`<data_dir>/hub/encryption.key`になります。
- **`solo`と`dev`での`encryption_key_path`:** 設定ファイル、または`LEAPMUX_HUB_ENCRYPTION_KEY_PATH`で指定してください。

### `solo`と`dev`のWorker {#the-worker-of-solo-and-dev}

`solo`と`dev`では、Hubが同じプロセス内でWorkerを実行します。このWorkerには、専用の設定ファイルがありません。オプションは、`solo.yaml`または`dev.yaml`に書くか、`leapmux daemon solo start`のフラグで指定するか、接頭辞が`LEAPMUX_HUB_`の環境変数で指定します。

このWorkerで使えるオプションは、[Workerの表](#worker-configuration)の「soloとdev」列に示しています。`hub`モードはWorkerを実行しません。このモードでは、Worker用のフラグは受け付けられず、`hub.yaml`に書いたWorker用のキーは無視されます。

### Hubの設定 {#hub-settings}

これらの設定は、Hubのデータベースに保存されています。**Preferences → Administration**、または[`leapmux admin settings`](/docs/self-hosting/admin-cli/)で変更してください。

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

フィールドを持つ設定には、JSONドキュメントを指定します。省略したフィールドの値は変わりません。

`max_message_size_bytes`と`queue_budget`を除き、変更はすべてすぐに適用されます。この2つの設定の変更は、Hubの再起動後に適用されます。`leapmux`コマンドでは、すぐに適用される設定のグループを`hot`、再起動後に適用される設定のグループを`restart`と呼びます。

| 設定キー | 値 | デフォルト | 規則 |
| --- | --- | --- | --- |
| `public_url` | 文字列 | *（空）* | `https://hub.example.com`など、ユーザーが開くアドレスです。スキーム、ホスト、ポートだけを指定します。パスや末尾のスラッシュは付けません。 |
| `secure_cookies` | ブール値 | `false` | `__Host-`で始まるCookieを使用します。ブラウザーは、このCookieをHTTPSでだけ受け入れます。 |
| `trusted_proxy_ranges` | 文字列のリスト | `[]` | 最大32個です。「[信頼済みリバースプロキシ](/docs/self-hosting/configuration/#trusted-reverse-proxies)」を参照してください。 |
| `extra_listen_addresses` | `{"addresses": [...]}` | *（空）* | `solo`だけで使用します。`192.168.1.20:4327`のようなポート付きのアドレス、またはすべてのインターフェイスを表す`*:4327`を、最大8個指定できます。ホスト名は指定できません。 |
| `signup_enabled` | ブール値 | `false`。`dev`では`true` | Hubに接続できるすべての人に、アカウントの作成を許可します。 |
| `session_duration_seconds` | 整数 | `604800`（7日間） | この時間使用しないと、自動的にサインアウトされます。`300`から`315360000`（10年）までの値を指定します。 |
| `open_app_registration` | ブール値 | `false` | すべての呼び出し元に、OAuthアプリの登録を許可します。「[アプリの認可](/docs/self-hosting/app-authorization/)」を参照してください。 |

- **`secure_cookies`を有効にする場合:** それまでにサインインしていた人は全員、もう一度サインインする必要があります。ただし、経由する信頼済みプロキシがすでに`https`と報告していたユーザーは除きます。無効にする場合は、全員のサインインが維持されます。
- **`trusted_proxy_ranges`に項目を追加する場合:** `secure_cookies`が`false`の状態で、そのプロキシが`https`と報告している場合は、そのプロキシを経由してLeapMuxを使う人は全員、もう一度サインインする必要があります。項目を削除する場合は、全員のサインインが維持されます。
- **`public_url`を設定していない場合:** Hubは、`listen`にある最初のTCPアドレスからリンクを作成します。`:4327`、`0.0.0.0:4327`、`[::]:4327`の場合、ホストは`localhost`になります。`secure_cookies`が`true`の場合、または信頼済みプロキシがそのリクエストを`https`と報告した場合、スキームは`https`になります。
- **`solo`の場合:** `signup_enabled`、`smtp`、`mail_limits`、`captcha.*`、`rate_limit.elevation`、`rate_limit.email_change`の各設定はありません。アカウントが1つだけで、メールも使わないためです。

### メールの設定 {#email-settings}

| 設定キー | フィールド | デフォルト | 規則 |
| --- | --- | --- | --- |
| `smtp` | `host` | *（空）* | メールサーバーの名前です。 |
| `smtp` | `port` | `587` | `1`から`65535`までの値を指定します。 |
| `smtp` | `from_address` | *（空）* | すべてのメールの送信元アドレスです。 |
| `smtp` | `username` | *（空）* | |
| `smtp` | `password` | *（空）* | シークレットです。 |
| `smtp` | `tls_mode` | `starttls` | `starttls`、`implicit`（ポート465）、`none`のいずれかです。 |
| `mail_limits` | `failure_cooldown_seconds` | `10` | `0`から`60`までの値を指定します。メールの送信に失敗した後、この時間が過ぎるまで、そのアカウントの次のメールは送信されません。 |
| `mail_limits` | `recipient_max` | `10` | 集計期間内に1つのアドレスへ送信できるメールの数です。`0`から`1000`までの値を指定します。`0`は無制限を意味します。 |
| `mail_limits` | `recipient_window_seconds` | `3600` | 集計期間です。`60`から`86400`までの値を指定します。 |

- **`host`と`from_address`の両方に値があると、メールが有効になります。**\ それ以降、管理者ではないユーザーは全員、メールアドレスを確認する必要があります。それ以前にサインアップしたユーザーも対象です。
- **パスワードは`set-secret`で設定してください:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`。Hubはシークレットを暗号化します。シークレットを再び表示するコマンドはありません。
- **`tls_mode: none`とユーザー名の組み合わせ**は、`localhost`のメールサーバーでだけ使用できます。ほかのサーバーでは、パスワードが暗号化されずにネットワークを通ることになるため、Hubはこの設定を拒否します。
- **`recipient_max`**\ は、`alice+a@example.com`と`alice+b@example.com`を同じアドレスとして数えます。

### 上限とタイムアウト {#limits-and-timeouts}

| 設定キー | フィールド | デフォルト | 規則 |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | `1`から`86400`までの値を指定します。1回のAPIリクエストにかけられる最長時間です。 |
| `timeouts` | `agent_startup_seconds` | `300` | `1`から`86400`までの値を指定します。エージェントの起動にかけられる最長時間です。 |
| `limits` | `max_connections_per_user` | `32` | 無制限にする場合は`0`、上限を設ける場合は`4`以上を指定します。 |
| `limits` | `max_workers_per_user` | `64` | `0`は無制限を意味します。 |
| `max_message_size_bytes` | | `16777216`（16 MiB） | `65519`から`67108864`（64 MiB）までの値を指定します。再起動後に適用されます。 |
| `queue_budget` | `relay_bytes` | `0` | 自動にする場合は`0`、それ以外は4 MiBから8 GiBまでの値を指定します。再起動後に適用されます。 |
| `queue_budget` | `worker_bytes` | `0` | 自動にする場合は`0`、それ以外は4 MiBから8 GiBまでの値を指定します。再起動後に適用されます。 |
| `queue_budget` | `userevents_bytes` | `0` | 自動にする場合は`0`、それ以外は約32 MiBから8 GiBまでの値を指定します。再起動後に適用されます。 |

`agent_startup_seconds`は、`solo`と`dev`のWorkerだけに、そのWorkerの次回の起動時から適用されます。スタンドアロンのWorkerは、専用のオプション`agent_startup_timeout`を使用します。

接続として数えられるものについては、「[ユーザーごとの上限](/docs/self-hosting/configuration/#limits-for-each-user)」で説明しています。

### 低速な接続のためのメモリ {#memory-for-slow-connections}

クライアントがデータをゆっくり読み取っている間、Hubはそのデータをメモリに保持します。`queue_budget`の設定では、接続の種類ごとに専用のメモリ量を割り当てるため、ある種類の接続が別の種類の接続を妨げることはありません。値が`0`の場合は、Hubが使用できるメモリのうち、次の割合が割り当てられます。

| フィールド | 接続 | `0`の場合の割合 | メモリがいっぱいになったとき |
| --- | --- | --- | --- |
| `relay_bytes` | Webアプリとデスクトップアプリ | 12.5% | Hubは、待機中のデータが最も多いチャネルを閉じます。クライアントは、そのチャネルを開き直します。 |
| `worker_bytes` | Worker | 6.25% | Hubは、待機中のデータが最も多いチャネルを閉じます。クライアントは、そのチャネルを開き直します。 |
| `userevents_bytes` | Workspaceとタブのリアルタイム更新 | 6.25% | Hubは、更新を受け取れない接続を閉じます。クライアントは再接続し、状態全体を受け取ります。 |

割り当てられる量は、それぞれ最大8 GiBです。Hubは、変数`GOMEMLIMIT`の値を自身のメモリ量とみなします。この変数がない場合はコンテナーの上限を、それもない場合はマシンのメモリを使用します。Hubは起動するたびに、割り当てた量をログに書き込みます。

値を変更するのは、[メトリクス](#outbound-queue-pool-metrics)から必要だと判断できる場合だけにしてください。

- **`leapmux_sendq_pool_overcommits_total`が増え続ける場合:** メモリに対して接続が多すぎます。そのプールの値を大きくしてください。
- **`leapmux_sendq_lane_sheds_total`が増え続ける場合:** 大きなファイルを表示するターミナルなど、クライアントが読み取れる速度を超えて出力するプログラムがあります。メモリを増やしても、効果は長く続きません。

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

workspaceとタブが非常に多いアカウントでは、状態が大きすぎて送信できない場合があります。上限は16 MiBで、これを変更する設定はありません。上限を超えると、Hubは接続を拒否します。このアカウントのタブを閉じ、workspaceを削除してください。

### レート制限 {#rate-limits}

レート制限は、`leapmux admin rate-limit set <operation>`で変更します。たとえば、`leapmux admin rate-limit set elevation --max-attempts 5 --window 900`を実行します。

| 設定キー | 数える対象 | 集計の単位 | デフォルト |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | 誤ったパスワードによるサインイン | クライアントのアドレス | 15分間に10回 |
| `rate_limit.elevation` | 機密性の高い変更の前に行う本人確認の失敗 | ユーザー | 15分間に5回 |
| `rate_limit.email_change` | 新しいアドレスにメールを送信するリクエスト | ユーザー | 15分間に6回 |
| `rate_limit.oauth_anonymous` | サインインなしで行うOAuthエンドポイントへのリクエスト | クライアントのアドレス | 10分間に600回 |
| `rate_limit.solo_password_setup` | 最初のパスワードを設定する試行（`solo`だけ） | クライアントのアドレス | 15分間に10回 |

これらの設定には、それぞれ`enabled`（`true`または`false`）、`max_attempts`（`1`から`1000`まで）、`window_seconds`（`60`から`86400`まで）のフィールドがあります。正しいパスワードを入力すると、`rate_limit.login_anonymous`の回数は0に戻ります。

プロキシの背後では、`trusted_proxy_ranges`を設定するまで、すべてのユーザーのアドレスがプロキシのアドレスになります。その場合、全員が1つの上限を共有します。

### CAPTCHAの設定 {#captcha-settings}

CAPTCHAは、サインイン、サインアップ、アカウントの回復をスクリプトから保護します。[`leapmux admin captcha`](/docs/self-hosting/admin-cli/)、または**Preferences → Administration**で変更してください。

| 設定キー | フィールド | デフォルト | 規則 |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`、`recaptcha_v3`、`turnstile`のいずれかです。 |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`、`PBKDF2/SHA-384`、`PBKDF2/SHA-512`、`SHA-256`、`SHA-384`、`SHA-512`、`SCRYPT`、`ARGON2ID`のいずれかです。 |
| `captcha.altcha` | `cost` | `10000` | 最大`1000000`です。指定できる範囲はアルゴリズムによって異なります。 |
| `captcha.altcha` | `memory_cost` | `0` | `SCRYPT`と`ARGON2ID`だけで使用します。 |
| `captcha.altcha` | `parallelism` | `0` | 最大`8`です。`SCRYPT`と`ARGON2ID`だけで使用します。 |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | `60`から`86400`までの値を指定します。 |
| `captcha.altcha` | `hmac_key` | *（空）* | シークレットです。Hubがこの鍵を自動的に作成し、各CAPTCHAの署名に使用するため、設定しないでください。 |
| `captcha.recaptcha_v3` | `site_key` | *（空）* | |
| `captcha.recaptcha_v3` | `secret_key` | *（空）* | シークレットです。 |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | `0`より大きく、`1`以下の値を指定します。 |
| `captcha.turnstile` | `site_key` | *（空）* | |
| `captcha.turnstile` | `secret_key` | *（空）* | シークレットです。 |

- **ALTCHA**はLeapMuxに組み込まれており、ほかのサーバーには接続しません。使用するには、HTTPSのページが必要です。そのためHubがALTCHAを使用するのは、`public_url`がほかのマシンから接続できるHTTPSアドレスの場合と、`public_url`が空で`secure_cookies`が`true`の場合に限ります。それ以外の場合、HubはCAPTCHAなしでサインインを受け入れ、ログに警告を書き込みます。
- **reCAPTCHA v3とTurnstile**は、サイトキーとシークレットを設定するまで選択できません。Hubは、レート制限を適用する前に、試行のたびにGoogleまたはCloudflareへ問い合わせます。そのため、スクリプトが大量に試行すると、これらのサービスのクォータを使い切るおそれがあります。

## Workerの設定項目 {#worker-configuration}

最初の3列は、スタンドアロンのWorker（`leapmux daemon worker`）に適用されます。「soloとdev」列は、[`solo`と`dev`のWorker](#the-worker-of-solo-and-dev)で同じオプションを使えるか、使えない場合に代わりに何を使うかを示します。

Hubのアドレスはオプションではありません。`leapmux daemon worker register`がアドレスを保存します。「[`--hub`に指定するアドレス](/docs/self-hosting/managing-workers/#addresses-for---hub)」を参照してください。

### Workerのオプション {#worker-options}

| 設定ファイルのキー | CLIフラグ | デフォルト | soloとdev | 意味 |
| --- | --- | --- | --- | --- |
| `name` | `--name` | ホスト名 | 不可 | **Workers**の一覧に表示される名前です。Workerに保存済みの名前がない間だけ使用されます。 |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | サーバーのオプション | 認証情報、データベース、ロックファイルを保存するディレクトリです。 |
| `log_level` | `--log-level` | `info` | サーバーのオプション | `debug`、`info`、`warn`、`error`のいずれかです。 |
| `use_login_shell` | `--use-login-shell` | `true` | 可 | 各エージェントをログインシェルから起動し、そのシェルの環境を引き継がせます。 |
| `ssh_enabled` | `--ssh-enabled` | `true` | 常に有効 | ユーザーが[このWorkerを経由してSSHで](/docs/self-hosting/managing-workers/#control-ssh-connections)ほかのマシンに接続することを許可します。 |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | 可 | [エンドツーエンド暗号化](/docs/security/cryptography/)のモードです。モードは1つだけです。 |

`register --name`を実行するか、アプリで名前を変更すると、名前が保存されます。それ以降、Workerは`name`、`--name`、`LEAPMUX_WORKER_NAME`を無視します。

### ブラウザーのオプション {#browser-options}

これらのオプションは、ブラウザータブで使うブラウザーを制御します。詳しくは「[Workerのブラウザー対応](/docs/self-hosting/worker-browser/)」で説明しています。

| 設定ファイルのキー | CLIフラグ | デフォルト | soloとdev | 意味 |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | 可 | このWorkerでブラウザータブを使えるようにします。 |
| `browser_executable` | `--browser-executable` | *（空）* | 可 | 実行するブラウザーです。値がない場合、Workerは専用のChrome for Testingを実行します。 |
| `browser_download` | `--browser-download` | `true` | 可 | WorkerにChrome for Testingがまだない場合に、ダウンロードします。 |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | 可。ただし`0`は不可 | ブラウザータブがこの時間使われないと、ブラウザーを停止します。`0`はデフォルト値を意味します。 |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | 可 | ブラウザータブの最大数です。タブは、Workerの起動後に最初に使われた時点から閉じるまで数えられます。ブラウザーが停止していても同じです。`0`は16を意味します。 |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | 可 | ブラウザーをサンドボックスなしで実行します。その場合、悪意のあるページが、Workerのアカウントでコマンドを実行できます。 |
| `browser_window` | `--browser-window` | `auto` | 可 | Macの画面で、各ページをウィンドウとして表示できるようにします。`auto`、`on`、`off`のいずれかです。`auto`は、`solo`と`dev`では`on`、スタンドアロンのWorkerでは`off`を意味します。 |

### タイムアウトと上限のオプション {#timeout-and-limit-options}

| 設定ファイルのキー | CLIフラグ | デフォルト | soloとdev | 意味 |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hubの設定`timeouts` | エージェントの起動にかけられる最長時間です。`0`はデフォルト値を意味します。 |
| `api_timeout` | `--api-timeout` | `10s` | Hubの設定`timeouts` | 1回のリクエストに対するエージェントの応答を待つ最長時間です。`0`はデフォルト値を意味します。 |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | 可 | Workerの再起動後に、同時に起動するエージェントの数です。`0`は4を意味します。ただし、CPUの数が4より少ない場合はCPUの数になります。 |
| `max_message_size` | `--max-message-size` | `0` | Hubの設定`max_message_size_bytes` | メッセージの最大サイズ（バイト単位）です。`65519`から`67108864`までの値を指定します。`0`は16 MiBを意味します。HubとWorkerの値のうち、小さいほうが適用されます。 |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | 可 | 1つのチャネルが、分割された大きなメッセージを同時に受信できる数です。`0`は4を意味します。Hubは一度に1つしか送信しないため、変更する必要はありません。 |

### WorkerのSQLiteのオプション {#worker-sqlite-options}

Workerは、会話とターミナルの出力を`<data_dir>/worker.db`に保存します。`solo`と`dev`では、HubとそのWorkerの両方が`storage.sqlite.*`のオプションを使用します。

| 設定ファイルのキー | CLIフラグ | デフォルト | soloとdev | 意味 |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | 同時に開くデータベース接続の最大数です。 |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | SQLiteのページキャッシュです。正の値はページ数を表します。負の値はKiB単位なので、`-65536`は64 MiBです。`0`はSQLiteのデフォルト値を意味します。 |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | SQLiteのメモリマップドI/Oのサイズ（バイト単位）です。`0`にすると無効になります。 |

## ストレージバックエンド {#storage-backends}

これらのオプションで、Hubのデータベースを選択し、調整します。各バックエンドの比較は、「[データベースを選ぶ](/docs/self-hosting/configuration/#choose-a-database)」にあります。

- **`hub`の場合:** すべてのキーにフラグがあります。ドットとアンダースコアをすべてハイフンに置き換えてください。たとえば`storage.postgres.max_conns`は、`--storage-postgres-max-conns`になります。
- **`solo`と`dev`の場合:** フラグは`--storage-sqlite-max-conns`、`--storage-sqlite-cache-size`、`--storage-sqlite-mmap-size`だけです。ほかのキーは、すべて設定ファイルで指定してください。
- **環境変数:** ありません。LeapMuxは、`LEAPMUX_HUB_STORAGE_TYPE`などの変数を無視します。

### バックエンド {#backend}

| 設定ファイルのキー | CLIフラグ | デフォルト | 意味 |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`、`postgres`、`mysql`、`cockroachdb`、`yugabytedb`、`tidb`のいずれかです。 |

### SQLite（デフォルト） {#sqlite-default}

| 設定ファイルのキー | CLIフラグ | デフォルト | 意味 |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | データベースファイルです。絶対パスを使用してください。 |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | 同時に開く接続の最大数です。 |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | ページキャッシュです。正の値はページ数を表し、負の値はKiB単位です。`0`はSQLiteのデフォルト値（約2 MiB）を意味します。 |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | メモリマップドI/Oのサイズ（バイト単位）です。`0`にすると無効になります。 |

Hubの動作中は、データベースと同じ場所にある`hub.db-wal`と`hub.db-shm`の各ファイルも、データベースの一部です。データベースをコピーする前に、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」を参照してください。

### PostgreSQL、CockroachDB、YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

キーとフラグの`<name>`は、`postgres`、`cockroachdb`、`yugabytedb`のいずれかです。

| 設定ファイルのキー（`storage.<name>.*`） | デフォルト | 意味 |
| --- | --- | --- |
| `dsn` | *（必須）* | `postgres://user:pass@host:5432/db?sslmode=require`など、データベースのアドレスです。 |
| `max_conns` | `25` | 同時に開く接続の最大数です。 |
| `min_conns` | `5` | 使用していなくても開いたままにする接続の数です。 |
| `conn_max_lifetime` | `1h` | 接続の最長存続時間です。 |
| `max_conn_idle_time` | `5m` | 使用していない接続を開いたままにする最長時間です。 |
| `health_check_period` | `30s` | 接続を確認する間隔です。 |

時間を表す3つのキーでは、`0`はデータベースドライバーのデフォルト値を意味します。

### MySQLとTiDB {#mysql-and-tidb}

キーとフラグの`<name>`は、`mysql`または`tidb`です。

| 設定ファイルのキー（`storage.<name>.*`） | デフォルト | 意味 |
| --- | --- | --- |
| `dsn` | *（必須）* | `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`など、データベースのアドレスです。 |
| `max_conns` | `25` | 同時に開く接続の最大数です。 |
| `max_idle_conns` | `5` | 使用していなくても開いたままにする接続の最大数です。 |
| `conn_max_lifetime` | `1h` | 接続の最長存続時間です。 |
| `conn_max_idle_time` | `5m` | 使用していない接続を開いたままにする最長時間です。 |

時間を表す2つのキーでは、`0`はデータベースドライバーのデフォルト値を意味します。`parseTime`とタイムゾーン（UTC）はLeapMuxが設定するため、アドレスには含めないでください。

**TiDB**は、グローバル変数の`tidb_enable_check_constraint`と`tidb_enable_foreign_key`が`ON`になるまで、`CHECK`制約と外部キーを無視します。Hubは接続時に両方を有効にしますが、これには`SYSTEM_VARIABLES_ADMIN`権限が必要です。この権限がない場合、Hubは起動しますが、ログに`TiDB does not enforce part of the schema`というエラーを書き込みます。その場合は、サーバーで両方の変数を自分で設定してください。

## ヘルスチェック用エンドポイント {#health-endpoints}

Hubは、次のパスへの`GET`リクエストと`HEAD`リクエストに、サインインなしで応答します。

| パス | 応答 | 用途 |
| --- | --- | --- |
| `/livez` | プロセスが動作している間は`200`を返します。起動中とシャットダウン中も同じです。 | livenessプローブ |
| `/readyz` | Hubがユーザーにサービスを提供できるときは`200`を返します。起動中、シャットダウン中、データベースが2秒以内に応答しないときは`503`を返します。 | readinessプローブ、ロードバランサー、稼働監視 |
| `/version` | Hubのバージョンとビルド情報をJSONで返します。 | アップグレード後の確認 |

[プロキシの設定例](/docs/self-hosting/reverse-proxy/)では、これらのパスもインターネットに公開されます。これらのパスからわかるのは、Hubの状態とバージョンだけです。

## Prometheusメトリクス {#prometheus-metrics}

Hubは、`/metrics`でメトリクスを提供します。このパスはサインインを必要とせず、無効にすることもできません。Hubのマシン上で`http://127.0.0.1:4327/metrics`から読み取り、[リバースプロキシ](/docs/self-hosting/reverse-proxy/)ではこのパスを遮断してください。スタンドアロンのWorkerは、メトリクスを提供しません。

### HTTPとRPCのメトリクス {#http-and-rpc-metrics}

| メトリクス | 種類 | ラベル | 意味 |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | カウンター | `method`、`path`、`status` | 処理したHTTPリクエストの総数です。 |
| `leapmux_http_request_duration_seconds` | ヒストグラム | `method`、`path` | HTTPリクエストの処理時間です。 |
| `leapmux_rpc_requests_total` | カウンター | `service`、`method`、`code` | 処理したAPI呼び出しの総数です。 |
| `leapmux_rpc_request_duration_seconds` | ヒストグラム | `service`、`method` | API呼び出しの処理時間です。 |

ラベル`path`に実際のパスが入るのは、API呼び出し（`/leapmux.v1.…`）、`/metrics`、`/livez`、`/readyz`の場合だけです。`/ws/channel`やWebアプリのファイルなど、ほかのパスはすべて`/static`になります。

### ランタイムとWebSocketのアクティビティのメトリクス {#runtime-and-websocket-activity-metrics}

| メトリクス | 種類 | ラベル | 意味 |
| --- | --- | --- | --- |
| `leapmux_active_workers` | ゲージ | — | 現在接続されているWorkerの数です。 |
| `leapmux_captcha_verifications_total` | カウンター | `provider`、`result` | 検証したCAPTCHAの数です。Hubが設定を読み取れなかった場合、`provider`は`unknown`になります。 |
| `leapmux_active_agents` | ゲージ | — | このバージョンでは常に0です。 |
| `leapmux_active_terminals` | ゲージ | — | このバージョンでは常に0です。 |
| `leapmux_ws_connections_active` | ゲージ | — | このバージョンでは常に0です。`leapmux_sendq_pool_members`を使用してください。 |
| `leapmux_ws_messages_total` | カウンター | — | このバージョンでは常に0です。 |

### ユーザーイベント同期のメトリクス {#user-event-sync-metrics}

Webアプリの開いているウィンドウには、それぞれユーザーイベント用の接続があります。Hubはこの接続で、最初にアカウントのスナップショットを送信し、その後はすべての変更を送信します。

| メトリクス | 種類 | ラベル | 意味 |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | カウンター | `mode`、`reason` | この接続を開こうとした回数です。 |
| `leapmux_userevents_subscribe_duration_seconds` | ヒストグラム | `mode` | スナップショットの作成にかかった時間です。 |
| `leapmux_userevents_frames_dropped_total` | カウンター | `phase`、`bound` | 接続が受け取れなかったメッセージの数です。Hubはその接続を閉じ、クライアントは再接続します。 |

各ラベルの値は次のとおりです。

- **`mode`と`reason`:**
  - `initial`と`ok`: Hubがスナップショットを送信しました。
  - `initial`と`error`: スナップショットの作成に失敗しました。
  - `lightweight`と`no_state`: クライアントがスナップショットを要求しませんでした。
  - `invalid`と`invalid`: Hubが、スナップショットを作成する前に要求を拒否しました。
- **`phase`:** スナップショットの場合は`bootstrap`、その後の変更の場合は`live`です。
- **`bound`:** メッセージを止めた上限です。
  - `frames`: クライアントが遅すぎます。
  - `bytes`: その時点で、接続間で共有しているメモリがいっぱいでした。
  - `capacity`: メッセージのサイズがメモリ全体を超えています。`userevents_bytes`に有効な値を指定していれば、これは発生しません。

### 送信キューのプールのメトリクス {#outbound-queue-pool-metrics}

Hubは、低速な接続に送るデータを3つのプールに保持します。ラベル`pool`は、`relay`、`worker`、`userevents`のいずれかです。「[低速な接続のためのメモリ](#memory-for-slow-connections)」を参照してください。

| メトリクス | 種類 | ラベル | 意味 |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | ゲージ | `pool` | プールのサイズです。 |
| `leapmux_sendq_pool_used_bytes` | ゲージ | `pool` | 使用中のメモリです。 |
| `leapmux_sendq_pool_members` | ゲージ | `pool` | プールを使用している接続の数です。 |
| `leapmux_sendq_pool_evictions_total` | カウンター | `pool` | Hubがメモリを解放するために閉じた接続の数です。 |
| `leapmux_sendq_pool_overcommits_total` | カウンター | `pool` | プールがいっぱいの状態で、接続に最小限の量を割り当てた回数です。増え続ける場合は、プールが小さすぎます。 |
| `leapmux_sendq_lane_sheds_total` | カウンター | `pool` | Hubがメモリを解放するために閉じたチャネルの数です。チャネルが属する接続は開いたままです。クライアントは、チャネルを開き直します。 |
| `leapmux_sendq_giveups_total` | カウンター | `pool`、`reason` | キューの処理に失敗したためにHubが閉じた接続の数です。 |

`leapmux_sendq_giveups_total`には、さらに次の2種類のラベル値があります。

- **`reason`:** 低速な接続または切断された接続の場合は`stall`、`write_timeout`、`write_error`のいずれか、待機中のデータが多すぎる接続の場合は`over_budget`、プールがいっぱいの場合は`pool_pressure`です。
- **`pool="worker_client"`:** Hubのプロセス内で動作する、`solo`と`dev`のWorkerのキューです。

### 接続とWorkerの受け入れ拒否のメトリクス {#connection-and-admission-refusal-metrics}

| メトリクス | 種類 | ラベル | 意味 |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | カウンター | `reason` | 拒否した接続の数です。ユーザーの上限に達した場合は`too_many_connections`、サインインの期限が切れたか取り消された場合は`credential`になります。 |
| `leapmux_worker_admissions_refused_total` | カウンター | `stage` | `max_workers_per_user`を超えたWorkerの数です。登録時に拒否した場合は`register`、接続時に拒否した場合は`connect`になります。 |

## 関連ページ {#related}

- [設定](/docs/self-hosting/configuration/): 優先される値と、アドレス、データベース、上限の選び方を説明します。
- [稼働中のHubを管理する](/docs/self-hosting/admin-cli/): Hubの設定を変更するコマンドを説明します。
- [CLIリファレンス](/docs/reference/cli-reference/): `leapmux`コマンドの変数と、すべてのファイルの場所を掲載しています。
