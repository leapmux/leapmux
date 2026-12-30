---
title: "サインインとデータの問題を解決する"
description: "パスワードが拒否される、パスキーを使えない、プロバイダーでサインインできない、アプリがアクセス権を失った、ワークスペースが消えた、Hubが起動しないなどの問題の対処方法を説明します。"
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

このページでは、サインインできない場合、アプリがアクセス権を失った場合、データが見つからない場合の対処方法を説明します。一部の対処は、Hubの管理者に依頼する必要があります。管理者は、「[稼働中のHubを管理する](/docs/self-hosting/admin-cli/)」で説明しているとおり、任意のコンピューターで`leapmux admin`コマンドを実行します。

## Hubがパスワードを拒否する {#the-hub-refuses-my-password}

`invalid credentials`というメッセージが表示されます。ユーザー名とパスワードのどちらが間違っているかを、Hubは示しません。

1. ユーザー名を確認します。使われる文字は、英小文字、数字、ハイフンだけです。これまで常にパスキーまたはプロバイダーでサインインしていた場合は、アカウントにパスワードがないことがあります。以前と同じ方法でサインインします。
2. ページに**Can't sign in?**\ が表示されている場合は、それをクリックし、メールで[アカウントを回復](/docs/preferences/account/#recover-your-account)します。
3. 表示されていない場合は、新しいパスワードを管理者に依頼します。管理者は`leapmux admin user reset-password <user>`を実行します。この操作を行うと、すべてのブラウザーとアプリからサインアウトされ、パスキーが削除されます。

メッセージが`too many attempts`の場合は、表示された時間が過ぎるまで待ってください。

どの管理者もサインインできない場合は、Hubのホストで[`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password)を使用してください。Hubを停止する必要はありません。

## サインインした後、サインインページが再び表示される {#after-i-sign-in-the-sign-in-page-appears-again}

`secure_cookies`の設定がオンになっていますが、Hubを`http://`で開いています。そのため、ブラウザーがCookieを拒否します。Hubを`https://`で開いてください。HubでHTTPSが設定されていない場合は、[リバースプロキシ](/docs/self-hosting/reverse-proxy/)をセットアップしてください。

## 最初の管理者を作成するよう求められる {#leapmux-asks-me-to-create-the-first-administrator}

「Welcome to LeapMux」というページは、Hubにアカウントがないことを示します。

- **新規のHubの場合:** フォームに入力してください。このアカウントが管理者になります。そのため、ほかの人がHubに接続できるようになる前に作成してください。
- **以前はHubにアカウントがあった場合:** Hubが空のデータディレクトリで起動しています。アカウントを作成しないでください。「[再起動後にワークスペースとアカウントがなくなった](#my-workspaces-and-accounts-are-gone-after-a-restart)」を参照してください。

## アカウントを作成できない {#i-cannot-create-an-account}

サインインページに**Sign Up**のリンクがないか、ページに「Sign-up disabled」と表示されます。サインアップは、デフォルトでオフです。管理者が、次のいずれかを行います。

- ユーザーのアカウントを作成します: `leapmux admin user create <username>`
- すべての人にサインアップを許可します: `leapmux admin settings set signup_enabled true`

## 「Verify Your Email」だけが表示される {#leapmux-shows-only-verify-your-email}

Hubがメールを送信する設定になっているため、LeapMuxを使う前に、メールアドレスを確認する必要があります。

1. メールを探します。迷惑メールフォルダーも確認します。コードは30分間有効で、5回まで入力できます。
2. コードを入力するか、メールのリンクをクリックします。
3. メールが届かない場合は、1分後に**Resend Code**をクリックします。それでも届かない場合は、管理者に連絡します。Hubのメール設定が間違っている可能性があります。

管理者がメールアドレスを確認済みにすることもできます: `leapmux admin user update <user> --email-verified true`

## パスキーの選択肢がない、または無効になっている {#the-passkey-option-is-missing-or-disabled}

| 症状 | 理由 | 対処方法 |
| --- | --- | --- |
| **Passkey**が無効で、安全なページについての説明が表示される | アドレスが`http://`で始まっています。 | Hubを`https://`で開くか、`http://localhost`で開いてください。 |
| **Passkey**がない、または`origin is not allowed for passkey ceremonies`というメッセージが表示される | `public_url`のアドレスとは別のアドレスでHubを開いています。 | 設定されたアドレスでHubを開いてください。設定が間違っている場合は、管理者が修正します: `leapmux admin settings set public_url https://hub.example.com` |
| **Passkey**がなく、アドレスがIPアドレスである | パスキーにはホスト名が必要です。`127.0.0.1`もIPアドレスです。 | Hubにホスト名を付けてください。自分のコンピューターでは、`http://localhost:<port>`を使用してください。 |
| LeapMux Desktopに**Passkey**がない | デスクトップアプリでは、パスキーを使えません。 | **Sign In with Your Browser**をクリックしてください。 |
| Soloモードで**Passkey**がない | Soloモードで使えるのは、パスワードだけです。 | パスワードを使用してください。 |

## ブラウザーに自分のパスキーが表示されない {#my-browser-does-not-offer-my-passkey}

**Sign In with Passkey**をクリックしても、ブラウザーに、Hubのパスキーが1つも表示されないか、自分のアカウントのパスキーが表示されません。

- **パスキーが別のデバイスにある場合:** ブラウザーのウィンドウで、スマートフォンやセキュリティキーなど、別のデバイスを選択してください。
- **パスキーをこのデバイスまたはこのセキュリティキーで作成した場合:** ユーザー名を入力した後でなければブラウザーが見つけられないパスキーの可能性がありますが、LeapMuxはユーザー名を求めません。パスキーを[もう一度作成](#create-a-passkey-again)してください。

ほかにサインインする方法がない場合は、サインインページの**Can't sign in?**\ を使用するか、パスワードの再設定を管理者に依頼してください。どちらの場合も、アカウントのパスキーがすべて削除されます。

### パスキーをもう一度作成する {#create-a-passkey-again}

1. パスワードなど、別の方法でサインインします。
2. **Preferences → Account**を開きます。**Passkeys**で、古いパスキーの横にある**Remove**をクリックします。それが唯一のパスキーで、パスワードがない場合、LeapMuxはここで新しいパスワードを求めます。
3. **Add Passkey**をクリックし、ブラウザーの指示に従います。

手順2を省略すると、「This device or security key already has a passkey for your account」と表示されます。

「This device or security key cannot create the passkey」と表示された場合、そのデバイスは、パスキーを保存できないか、PIN、指紋、顔のいずれによる確認も求めません。セキュリティキーにPINを設定するか、別のデバイスを使用してください。

## パスキーが使えなくなった {#my-passkey-does-not-work-any-more}

メッセージが`the Hub did not accept this passkey`の場合は、まずもう一度試してください。パスキーを選択できる時間は5分間です。同じメッセージが再び表示される場合、そのパスキーは、すでにアカウントから削除されています。ブラウザーに再び表示されないように、ブラウザーまたはデバイスのパスキーマネージャーからも削除してください。

アカウントを回復した場合と、管理者がパスワードを再設定した場合は、すべてのパスキーが削除されます。新しいパスワードでサインインし、[パスキーをもう一度追加](/docs/preferences/account/#add-a-passkey)してください。

唯一のパスキーが入ったデバイスを紛失した場合は、サインインページの**Can't sign in?**\ を使用するか、パスワードの再設定を管理者に依頼してください。

## GitHub、Googleなどのプロバイダーでのサインインに失敗する {#a-sign-in-with-github-google-or-another-provider-fails}

| 症状 | 対処方法 |
| --- | --- |
| プロバイダーのボタンがない | 管理者が`leapmux admin idp list`で確認します。プロバイダーが無効になっているか、まだ追加されていない可能性があります。 |
| `sign-up is disabled; no existing account linked to this identity` | このプロバイダーのアカウントに対応するLeapMuxのアカウントがありません。管理者が[アカウントを作成または連携](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong)します。 |
| **Complete Sign Up**で`invalid or expired signup token`と表示される | ユーザー名を選べる時間は5分間です。サインインページからやり直してください。 |
| `a different browser started this sign-in` | サインインを始めたブラウザーで、サインインを完了してください。 |
| プロバイダーのページに、リダイレクトアドレスに関するエラーが表示される | 管理者が[コールバックアドレス](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address)を修正します。 |

Hubを再起動すると、完了していないサインインはすべて無効になります。サインインページからやり直してください。

## 何度も本人確認を求められる {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMuxは、機密性の高い操作の前に本人確認を求めます。1回の本人確認は、{{< duration elevation-window >}}有効です。どの方法も受け付けられない場合は、アカウントに本人確認の手段がありません。

- **「This account has nothing to verify with yet」:** サインアウトし、もう一度サインインしてください。それから{{< duration fresh-authentication-window >}}以内に、**Preferences → Account**を開き、パスワードを設定してください。そのためには、メールアドレスが確認済みであるか、アカウントに連携済みのプロバイダーがある必要があります。
- **「Your passkey is the only thing this account can verify with」:** 開いたページでは、パスキーを使えません。「[パスキーの選択肢がない、または無効になっている](#the-passkey-option-is-missing-or-disabled)」の表に従ってください。パスキーがある間は、連携済みのプロバイダーを本人確認に使えません。

## `leapmux auth login`が開くページを読み込めない {#leapmux-auth-login-opens-a-page-that-does-not-load}

このコンピューターのブラウザーは、`--hub`で指定したアドレスに接続できる必要があります。そのアドレスをブラウザーで開いてください。そこでも読み込めない場合は、アドレスとVPNを確認してください。

コンピューターにブラウザーがない場合は、コードを使ってサインインしてください。コードは、別のデバイスのブラウザーで入力します。

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

コードを入力するページとして出力されたアドレスが、`http://localhost:4327/oauth/device`のように間違っている場合は、Hubが自身の公開アドレスを認識していません。管理者が次のコマンドで修正します。この修正は、Hubを見つけられないほかのアプリにも有効です。

```bash
leapmux admin settings set public_url https://hub.example.com
```

## アプリまたはコマンドに権限がない {#an-app-or-a-command-has-no-permission}

`this app was not granted the ... permission`または`permission_denied`というメッセージが表示されます。

**`leapmux`コマンドの場合:** もう一度サインインし、必要な権限をすべて指定してください。新しくサインインすると、以前のサインインは置き換えられます。そのため、これまで許可されていた権限も指定してください。その権限は、`leapmux auth status`で確認できます。

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**ほかのアプリの場合:** **Preferences → Apps → Connected apps**で、アプリの権限を確認してください。次に、アプリのサインインをもう一度始め、足りない権限を許可してください。

- `admin:`で始まる権限は、管理者ではないアカウントでは何の効果もありません。
- `the application owner disabled identity verification for this credential`は、このアプリに機密性の高い操作が許可されていないことを示します。アプリの所有者は、[これを許可](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation)できます。Hub全体のアプリの場合、所有者は管理者です。
- `this credential cannot verify your identity`は、アプリ、スクリプト用のトークン、またはタブに、この操作が許可されていないことを示します。ブラウザーで操作するか、LeapMuxの外にあるターミナルで`leapmux auth login`を実行してから操作してください。
- LeapMuxのタブで実行するコマンドは、自分のターミナルで実行する同じコマンドよりも、[許可される操作が少なくなります](/docs/cli/inside-a-tab/)。

## アプリがアクセス権を失った（`invalid_grant`） {#an-app-lost-its-access-invalid_grant}

アプリをもう一度許可してください。`invalid_grant`の後のテキストが、理由を示します。

| テキスト | 理由 |
| --- | --- |
| `token revoked` | 誰かがアプリの接続を解除した、管理者がアプリを廃止した、アカウントのパスワードが変更された、またはアプリが{{< duration refresh-token >}}アクセス権を更新しなかったことが原因です。 |
| `refresh reuse detected; token revoked` | 2つのプログラムが、同じ認証情報を使用しました。たとえば、認証情報のファイルがコピーされた場合です。自分でコピーしていないのであれば、ほかの誰かがコピーしています。コンピューターごとに、個別にサインインしてください。 |
| `this credential reached its maximum lifetime` | アクセス権の取得から{{< duration absolute-cap >}}が経過しました。 |
| `code expired or already consumed` | サインインに{{< duration authorization-code-ttl >}}を超える時間がかかったか、プログラムがコードを2回使用しました。 |

## アプリが自身を登録できない（`403`） {#an-app-cannot-register-itself-403}

プログラムが自身を登録することをHubが許可していないため、`/oauth/register`が`403`を返します。[自分でアプリを登録する](/docs/preferences/account/#register-your-own-app)か、[この登録を許可する](/docs/self-hosting/app-authorization/#let-apps-register-themselves)よう管理者に依頼してください。

## 再起動後にワークスペースとアカウントがなくなった {#my-workspaces-and-accounts-are-gone-after-a-restart}

Hubが別のデータディレクトリで起動したか、コンテナーのデータが失われました。多くの場合、以前のデータはまだ残っています。

1. Hubを停止します。空のHubにアカウントを作成しないでください。
2. Hubが現在使用しているデータディレクトリを調べます。`leapmux daemon hub status`が出力するコマンドには、`--data-dir`の後にそのディレクトリが含まれています。コンテナーの場合は、`docker inspect <container>`でボリュームを確認できます。
3. 以前のディレクトリを指定して、Hubをもう一度起動します。つまり、以前と同じ`--data-dir`、同じ設定ファイル、または同じボリュームを使います。

コンテナーのデータが保持されるのは、ボリュームの中だけです。ボリュームが必要なパスについては、「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。会話とターミナルはWorkerにあるため、コンテナーで動作するWorkerにもボリュームが必要です。

## 復元後にHubが起動しない {#the-hub-does-not-start-after-a-restore}

Hubのログに、理由が表示されます。

- `encryption key file ... is missing, but the database already contains encrypted data`: `encryption.key`ファイルが、所定の場所にありません。
- `verify keyring: ...`: `encryption.key`ファイルが、このデータベースのものではありません。
- `another Hub is already running`: バックアップの作成から、まだ30秒たっていません。しばらく待ってから、Hubをもう一度起動してください。

最初の2つのメッセージの場合は、正しい鍵ファイルを復元してください。Hubは、暗号化されたデータを変更していません。

1. データベースと同じバックアップから、`encryption.key`を取り出します。
2. Hubのデータディレクトリ、または`encryption_key_path`のパスに、そのファイルを置きます。Soloモードの場合、Hubのデータディレクトリは、LeapMuxのデータディレクトリの中にある`hub/`ディレクトリです。
3. Hubを起動します。

**鍵のコピーが1つもない場合:** このデータベースの暗号化されたデータは誰にも読み取れず、Hubはこのデータベースでは起動しません。古いデータベースを別の場所に移動し、空のデータベースでHubを起動してください。その後、アカウントをもう一度作成してください。各Workerについては、Workerを停止し、そのデータディレクトリの`credentials.json`を削除してから、[もう一度登録](/docs/machines/outbound-worker/)してください。以前のワークスペースとタブも、以前のアカウントの共有メモリも、元に戻りません。[共有メモリをエクスポートしたファイル](/docs/workspace/shared-memory/#keep-a-backup)を持っているユーザーは、そのファイルをインポートできます。

## ブラウザーまたはアプリのローカルストレージが破損している {#local-browser-or-app-storage-is-corrupted}

ローカルのIndexedDBストレージが破損すると、このデバイスの環境設定、下書き、キャッシュされたコンテンツが読み込めなくなることがあります。Hub上のワークスペース、実行中のエージェント、ターミナルはそのまま保たれます。

この操作により、このブラウザーまたはLeapMux Desktopにある全アカウントのローカル専用データが削除されます。未送信メッセージの下書き、タブの下書き、閉じたタブの履歴、このデバイスで上書きした環境設定、サイドバーのレイアウト、複数Worker間の使用量リンクが含まれます。まだどのWorkerにも保存されていない新しいワークスペースのタイトルも失われます。ほかのタイトルは、LeapMuxがWorkerから読み込み直します。

1. **Menu**ボタン（☰）をクリックし、**Troubleshooting…**\ を選択します（macOSのLeapMux Desktopでは、**LeapMux Desktop → Troubleshooting…**\ を開くこともできます）。
2. 信頼済みWorker鍵のストレージ自体が破損している場合を除き、**Also delete trusted Worker keys**はオフのままにします。オンにすると信頼済みWorker鍵が削除され、LeapMuxは初回接続時に各Workerを改めて信頼します。
3. **Reset Local Storage**をクリックし、確認のためもう一度クリックします。

LeapMuxはローカルのIndexedDBデータベースを削除し、ウィンドウを再読み込みします。別のタブまたはウィンドウが削除を妨げている場合は、ほかのLeapMuxタブを閉じてからもう一度試してください。

## 関連ページ {#related}

- [アカウントと接続済みアプリ](/docs/preferences/account/): これらの操作の通常の手順を確認します。
- [アクセスを回復する](/docs/self-hosting/recover/): サインインせずに使える方法を確認します。
- [暗号化とデータ](/docs/security/encryption-and-data/): `encryption.key`について確認します。
- [トラブルシューティング](/docs/troubleshooting/): そのほかの症状と、問題の報告方法を確認します。
