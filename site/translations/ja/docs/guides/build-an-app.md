---
title: "LeapMuxと連携するアプリを作る"
description: "アプリを登録し、ユーザーの許可を得てトークンを取得し、curlでLeapMuxのHubに最初のリクエストを送ります。HTTPSで使える機能と使えない機能も説明します。"
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

このガイドでは、ユーザーのワークスペースを一覧表示するアプリをゼロから作り、APIの呼び出しを1回成功させるところまで進めます。使うのは`curl`と`openssl`だけなので、各リクエストの内容を確認できます。

自分用のスクリプトにはアプリは必要ありません。その場合は、[`leapmux`コマンド](/docs/cli/cli-guide/)を使ってください。アプリが必要になるのは、作成したプログラムが、ほかの人の許可を得てその人のLeapMuxアカウントを使う場合です。

LeapMuxには、まだ安定版がありません。新しいバージョンで、このページの呼び出しの仕様が変わることがあります。

## 始める前に {#before-you-start}

- ブラウザーで開けるHub。自分のコンピューターでもかまいません。その場合は、`leapmux up`を実行し、アドレスとして`http://localhost:4327`を使ってください。SoloモードのLeapMux Desktopには、デフォルトではこのようなアドレスがありません。
- そのHubのアカウント。
- `curl`と`openssl`を使えるシェル。

## 1. アプリを登録する {#1-register-the-app}

1. LeapMuxで**Preferences → Apps**を開き、**Register an App**をクリックします。
2. `My first app`のような名前を入力します。
3. リダイレクトアドレスの欄に、`http://127.0.0.1/callback`を入力します。ポートは省略します。`127.0.0.1`と`localhost`では、LeapMuxはすべてのポートを受け入れるため、アプリは起動するたびに空いているポートを使えます。そのほかのホストでは、ポートを含めてアドレスが完全に一致する必要があります。
4. 種類は**Public**のままにし、権限`workspace:read`と`worker:read`を選択します。
5. **Register**をクリックします。LeapMuxが本人確認を求めた場合は、確認を済ませます。

アプリが一覧に表示されます。名前の下にクライアントID（英数字の長い文字列）が表示されます。この文字列をコピーしてください。

## 2. 許可を求める {#2-ask-for-permission}

最初の2つの値を置き換え、シェルで次のコマンドを実行してください。

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. 表示されたアドレスをブラウザーで開きます。LeapMuxが、先にサインインまたは本人確認を求めることがあります。その後、アプリの名前と、選択済みの2つの権限が表示されます。
2. **Allow**をクリックします。
3. ブラウザーにエラーが表示されます。ポート8976で待ち受けているプログラムがないためで、これは正しい動作です。実際のアプリは、このポートで待ち受けます。アドレス欄を確認します。

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. `code=`と`&state`の間のテキストをコピーします。次の手順は{{< duration authorization-code-ttl >}}以内に実行する必要があります。

実際のアプリでは、`state`がアプリ自身の送信した値と一致することも確認します。

## 3. トークンを取得する {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

応答はJSONです。`access_token`の値をコピーしてください。この値は`lmx_a`で始まり、{{< duration access-token >}}有効です。新しいトークンは、「[トークンをリフレッシュする](/docs/reference/oauth-api/#refresh-a-token)」の説明に従って、`refresh_token`で取得できます。

## 4. APIを呼び出す {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

自分のワークスペースのうち、アーカイブしていないものが表示されます。

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

応答にタイトルは含まれません。[タイトルを保存しているのはWorkerだけ](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)だからです。Workerは、暗号化されたチャネルを通じて、`ListWorkspaceInfo`メソッドでタイトルを返します。自分のWorkerのいずれかがオンラインであれば、`leapmux workspace list`コマンドがこの処理を行います。

すべての呼び出しは次の形式です（[Connectプロトコル](https://connectrpc.com/docs/protocol/)）。

- **メソッド:** 常に`POST`です。
- **パス:** `/leapmux.v1.<Service>/<Method>`です。すべてのサービス、メソッド、フィールドは、[`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1)のファイルで確認できます。
- **ボディ:** リクエストのフィールドを含むJSONオブジェクトです。フィールドが必要ない場合は`{}`を送信してください。空のボディはエラーになります。
- **応答:** `createdAt`のようなフィールド名を持つJSONオブジェクトです。空のフィールドは省略されるため、ワークスペースのないアカウントでは`{}`が返ります。64ビットの数値は文字列です。

これらのファイルから、使用する言語用のConnectライブラリで、型付きのクライアントを生成することもできます。

## HTTPSで使える機能 {#what-works-over-https}

Hubは、自分で処理できる呼び出しにだけ応答します。エージェント、ターミナル、ファイルはWorkerにあり、プログラムは、エンドツーエンドで暗号化されたチャネルを通じてのみアクセスできます。

| 権限 | HTTPS | 暗号化されたチャネル |
| --- | --- | --- |
| `account:read`、`account:write` | アカウントのプロフィールと環境設定 | なし |
| `workspace:read`、`workspace:write` | ワークスペース、レイアウト、存在するタブ | ワークスペースのタイトル、通知、タブの状態を示すテキスト |
| `worker:read` | Workerの一覧、オンラインのWorker | Workerの名前とシステム、チャネル自体 |
| `worker:admin` | 登録キー、Workerの削除 | 名前の変更、再起動、SSHで接続するマシン |
| `memory:read`、`memory:write` | なし | [共有メモリ](/docs/workspace/shared-memory/)とロール |
| `automation:read`、`automation:write` | なし | [オートメーション](/docs/automations/)、そのイベント、その実行 |
| `agent:*`、`artifact:*`、`browser:*`、`file:*`、`terminal:*` | この種類のタブを閉じる操作（`workspace:write`と`worker:read`も必要） | そのほかのすべて |
| `computer:*` | なし | すべて |
| `git:*`、`tunnel:open`、`worker:exec`、`worker:setup` | なし | すべて |
| `admin:*` | アカウントの作成などの[6つの操作](/docs/security/authentication/#elevation-on-the-command-line)を除くすべて。ユーザーは管理者である必要があり、ほとんどの呼び出しには、[ステップアップ認証](/docs/reference/oauth-api/#step-up)（権限を昇格するための本人確認）が必要です。 | |

LeapMuxには、暗号化されたチャネル用のクライアントライブラリはありません。これらの呼び出しでは、ユーザーのトークンを渡して、アプリから[`leapmux`コマンド](/docs/cli/cli-guide/)を起動してください。次の例は、LeapMuxの外のシェルで実行してください。最初の行は、アプリ専用の設定とサインイン情報を保存するフォルダーを指定します。

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

ユーザーのWorkerが表示されます。Workerの名前は、`worker:read`の許可に基づき、暗号化されたチャネルを通じて届きます。`leapmux agent list`のようなコマンドには、`agent:read`も必要です。アクセストークンの期限が切れるとサインインも無効になるため、トークンをリフレッシュするたびに、もう一度サインインしてください。

[`leapmux rpc`](/docs/reference/commands/auth-and-session/)は、Workerの1つのメソッドを直接呼び出します。

## 問題が起きた場合 {#if-something-goes-wrong}

| 応答 | 理由 |
| --- | --- |
| `401`と`unauthenticated` | トークンが正しくないか、期限が切れています。トークンをリフレッシュしてください。 |
| `403`と`this app was not granted the ... permission` | ユーザーがこの権限を許可していないか、アプリの登録にこの権限が含まれていません。正しい権限を指定して、手順2からやり直してください。 |
| `403`と`this app's authorization does not cover ...` | [この操作を実行できるアプリはありません。](/docs/security/authentication/#what-an-app-can-never-do) |
| `200`とHTMLページ | Hubにこのメソッドがありません。スペルを確認してください。Workerのメソッドには、暗号化されたチャネルを使ってください。 |
| 手順3の`invalid_grant` | コードが、取得から{{< duration authorization-code-ttl >}}を過ぎているか、すでに使われているか、別の`VERIFIER`のものです。手順2からやり直してください。 |

## 次のステップ {#next-steps}

- [OAuth API](/docs/reference/oauth-api/): すべてのリクエストと、ブラウザーのないコンピューター向けのフローを確認します。
- [アプリの認可](/docs/self-hosting/app-authorization/): 各権限の内容と、管理者がアプリを全員に公開する方法を確認します。
- [エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/): `leapmux`コマンドでエージェントを待つ方法を確認します。
