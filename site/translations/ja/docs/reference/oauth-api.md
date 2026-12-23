---
title: "OAuth API"
description: "LeapMuxのHubが受け付けるすべてのOAuth 2.1リクエストを説明します。PKCEを使う認可コード、デバイス認可、リフレッシュ、取り消し、ステップアップ認証、すべてのエラーコードを扱います。"
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

このページでは、プログラムがLeapMuxのHubのアカウントへのアクセス権の取得、更新、取り消しを行うための仕様を説明します。初めてアプリを作る場合は、「[LeapMuxと連携するアプリを作る](/docs/guides/build-an-app/)」から始めてください。アプリに関する管理者向けの規則は、「[アプリの認可](/docs/self-hosting/app-authorization/)」にあります。

HubはOAuth 2.1の認可サーバーです。PKCE（RFC 7636）、ネイティブアプリ（RFC 8252）、デバイス認可（RFC 8628）、取り消し（RFC 7009）、動的登録（RFC 7591）、RFC 8414とRFC 9728のメタデータドキュメントを実装しています。

例では、Hubとして`https://hub.example.com`を使用します。

## フローを選ぶ {#choose-a-flow}

| 目的 | フロー |
| --- | --- |
| 同じコンピューターでブラウザーを開けるプログラム、またはWebサーバーで動作するプログラムで、アクセス権を取得する | [PKCEを使う認可コード](#authorization-code-with-pkce) |
| サーバーやコンテナーなど、ブラウザーのないコンピューターでアクセス権を取得する | [デバイス認可](#device-authorization) |
| すでに持っている認証情報で、機密性の高い操作を行う | [ステップアップ認証](#step-up)（権限を昇格させるための本人確認） |

```mermaid
sequenceDiagram
  autonumber
  participant App as 自分のアプリ
  participant Browser as ユーザーのブラウザー
  participant Hub as LeapMux Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: PKCEを使う認可コード
    App->>Browser: コードチャレンジを付けて/oauth/authorizeを開く
    Browser->>Hub: ユーザーがサインインし、アプリを許可
    Hub-->>Browser: コードを付けてアプリにリダイレクト
    Browser-->>App: code、state
    App->>Hub: コードとベリファイアを付けてPOST /oauth/token
    Hub-->>App: access_token、refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: デバイス認可
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code、user_code、verification_uri
    Browser->>Hub: ユーザーがコードを入力し、アプリを許可
    loop 5秒ごと
      App->>Hub: デバイスコードを付けてPOST /oauth/token
      Hub-->>App: authorization_pending、その後トークン
    end
  end
```

## エンドポイント {#endpoints}

| エンドポイント | ボディ | 呼び出し元 |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | 誰でも |
| `GET /.well-known/oauth-protected-resource` | | 誰でも |
| `POST /oauth/register` | JSON、最大16 KiB | 誰でも（Hubが許可している場合） |
| `GET /oauth/authorize` | | ユーザーのブラウザー |
| `POST /oauth/consent` | フォーム | Hubの同意ページ |
| `POST /oauth/device-authorization` | フォーム | アプリ |
| `GET`と`POST /oauth/device` | フォーム | ユーザーのブラウザー |
| `POST /oauth/token` | フォーム | アプリ |
| `POST /oauth/step-up` | フォーム（省略可） | アプリ（アクセストークンを使用） |
| `GET /oauth/credential` | | アプリ（アクセストークンを使用） |
| `POST /oauth/revoke` | フォーム | アプリ |
| `GET /oauth/apps/<client-id>/icon` | | 同意ページ（検証済みのアプリの場合） |

「フォーム」は、`application/x-www-form-urlencoded`を意味します。

**HubはCORSヘッダーを送信しません。**\ 別のオリジンのページにあるJavaScriptは、これらのエンドポイントもAPIも呼び出せません。Webアプリの場合は、Confidentialアプリを使い、自分のサーバーからHubを呼び出してください。

Hubの前段にあるプロキシは、`/oauth/`と`/.well-known/`を通過させる必要があります。

## ディスカバリー {#discovery}

最初に`/.well-known/oauth-authorization-server`を読み取り、各エンドポイントのアドレスをそこから取得してください。

- `code_challenge_methods_supported`は、常に`["S256"]`です。
- `response_types_supported`は、常に`["code"]`です。
- `authorization_response_iss_parameter_supported`は`false`です。リダイレクトの応答に、`iss`パラメーター（RFC 9207）はありません。
- `registration_endpoint`は、Hubが[動的登録](#dynamic-registration)を許可している場合にだけ存在します。

Hubは、自身のアドレスがわからない場合、`503`を返します。その場合、管理者は`public_url`を設定する必要があります。

## アプリの登録 {#app-registration}

すべてのリクエストに`client_id`が必要です。このIDは、[アプリを登録する](/docs/preferences/account/#register-your-own-app)と取得できます。

| 種類 | シークレット | 用途 |
| --- | --- | --- |
| Public（`none`） | なし。PKCEがアプリを保護します。 | コマンドやデスクトップアプリなど、ユーザーがインストールするプログラム |
| Confidential（`client_secret_basic`または`client_secret_post`） | Hubが登録時に一度だけ表示します。 | 自分で運用するサーバー |

Confidentialアプリは、`/oauth/token`、`/oauth/device-authorization`、`/oauth/revoke`を呼び出すたびに認証を行います。シークレットは、HTTP Basic認証で送信するか、フォームの`client_secret`として送信します。Publicアプリからは、シークレットを送信しないでください。送信すると、Hubはそのリクエストを拒否します。

### リダイレクトアドレス {#redirect-addresses}

Hubは、登録時に次の規則を確認します。

- アドレスは最大16個で、重複は認められません。
- 各アドレスは絶対URIで、`#`、`*`、改行を含みません。
- ユーザーのコンピューターを除き、どのホストでも`https://`を使用します。ユーザーのコンピューターでは、`http://127.0.0.1`と`http://localhost`も使用できます。`http://[::1]`などのIPv6アドレスは使用できません。
- アプリは、`com.example.app:/callback`のような独自のスキームも使用できます。スキームにはドットを含める必要があり、アドレスにホストを含めることはできません。

認可の際、アドレスは、登録済みのアドレスのいずれかと一致する必要があります。例外が1つあります（RFC 8252）。`127.0.0.1`と`localhost`では、すべてのポートが一致とみなされます。そのため、`http://127.0.0.1/callback`を登録し、空いているポートを使用してください。

### 動的登録 {#dynamic-registration}

`POST /oauth/register`は、管理者なしでアプリを作成します。デフォルトでは無効で、その場合、Hubは`403` `access_denied`を返します。このエンドポイントで作成したアプリは、すべてのユーザーに表示され、未検証の状態です。`admin:`で始まる権限は要求できません。また、管理者が許可するまで、ステップアップ認証も使用できません。

| リクエストのフィールド | 必須 | 値 |
| --- | --- | --- |
| `client_name` | はい | 同意ページに表示される名前です。最大128バイトです。 |
| `scope` | はい | アプリが要求できる権限です。スペースで区切ります。 |
| `redirect_uris` | `authorization_code`を使う場合 | 「[リダイレクトアドレス](#redirect-addresses)」を参照してください。 |
| `grant_types` | いいえ | デフォルトは`["authorization_code", "refresh_token"]`です。3つ目の値は`urn:ietf:params:oauth:grant-type:device_code`です。 |
| `token_endpoint_auth_method` | いいえ | `none`（デフォルト）、`client_secret_basic`、`client_secret_post`のいずれかです。 |
| `client_uri` | いいえ | アプリのホームページです。最大512バイトです。 |

応答は`201`です。受け入れられた値がそのまま返され、`client_id`、`client_id_issued_at`（秒単位のUnix時間）が追加されます。Confidentialアプリの場合は、`client_secret`も追加されます。応答の`scope`には、ほかの権限に含まれる権限も示されます。

## PKCEを使う認可コード {#authorization-code-with-pkce}

1. `A-Z a-z 0-9 - . _ ~`の文字を使って、43〜128文字のランダムな`code_verifier`と、ランダムな`state`を作成します。
2. ユーザーのブラウザーで、次のアドレスを開きます。

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. ユーザーがサインインし、Hubから求められた場合は本人確認を行い、アプリを許可または拒否します。その後、ブラウザーがリダイレクトアドレスを開きます。

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. `state`が、送信した値と等しいことを確認します。
5. {{< duration authorization-code-ttl >}}以内に、コードを交換します。

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   応答の内容は、「[トークンの応答](#the-token-response)」で説明しています。

パラメーターの規則は次のとおりです。

- `state`、`code_challenge`、`code_challenge_method=S256`は必須です。
- `scope`は省略できます。省略した場合、アプリは、`admin:`で始まる権限と`worker:setup`を除き、登録に含まれるすべての権限を要求します。除外される権限が必要な場合は、名前を指定して要求してください。
- `installation_name`は省略できます。最大128バイトです。ユーザーには、**Preferences → Apps**で表示されます。

`client_id`または`redirect_uri`が有効でない場合、Hubはエラーページを表示し、リダイレクトしません。

**コードは1回だけ使えます。**\ 使用済みのコードを、正しいベリファイアとともに誰かが再び送信すると、Hubは`invalid_grant`を返し、最初の交換で発行した認証情報も失効させます。そのため、このリクエストを繰り返さないでください。応答を受け取れなかった場合は、手順1からやり直してください。

## デバイス認可 {#device-authorization}

このフローは、Hub全体のアプリでだけ機能します。個人用アプリの場合、Hubは`400` `invalid_client`を返します。アプリには、グラントタイプ`urn:ietf:params:oauth:grant-type:device_code`が必要です。

1. フローを開始します。

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | 応答のフィールド | 値 |
   | --- | --- |
   | `device_code` | 以降のリクエストで使うシークレットです。表示しないでください。 |
   | `user_code` | `ABC-DEF`のような、ユーザー向けのコードです。 |
   | `verification_uri` | ユーザーがコードを入力するページです。 |
   | `verification_uri_complete` | コードが入力済みの、同じページです。 |
   | `expires_in` | `600`秒です。 |
   | `interval` | `5`秒です。 |

2. `verification_uri`と`user_code`をユーザーに表示します。
3. `interval`で示された秒数ごとに、トークンを要求します。

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

アプリがトークンを受け取るまで、Hubは次のいずれかのコードとともに`400`を返します。

| `error` | 対処 |
| --- | --- |
| `authorization_pending` | そのまま続けてください。 |
| `slow_down` | リクエストの間隔を5秒延ばして、続けてください。 |
| `access_denied` | 中止してください。ユーザーが拒否しました。 |
| `expired_token` | 中止してください。{{< duration device-code-ttl >}}以内に回答がありませんでした。 |
| `invalid_grant` | 中止し、最初からやり直してください。コードがすでに使用されたか、Hubがそのコードを認識していません。Hubを再起動した場合も、未完了のリクエストはすべて終了します。 |

## トークンの応答 {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in`と`refresh_expires_in`の単位は秒です。
- `scope`は、その認証情報で現在できることを示します。ユーザーが許可した権限のうち、アプリの登録の範囲内にあるものです。管理者は、登録の範囲をいつでも縮小できます。

アクセストークンは、ヘッダー`Authorization: Bearer <access_token>`で送信してください。アドレスやフォームに含めたアクセストークンを、Hubは受け付けません。

## トークンをリフレッシュする {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

応答のフィールドはトークンの応答と同じですが、`user_id`と`username`はありません。この2つは、最初の応答の値を保存しておいてください。

- **リフレッシュするたびに、新しいリフレッシュトークンが発行されます。**\ 新しいアクセストークンを使う前に、保存してください。古いリフレッシュトークンは無効になります。
- **応答を受け取れなかったリクエストは、繰り返せます。**\ 60秒以内であれば、同じ古いリフレッシュトークンで、同じ新しいトークンをもう一度取得できます。
- **60秒を過ぎた古いリフレッシュトークンの使用は、盗用と見なされます。**\ その場合、Hubは認証情報を失効させます。そのため、1つのリフレッシュトークンを2台のコンピューターで絶対に使わないでください。
- **`scope`でできるのは、権限を減らすことだけです。**\ 権限を増やすには、新しい認可を開始してください。
- **認証情報には期限があります。**\ {{< duration refresh-token >}}間リフレッシュしないと失効し、リフレッシュしていても、ユーザーが許可してから最長{{< duration absolute-cap >}}で失効します。その後、Hubは`invalid_grant`を返します。

## 認証情報を確認する {#describe-a-credential}

アクセストークンを付けて`GET /oauth/credential`を呼び出すと、アプリは自身の認証情報の内容を確認できます。権限は必要ありません。

| フィールド | 値 |
| --- | --- |
| `token_id`、`client_id` | 認証情報と、それを保持するアプリです。 |
| `user_id` | アカウントです。 |
| `username` | 権限`account:read`がある場合だけ含まれます。 |
| `scope` | 権限です。 |
| `expires_in` | アクセストークンの期限が切れるまでの秒数です。 |

## 認証情報を取り消す {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Hubが認証情報を失効させるため、アクセストークンもリフレッシュトークンも使えなくなります。Hubは、空のボディとともに`200`を返します。認識していないトークンの場合も`200`を返すため、トークンが有効かどうかを試すことは、誰にもできません。

次の場合、Hubはリクエストを拒否します。

- `400` `invalid_request`: `token`がありません。または、Publicアプリで`client_id`がありません。
- `400` `invalid_grant`: トークンが別のPublicアプリのものです。
- `401` `invalid_client`: シークレットがないか、誤っています。または、トークンが別のConfidentialアプリのものです。

## ステップアップ認証 {#step-up}

機密性の高い操作には、[権限の昇格](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)が必要です。ユーザーは、ブラウザーで本人確認をもう一度行う必要があります。権限の昇格がない場合、APIは、コード`failed_precondition`とヘッダー`Leapmux-Elevation-Required: 1`を付けて`400`を返します。[登録でステップアップ認証が許可されている](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)場合、アプリは権限の昇格を要求できます。アプリが新しいトークンを受け取ることはありません。{{< duration elevation-window >}}の間、既存の認証情報で機密性の高い操作を行えるようになります。機密性の高い操作を行うたびに時間が延長され、合計で最大{{< duration elevation-cap >}}続きます。

アカウントの作成など、[管理者用の6つの操作](/docs/security/authentication/#elevation-on-the-command-line)は、ステップアップ認証を行ってもアプリからは実行できません。その場合の応答に、このヘッダーはありません。

ステップアップ認証の方法は、アプリが認証情報を取得した方法によって異なります。

**デバイスコードで取得した場合、または管理者から受け取った場合:**

1. `Authorization`ヘッダーにアクセストークンを付けて、`POST /oauth/step-up`を送信します。応答のフィールドは、[デバイス認可](#device-authorization)と同じです。
2. ページとコードをユーザーに表示します。
3. 応答が`{"elevated": true}`になるまで、デバイスコードを付けて`/oauth/token`へのリクエストを繰り返します。
4. 操作をもう一度行います。

**認可コードで取得した場合:**

1. 「[PKCEを使う認可コード](#authorization-code-with-pkce)」と同じように`/oauth/authorize`を開きます。ただし、`scope`は付けず、`step_up=token:<token_id>`を付けます。
2. `/oauth/token`でコードを交換します。`Authorization`ヘッダーで、認証情報のアクセストークンも送信します。Confidentialアプリは、ここではシークレットをフォームで送信します。
3. 応答は`{"elevated": true}`です。操作をもう一度行います。

ステップアップ認証のコードを`/oauth/token`に送信したときの応答は、次のとおりです。

| 応答 | 意味 |
| --- | --- |
| `401` `invalid_token` | アクセストークンがないか、無効です。コードは有効なままなので、もう一度試せます。 |
| `400` `invalid_grant` | アクセストークンが別の認証情報のものか、認証情報がすでに失効しています。 |

`/oauth/step-up`の応答は、次のとおりです。

| 応答 | 意味 |
| --- | --- |
| `401` `invalid_token` | アクセストークンがないか、誤っているか、失効しています。 |
| `403` `unauthorized_client` | このアプリには、ステップアップ認証の使用が許可されていません。 |
| `400` `browser_step_up_required` | 認証情報は、認可コードで取得したものです。2つ目の方法を使用してください。 |
| `400` `unsupported_credential` | Workerがタブのために保持する認証情報では、権限を昇格できません。 |

LeapMux Desktopは、自身のセッションに対して同じ方法を使います。その際は`step_up=session:<session_id>`を付けます。サインイン用のコードを交換すると、トークンの代わりに、セッションCookieと`{"signed_in": true}`が返されます。

## エラー {#errors}

ほとんどのエラーは、RFC 6749と同じくJSONです。

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| ステータス | ボディ | 発生する場合 |
| --- | --- | --- |
| `400` | JSON（`invalid_request`、`invalid_grant`、`invalid_scope`、`unauthorized_client`、`unsupported_grant_type`、または上記の表のコード） | リクエストを、そのままの内容では処理できません。 |
| `400` | JSON（`invalid_client_metadata`または`invalid_redirect_uri`） | `/oauth/register`がフィールドを拒否しました。 |
| `400` | テキスト | フォームの形式が不正であるか、`/oauth/device`のコードが不明です。 |
| `401` | JSON（`invalid_client`または`invalid_token`）と、ヘッダー`WWW-Authenticate` | アプリまたはアクセストークンが受け入れられませんでした。 |
| `401` | テキスト（`not authenticated`） | サインインせずに、`/oauth/consent`または`/oauth/device`に`POST`を送信しました。 |
| `403` | JSON（`access_denied`または`unauthorized_client`） | 登録の受け付けが無効になっているか、アプリにステップアップ認証の使用が許可されていません。 |
| `403` | ページまたはテキスト | ユーザーが先に本人確認を行う必要があるか、`admin:`で始まる権限を許可する資格がありません。 |
| `405` | テキスト（`method not allowed`） | HTTPメソッドが誤っています。 |
| `413` | JSON（`invalid_client_metadata`） | 登録の内容が16 KiBを超えています。 |
| `429` | JSON（`slow_down`） | 1つのIPアドレスからのリクエストが多すぎます。Hubは、ブラウザーでのサインインが不要なすべての`/oauth/`エンドポイントを合わせて、10分間に600回まで許可します。 |
| `500` | テキスト（`internal server error`） | Hubの内部で処理に失敗しました。もう一度試してください。 |
| `503` | JSON（`server_error`） | Hubが自身のアドレスを認識していません。 |

`/oauth/authorize`でのエラーは、`error`と`error_description`としてリダイレクトアドレスに送られます。ただし、`client_id`または`redirect_uri`が誤っている場合を除きます。`error`は、上記のコードのほかに、`access_denied`または`unsupported_response_type`になることがあります。

## 関連ページ {#related}

- 「[LeapMuxと連携するアプリを作る](/docs/guides/build-an-app/)」では、これらのリクエストを最初から最後まで使います。
- 「[アプリの認可](/docs/self-hosting/app-authorization/)」には、すべての権限の一覧があります。
- 「[アクセス権を取り消す](/docs/security/end-access/)」では、ユーザーがアプリのアクセス権を取り消す方法を説明します。
