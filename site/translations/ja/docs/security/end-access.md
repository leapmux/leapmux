---
title: "アクセス権を取り消す"
description: "LeapMuxを使うデバイスを盗まれたときの対処と、アプリ、ブラウザー、Worker、ユーザーのアクセス権や、Hubのすべての認証情報を取り消す方法を説明します。"
type: docs
weight: 3
source_blob: c05e3682102ea7f7275a107e4d330d3371b82084
---

このページでは、デバイスを盗まれたときの対処と、自分のアカウントやHubに対するそのほかのアクセス権を取り消す方法を説明します。

## デバイスを盗まれた場合 {#a-device-was-stolen}

別のデバイスで、次の手順をこの順序で実行してください。盗まれたデバイスでLeapMuxをSoloモードだけで使っていた場合は、Hubもそのデバイスにあったため、有効なのは手順5だけです。

1. **デバイスのパスキーを削除します。** **Preferences → Account**を開きます。**Passkeys**で、該当するパスキーの横にある**Remove**をクリックします。パスキーはパスワードの変更後も使えるため、この手順を最初に行ってください。それが唯一のパスキーで、パスワードもない場合は、ここでLeapMuxが新しいパスワードの入力を求めます。
2. **デバイスのWorkerの登録を解除します**（Workerを実行していた場合）。サイドバーの**Workers**セクションで、マシンのメニューを開き、**Deregister…**\ を選択します。この手順を行わないと、デバイスのファイルを持つ人が、ユーザーの権限で操作できる認証情報を引き続き取得できます。別のWorkerがある場合は、この手順を行うと、アプリが[タイトルの新しい鍵](/docs/self-hosting/managing-workers/#remove-a-worker)を作成します。そのため、そのデバイスでは、それ以降に付けたワークスペースのタイトルを読み取れません。別のWorkerがない場合は、Workerを追加するまで、タイトルの古い鍵が引き続き使われます。アプリが新しい鍵を作成したら、「[Recovery Keyを保存する](/docs/preferences/account/#save-your-recovery-key)」を参照して、Recovery Keyをもう一度ダウンロードします。
3. **パスワードを変更します。** **Password**で新しいパスワードを入力し、**Change Password**をクリックします。これにより、ほかのすべてのセッション、すべてのアプリの認証情報、すべてのサービストークンが失効します。盗んだ人がその間に作成したものも含まれます。
4. **アカウントを確認します。** メールアドレス、パスキー、連携済みのアカウントが自分のものであること、**Sessions**に**This session**と表示されたセッションだけがあること、**Workers**のすべてのマシンに見覚えがあることを確認します。
5. **LeapMuxの管理外にあるアクセス権を取り消します。** デバイスには、コーディングエージェントのサインイン情報、SSH鍵、Gitのトークンも保存されていました。それぞれをプロバイダー側で取り消し、デバイスのSSH鍵をほかのマシンから削除します。

**サインインできない場合**や、LeapMuxがどの本人確認の方法も受け付けない場合は、サインインページの**Can't sign in?**\ のリンクから[アカウントを回復](/docs/preferences/account/)してください。このリンクが表示されるのは、Hubがメールを送信できる場合だけです。アカウントを回復すると、手順1と3が同時に行われます。その後で手順2を実行してください。

**管理者**が、手順1〜3を代わりに実行することもできます。

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password`は、新しいパスワードの入力を求め、そのユーザーのすべてのパスキーを削除し、すべてのセッション、アプリの認証情報、サービストークン、委任トークンを失効させます。`admin worker deregister`は、そのユーザーの[タイトルの鍵](/docs/self-hosting/managing-workers/#remove-a-worker)を置き換えられません。そのユーザーに別のWorkerがある場合は、ユーザーが次にアプリを開いたときに、アプリが鍵を置き換えます。

盗まれたWorkerのディスクには、会話とターミナルの出力が暗号化されずに保存されています。すべてのWorkerで、OSのディスク暗号化を使用してください。

## アクセス権を種類ごとに取り消す {#end-one-kind-of-access}

| 取り消す対象 | アプリでの操作 | コマンドでの操作 |
| --- | --- | --- |
| 1台のコンピューター上の1つのアプリ、または1つのサービストークン | **Preferences → Apps → Revoke** | `leapmux`コマンドの場合は、そのコンピューターで`leapmux auth logout` |
| すべてのコンピューター上の1つのアプリ | **Preferences → Apps → Disconnect** | |
| 自分のブラウザーの1つ、または1台のコンピューター上のLeapMux Desktop | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| 自分のほかのすべてのブラウザーとデスクトップアプリ | **Preferences → Account → Sessions → Sign Out All Others** | |
| 現在使用中のものを除く、自分のすべてのブラウザーとアプリ | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| 1つのWorker | マシンのメニューの**Deregister…** | `leapmux worker deregister <worker>` |
| ほかのユーザーの1つのブラウザー | | `leapmux admin session revoke <session>` |
| ユーザーのすべてのブラウザーとアプリ | | `leapmux admin session revoke-user <user>` |
| ユーザーのすべてのブラウザー、アプリ、パスキー | | `leapmux admin user reset-password <user>` |
| Hubのすべての認証情報 | | [ペッパーをローテーションする](/docs/security/encryption-and-data/#end-every-credential-at-once) |

取り消しは直ちに有効になります。Hubは、その認証情報で開かれているすべての接続も閉じるため、アプリが以前に開いたチャネルを通じて読み取りを続けることはできません。`leapmux recover`による変更は、数秒以内に稼働中のHubに反映されます。

- **新しいパスワード**を設定しても、パスキーは削除されません。Workerは独自の認証情報を持つため、そのアクセス権も失われません。
- **パスキーを削除**しても、そのパスキーですでにサインインしたセッションは終了しません。**Sessions**で終了してください。
- **セッションを終了**しても、そのセッションのサインインに使われたパスワードやパスキーは削除されません。どちらかを持つ人は再びサインインできるため、盗難に遭った後の対処としては不十分です。

## 関連ページ {#related}

- [サインインと権限の昇格](/docs/security/authentication/): それぞれの認証情報と、その有効期間を説明します。
- [アカウントと接続済みアプリ](/docs/preferences/account/): パスキー、パスワード、接続済みアプリをアプリで管理する方法を説明します。
- [稼働中のHubを管理する](/docs/self-hosting/admin-cli/): ユーザーとトークンを扱うコマンドを説明します。
