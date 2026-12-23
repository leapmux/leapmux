---
title: "サインインプロバイダー"
description: "ユーザーがGitHub、Google、Apple、または会社のアカウント（OpenID Connect）でLeapMux Hubにサインインできるようにする方法と、クライアントシークレットの更新方法を説明します。"
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

このページでは、GitHubや会社のアカウントなどのプロバイダーを追加し、ユーザーがLeapMuxのパスワードなしでHubにサインインできるようにする方法を説明します。Soloモードのアカウントは1つだけで、プロバイダーは使えません。

## 始める前に {#before-you-start}

- HubにHTTPSアドレスがあり、`public_url`にそのアドレスを設定していることを確認してください。プロバイダーは、ユーザーをこのアドレスに戻します。「[リバースプロキシ](/docs/self-hosting/reverse-proxy/)」を参照してください。
- 管理者であり、`leapmux`コマンドで[管理者権限を使ってサインイン](/docs/self-hosting/admin-cli/#sign-in)していることを確認してください。`admin:settings`が必要です。環境設定には、プロバイダー用のページはありません。
- プロバイダーでアプリケーションを登録できることを確認してください。

**アカウントを作成できる人を決めてください。** デフォルトでは、既存のアカウントが必要です。プロバイダーのすべてのユーザーが新しいアカウントを作成できるようにする場合は、サインアップを有効にしてください。

```bash
leapmux admin settings set signup_enabled true
```

サインアップが無効の場合、プロバイダーを使えるのは、同じ確認済みメールアドレスのアカウントをすでに持っているユーザーだけです。「[アカウントとメールアドレス](#accounts-and-email-addresses)」を参照してください。

## プロバイダーを追加する {#add-a-provider}

プロバイダーにはLeapMuxのコールバックアドレスが必要ですが、そのアドレスには、LeapMuxが作成するIDが含まれます。そのため、まず一時的なコールバックアドレスを使ってアプリケーションを作成し、最後に正しいアドレスに変更します。

1. プロバイダーでアプリケーションを登録します。種類はWebアプリケーションを選択します。フォームでコールバックアドレスが必須の場合は、いったん`https://hub.example.com/`と入力します。
2. プロバイダーから、クライアントIDとクライアントシークレットをコピーします。
3. プロバイダーの種類に対応するコマンドを使って、Hubにプロバイダーを追加します。例の値は、実際の値に置き換えます。

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="会社のアカウント（OIDC）" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. コマンドが出力するIDをコピーします。
5. プロバイダーで、コールバックアドレスを次の値に設定します。ホスト名とIDは、実際の値に置き換えます。

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. ブラウザーのプライベートウィンドウで、Hubのサインインページを開きます。プロバイダーのボタンが表示されます。ボタンをクリックし、Hubにアカウントがあるユーザーとしてサインインします。サインアップが有効な場合は、新しいユーザーとしてもサインインできます。

Hubを再起動しなくても、プロバイダーはすぐに使えます。

Google、Apple、OIDCの場合、Hubはまず`<issuer-url>/.well-known/openid-configuration`を読み取ります。そのため、Hubは、追加した後もこのアドレスに接続できる必要があります。

### 4つの種類 {#the-four-types}

| `--type` | 対象 | デフォルトの名前 | デフォルトのスコープ | メールアドレスの信頼 |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | 信頼する |
| `google` | Google | `Google` | `openid profile email` | 信頼する |
| `apple` | Appleでサインイン | `Apple` | `openid name email` | 信頼する |
| `oidc` | Okta、Keycloak、Auth0など、そのほかのOpenID Connectプロバイダー | `--name`の指定が必須 | `openid profile email` | `--trust-email`の指定が必須 |

同じ種類のプロバイダーを複数追加できます。それぞれに、独自のID、ボタン、コールバックアドレスがあります。`--scopes`を設定する場合は、メールアドレス用のスコープを残してください。

Hubは、確認済みのメールアドレスがないサインインを拒否します。そのため、`--trust-email=false`の場合も、OpenID Connectプロバイダーは、値が`true`の`email_verified`クレームを送信する必要があります。会社のプロバイダーがすべてこのクレームを送信するとは限らないため、事前に確認してください。

すべてのフラグの一覧は、[`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add)にあります。

### Appleでサインイン {#sign-in-with-apple}

- **`oidc`ではなく、`--type apple`を使ってください。** Appleは応答をフォームとして送信します（`response_mode=form_post`）。デフォルトでこの形式を要求するのは、この種類だけです。フォームが必要なほかのプロバイダーでは、`--response-mode form_post`を追加してください。
- **HTTPSが必須です。** ブラウザーは、この種類の応答に必要なCookieを、HTTPSでだけ送信します。
- **クライアントシークレットには有効期限があります。** Appleでは、自分でES256を使って署名するトークン（JWT）を使います。有効期間は最大6か月です。期限が切れる前に、[シークレットを置き換えて](#replace-a-client-secret)ください。

## アカウントとメールアドレス {#accounts-and-email-addresses}

`--trust-email`は、プロバイダーから受け取ったメールアドレスをLeapMuxが信頼するかどうかを決めます。

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| 同じ確認済みアドレスのアカウントがある場合 | Hubはプロバイダーをそのアカウントにリンクし、ユーザーをサインインさせます。 | Hubはアカウントをリンクしません。 |
| 新しいユーザーで、サインアップが有効な場合 | ユーザーがユーザー名を選びます。新しいアカウントのアドレスは、確認済みとして扱われます。 | ユーザーがユーザー名を選びます。Hubがメールを送信できる場合、ユーザーはアドレスを確認する必要があります。 |
| 新しいユーザーで、サインアップが無効な場合 | Hubはサインインを拒否します。 | Hubはサインインを拒否します。 |

{{< callout type="warning" >}}
`--trust-email=true`は、自分の会社のプロバイダーなど、メールアドレスを実際に確認しているプロバイダーに限り使ってください。確認していないプロバイダーや、誰でも組織を作成できるプロバイダーでは、第三者が他人のアドレスを入力し、その人のアカウントに侵入できてしまいます。
{{< /callout >}}

サインイン済みのユーザーが、環境設定でプロバイダーを追加することはできません。**Preferences → Account → Linked accounts**にはリンクが表示されますが、できるのはリンクの削除だけです。

## プロバイダーを管理する {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

無効にしたプロバイダーのボタンは表示されず、誰もそのプロバイダーでサインインできません。リンクは残るため、`enable`を実行すると、すべて元に戻ります。

### クライアントシークレットを置き換える {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

新しいシークレットは、すぐに有効になります。ID、コールバックアドレス、すべてのリンクは、そのまま残ります。

### ほかの値を変更する {#change-another-value}

変更できるのは、シークレットと、プロバイダーのオンとオフだけです。名前、スコープ、`--trust-email`など、ほかの値を変更するには、プロバイダーを削除してから追加し直してください。IDが新しくなるため、プロバイダー側のコールバックアドレスも変更してください。

### プロバイダーを削除する {#remove-a-provider}

{{< callout type="warning" >}}
この操作を行うと、アカウントとプロバイダーの間のリンクがすべて削除されます。同じ設定で新しいプロバイダーを追加しても、リンクは元に戻りません。
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

ほかのサインイン方法がないユーザーがいる場合、Hubは削除を拒否します。先に、[`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password)を使って、該当する各ユーザーにパスワードを設定してください。`--force`を指定すると、その場合でもプロバイダーが削除されます。該当するユーザーは、自分でアカウントを回復するか、管理者がパスワードを再設定するまで、サインインできなくなります。

## 問題が起きた場合 {#if-something-goes-wrong}

### プロバイダーがリダイレクトアドレスに関するエラーを表示する {#the-provider-shows-an-error-about-the-redirect-address}

プロバイダーに設定したコールバックアドレスが、Hubが送信するアドレスと異なります。スキーム、ホスト、ポート、IDを比較してください。IDは`leapmux admin idp list`で確認できます。

アドレスが`http://localhost`で始まる場合、Hubは自身の公開アドレスを認識していません。`public_url`を設定してから、もう一度試してください。

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add`を実行すると「issuer validation failed」と表示される {#add-says-issuer-validation-failed}

Hubが、プロバイダーの設定を読み取れません。`--issuer-url`を確認し、Hubが次のアドレスに接続できることを確認してください。

```bash
curl https://login.example.com/.well-known/openid-configuration
```

GoogleとAppleでは、`--issuer-url`を省略してください。

### ページに「sign-up is disabled; no existing account linked to this identity」と表示される {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

このユーザーの確認済みメールアドレスを持つアカウントがなく、サインアップも無効です。次のいずれかの方法で対処してください。2つ目と3つ目の方法では、プロバイダーに`--trust-email=true`が必要です。その場合、Hubは次回のサインイン時にアカウントをリンクします。

- **すべての新しいユーザーを受け入れる場合:** `leapmux admin settings set signup_enabled true`でサインアップを有効にします。
- **1人の新しいユーザーを受け入れる場合:** `leapmux admin user create <username> --email <address> --email-verified`でアカウントを作成します。
- **アカウントにメールアドレスがない場合:** `leapmux recover create-admin`で作成した最初の管理者などが該当します。`leapmux admin user update <user> --email <address> --email-verified true`でアドレスを追加します。

### プロバイダーがメールアドレスを返さなかったというメッセージがページに表示される {#the-page-says-that-the-provider-did-not-return-an-email-address}

メールアドレス用のスコープがないか、プロバイダーがこのユーザーの確認済みアドレスを返していません。GitHubでは`user:email`を、ほかの種類では`openid email`を残してください。OpenID Connectプロバイダーは、値が`true`の`email_verified`クレームも送信する必要があります。

### 数か月後に「Appleでサインイン」が使えなくなった {#sign-in-with-apple-stopped-after-some-months}

クライアントシークレットの有効期限が切れています。新しいトークンに署名し、[シークレットを置き換えて](#replace-a-client-secret)ください。

### 暗号化鍵の変更後に、プロバイダーを使ったすべてのサインインが失敗する {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

稼働中のHubが、新しい鍵を認識していません。Hubを再起動してください。正しい順序は、「[暗号化鍵をローテーションする](/docs/security/encryption-and-data/#rotate-the-encryption-key)」で説明しています。

## 関連ページ {#related}

- [アカウントと接続済みアプリ](/docs/preferences/account/): ユーザーから見たサインインについて説明しています。
- [稼働中のHubを管理する](/docs/self-hosting/admin-cli/): アカウントと設定に関するコマンドを説明しています。
- [アプリの認可](/docs/self-hosting/app-authorization/): 逆方向の連携、つまりHubのアカウントを使うプログラムについて説明しています。
