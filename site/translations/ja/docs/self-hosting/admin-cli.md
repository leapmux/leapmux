---
title: "稼働中のHubを管理する"
description: "LeapMux Hubの管理者がleapmux adminで行う作業を説明します。設定の変更、アカウントの作成、パスワードの再設定、アクセス権の取り消し、スクリプト用トークンの発行を扱います。"
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

このページでは、管理者がよく行う作業を説明します。どの作業にも`leapmux admin`を使います。このコマンドは、どのコンピューターからでも、稼働中のHubに対して実行できます。

一部の作業は、アプリでも行えます。**Preferences → Administration**では、Hubの設定と、[Hub全体のアプリ](/docs/self-hosting/app-authorization/)を変更できます。アカウント、セッション、ほかのユーザーのWorker、トークン、サインインプロバイダーを管理するには、このページのコマンドが必要です。

Hubが起動しない場合や、サインインできる管理者がいない場合は、代わりに「[アクセスを回復する](/docs/self-hosting/recover/)」の手順を使ってください。新しいHubで最初の管理者を用意する方法については、「[最初の管理者を作成する](/docs/self-hosting/recover/#create-the-first-administrator)」を参照してください。

## サインインする {#sign-in}

SoloモードでLeapMuxを実行しているコンピューターでは、このセクションを飛ばしてください。サインインしなくても、コマンドを実行できます。

{{< callout type="warning" >}}
新しくサインインすると、同じHubについて保存されているサインイン情報が、権限も含めて置き換えられます。`admin:`の権限だけでサインインすると、ほかの`leapmux`コマンドが動作しなくなります。そのため、次の手順のように、管理者用のサインイン情報は専用のフォルダーに保存してください。
{{< /callout >}}

1. LeapMuxの外のシェルで、独自の設定とサインイン情報を使う2つ目のコマンドを作成します。次の行をシェルの起動ファイルに追加すると、以後も使えます。

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. 必要な権限を指定してサインインします。Webブラウザーが開くので、そこで承認します。

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. 結果を確認します。

   ```bash
   leapmux-admin admin user list
   ```

   管理には[権限の昇格](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)が必要なため、最初の管理コマンドを実行すると、ブラウザーがもう一度開きます。そこで**Verify**をクリックします。その後、コマンドがアカウントの一覧を出力します。

Webブラウザーのないコンピューターでは、手順2のコマンドに`--device-code`を追加してください。別のデバイスのブラウザーで使うアドレスとコードが出力されます。

以降の説明では、コマンドを`leapmux admin`と表記します。2つ目のコマンドを作成した場合は、`leapmux-admin admin`を使ってください。

エージェントが誤ってHubを操作しないように、`leapmux admin`は、LeapMuxのタブの中では実行できないようになっています。エージェントを実行するOSアカウントには、管理者のサインイン情報を保存しないでください。エージェントは、そのアカウントのファイルを読み取れるためです。

## 設定を変更する {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

複数のフィールドがある設定は、JSONで指定します。`set`で変更されるのは、指定したフィールドだけです。

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

シークレットは`set-secret`で指定します。Hubはシークレットを暗号化し、どのコマンドもその値を再び表示することはありません。

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>`を実行すると、デフォルト値に戻ります。各コマンドの応答には、変更がすぐに有効になるか（`hot`）、再起動後に有効になるか（`restart`）が表示されます。すべてのキーの一覧は、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」にあります。

## アカウントを作成する {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

コマンドを実行すると、パスワードの入力を求められます。このパスワードを本人に伝え、**Preferences → Account**で変更するように依頼してください。

- Hubがメールを送信する場合、アドレスが正しいとわかっているときは、`--email-verified`を追加してください。追加しないと、本人が最初のサインイン時にアドレスを確認する必要があります。
- 別の管理者を作成するには、`--admin`を追加してください。

ユーザーは、このパスワードの代わりに、GitHubなどの[プロバイダー](/docs/self-hosting/sign-in-providers/)でサインインすることもできます。

## アカウントを変更する {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Hubには、常に1人以上の管理者がいます。管理者が1人もいなくなる操作は、Hubが拒否します。自分の管理者権限を取り消すには、`--force`を追加してください。

## パスワードを再設定する {#reset-a-password}

{{< callout type="warning" >}}
この操作を行うと、そのユーザーのすべてのセッションとすべてのアプリの認証情報が無効になり、すべてのパスキーが削除されます。自分のパスワードを再設定した場合は、自分のサインインも無効になります。
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

コマンドを実行すると、新しいパスワードの入力を求められます。そのユーザーのWorkerは、独自の認証情報を使うため、接続されたままです。

## アクセス権を取り消す {#end-access}

| 作業 | コマンド |
| --- | --- |
| 1つのセッションを終了する | `leapmux admin session revoke <session>` |
| 1人のユーザーのすべてのセッションとアプリの認証情報を無効にする | `leapmux admin session revoke-user alice` |
| 1つのアプリの認証情報またはサービストークンを取り消す | `leapmux admin api-token revoke <token>` |
| 委任トークン（1つのWorker上のタブが使う認証情報）を取り消す | `leapmux admin delegation-token revoke <token>` |
| Workerを削除する | `leapmux admin worker deregister <worker>` |
| 未使用の登録キーを取り消す | `leapmux admin worker reg-key revoke <key>` |
| アカウントを削除する | `leapmux admin user delete alice` |

IDは、同じグループの`list`コマンドで確認できます。たとえば、`leapmux admin session list --user alice`を実行します。

`user delete`を実行すると、そのユーザーのworkspaceも削除され、そのユーザーのすべてのWorkerがHubから削除されます。それらのマシンにあるファイルは残ります。管理者を削除するには、`--force`を追加してください。

盗難の場合は、「[デバイスを盗まれた場合](/docs/security/end-access/#a-device-was-stolen)」の手順に従ってください。

## スクリプト用のトークンを発行する {#issue-a-token-for-a-script}

CIジョブなどのスクリプトは、ブラウザーでサインインできません。管理者が`leapmux admin api-token issue`を使って、スクリプト用のトークンを発行します。

コマンドは、「CIからエージェントを実行する」の「[トークンを作成する](/docs/guides/run-in-ci/#1-create-a-token)」にあります。アカウント、名前、権限を変更すれば、どのスクリプトにも使えます。これらのコマンドでは、専用のサインインを使います。`leapmux-admin`には`admin:`の権限しかなく、サインインに含まれる権限を超えるトークンは発行できないためです。

次の規則が適用されます。

- **アカウント:** トークンで利用できるのは、そのトークンのアカウントに属するWorkerとworkspaceだけです。`ci-bot`のような新しいアカウントにはWorkerがないため、そのトークンで利用できるものはありません。先に、そのアカウントでWorkerを登録してください。
- **有効期間:** 必ず`--ttl`を設定し、有効期間を秒単位で指定してください。トークンが自動的に更新されることはありません。アカウントのパスワードを変更すると、トークンは無効になります。`--ttl`を指定しない場合、トークンの有効期間は、自分のサインインの残りの有効期間と同じで、最大{{< duration absolute-cap >}}です。Soloモードの場合に限り、`--ttl`を指定しないトークンは{{< duration access-token >}}有効で、[OAuth API](/docs/reference/oauth-api/#refresh-a-token)用のリフレッシュトークンが付きます。
- **権限:** スクリプトに必要な権限だけを許可してください。各権限については、「[アプリの認可](/docs/self-hosting/app-authorization/)」で説明しています。`--scope`を指定しない場合、トークンには、`admin:`の権限と`worker:setup`を除くすべての権限が付与されます。
- **使用:** スクリプトは、`leapmux auth login --hub <url> --with-token`でサインインします。このコマンドは、標準入力からトークンを読み取ります。
- **終了:** スクリプトで`leapmux auth logout`を実行しないでください。実行すると、Hub上のトークンが無効になります。
- **管理:** スクリプトで`leapmux admin`コマンドを使うことを前提にしないでください。これらのコマンドには権限の昇格が必要で、人がブラウザーで確認しなければなりません。[そのうちの6つ](/docs/security/authentication/#elevation-on-the-command-line)は、どのサービストークンを使っても、Hubが拒否します。

Hubがメールを送信できる場合は、新しいトークンが発行されるたびに、アカウントの所有者にメッセージが届きます。

## Workerとネットワークを確認する {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list`は、すべてのユーザーのWorkerを表示します。ステータス`active`は、Workerが登録済みであることを示します。`ONLINE`列は、現在接続されているかどうかを示し、`LAST SEEN`は、最後に接続していた時刻を示します。
- `network status`は、Hubが待ち受けている各アドレス、アドレスの設定元、Hubがそのアドレスで待ち受けできなかった場合のエラーを表示します。

## CAPTCHAとレート制限を変更する {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider`には、`altcha`（デフォルト）、`recaptcha_v3`、`turnstile`を指定できます。プロバイダーを変更すると、CAPTCHAも有効になります。`--provider`を省略すると、`set`は現在のプロバイダーの値を変更するだけで、CAPTCHAは有効にしません。

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

無効にした制限は、`set`を実行しても有効になりません。有効にするには、`leapmux admin rate-limit enable <operation>`を使ってください。各制限が数える対象は、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」で確認できます。

## IDの書き方 {#how-to-write-an-id}

- **ユーザー:** ユーザー名、ID、またはIDの先頭の4文字以上を指定します。`username:<name>`と`id:<id>`を使うと、それぞれユーザー名またはIDとしてだけ解釈されます。
- **アプリ、サインインプロバイダー、APIトークン:** ID、IDの先頭の4文字以上、または名前を指定します。
- **Worker、セッション、登録キー、委任トークン:** ID、またはIDの先頭の4文字以上を指定します。名前は使えません。

## 関連ページ {#related}

- [`leapmux admin`](/docs/reference/commands/admin/): すべてのコマンドとフラグの一覧です。
- [アクセスを回復する](/docs/self-hosting/recover/): Hubが稼働していなくても使える手順です。
- [サインインと権限の昇格](/docs/security/authentication/): コマンドがブラウザーを開く理由を説明しています。
- [Workerを管理する](/docs/self-hosting/managing-workers/): スクリプトからWorkerを登録する方法と、Workerを削除する方法を説明しています。
