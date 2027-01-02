---
title: "アプリの認可"
description: "LeapMux Hubへのアクセスをユーザーに要求するプログラムについて、登録、要求できる権限の選択、保証、信頼できなくなったときの廃止の方法を説明します。"
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

このページでは、管理者がHubのすべてのユーザー向けにアプリを登録する方法、制限する方法、利用を終了する方法を説明します。アプリとは、ユーザーの許可を得たうえで、そのユーザーのアカウントを使うプログラムです。`leapmux`コマンドとLeapMux Desktopも、この仕組みで動作します。

- 自分のアカウントでアプリを許可する、または接続を解除するには、「[アカウントと接続済みアプリ](/docs/preferences/account/#connected-apps)」を参照してください。
- アプリを開発するには、「[LeapMuxと連携するアプリを作る](/docs/guides/build-an-app/)」を参照してください。
- ユーザーがGitHubや会社のアカウントでサインインできるようにするには、「[サインインプロバイダー](/docs/self-hosting/sign-in-providers/)」を参照してください。

## アプリを登録できるユーザー {#who-can-register-an-app}

| 登録の種類 | 作成できるユーザー | アプリの表示と許可ができるユーザー |
| --- | --- | --- |
| 個人用 | すべてのユーザー（**Preferences → Apps**） | 登録したユーザーだけ |
| Hub全体 | 管理者（**Preferences → Administration → Hub-Wide Apps**） | Hubのすべてのユーザー |

ほかのユーザーにとって、個人用アプリは存在しないのと同じです。Hubはそのアプリを一覧に表示しません。アプリへのリンクを開いても、不明なアプリの場合と同じメッセージが表示されます。

## すべてのユーザー向けにアプリを登録する {#register-an-app-for-everybody}

1. **Preferences → Administration → Hub-Wide Apps**を開き、**Register a Hub-Wide App**をクリックします。
2. アプリがアクセスを要求するときに、ユーザーに表示される名前を入力します。
3. リダイレクトアドレスを1行に1つずつ入力します。Hubがユーザーを戻す先は、これらのアドレスだけです。規則は「[OAuth API](/docs/reference/oauth-api/#redirect-addresses)」で説明しています。
4. 種類を選択します。**Public**は、ユーザーがインストールするプログラム用です。**Confidential**は、シークレットを安全に保管できるサーバー用です。
5. アプリが要求できる権限を選択します。ほかの権限を含む権限を選択すると、含まれる権限もフォームで選択され、ロックされます。含まれる権限を外すには、先に、それを含む権限の選択を解除します。
6. **Register**をクリックします。Confidentialアプリの場合は、ここでシークレットをコピーしてから、**Done**をクリックします。Hubがシークレットを再び表示することはできません。

アプリが、クライアントIDとともに一覧に表示されます。このIDを開発者に伝えてください。後でアプリを変更するには、アプリの横にある**Edit**をクリックします。

コマンドでも同じ登録ができます。

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="PreferencesのAppsカテゴリ。接続済みアプリの空の一覧と、App registrationsの下に並ぶ3つの組み込みアプリ。各アプリにバッジ、クライアントID、権限、ボタンを表示" caption="登録ごとに、権限と、管理者が保証しているかどうかが表示されます。" >}}

## 権限 {#permissions}

権限は、アプリの登録と、各ユーザーの同意の両方に対して設定されます。登録の権限が上限です。ユーザーは、アプリが要求する権限を確認し、すべてを許可するか、すべてを拒否します。

- **どの権限を許可しても、ユーザー自身にできないことはアプリにもできません。** アプリができるのは、アプリを許可したユーザーにできることだけです。
- **権限を減らすと、すぐに反映されます。** 登録から権限を削除すると、既存のすべての認証情報は、次のリクエストからその権限を失います。権限を再び追加すると、以前その権限があった認証情報に権限が戻ります。
- **`admin:`で始まる権限では、登録と許可の両方に管理者が必要です。** アプリを登録する人も、アプリを許可する人も、管理者でなければなりません。
- **どの権限があっても、アプリには実行できない操作があります。** 「[アプリには決してできないこと](/docs/security/authentication/#what-an-app-can-never-do)」に一覧があります。

次の表は、アプリがアクセスを要求するときにユーザーに表示される文を示します。括弧内は日本語訳です。これらの権限のほとんどは、暗号化されたチャネルを通じてWorkerを操作するためのものです。アプリが通常のHTTPSリクエストで使える権限は、「[LeapMuxと連携するアプリを作る](/docs/guides/build-an-app/#what-works-over-https)」で確認できます。

| 権限 | 同意ページの文 | 含まれる権限 |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator.（ユーザー名、メールアドレス、管理者かどうかを含むプロフィールを読み取ります） | |
| `account:write` | Change your profile and your account settings, including your password.（プロフィールとアカウントの設定を変更します。パスワードの変更も含まれます） | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout.（ワークスペース、タブ、レイアウトを読み取ります） | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal.（ワークスペースとタブを作成したり、名前を変更したり、移動したり、閉じたりします。タブを閉じると、そのエージェントまたはターミナルが停止します） | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one.（Workerの一覧を、システム情報とSSHマシンも含めて表示し、Workerに接続します） | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join.（Workerの名前の変更と登録の解除、マシンの参加に使うキーの管理を行います） | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers.（Workerのコマンドラインツール、シェルの起動ファイル、エージェントのスキルを調べ、更新します） | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal.（ターミナルを開かずに、マシンで任意のコマンドを実行します） | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them.（コーディングエージェントのセッションを、すべてのメッセージも含めて読み取ります） | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests.（コーディングエージェントにプロンプトを送り、承認リクエストに回答します） | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles.（エージェントの共有メモリを、指示とロールも含めて読み取ります） | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines.（エージェントの共有メモリを変更します。すべてのマシンですべてのエージェントが従う指示の変更も含まれます） | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs.（オートメーション、そのイベント、その実行を読み取ります） | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected.（オートメーションを作成・変更します。このアプリが接続していないときでも、後でマシン上でエージェントを起動しコマンドを実行します） | `automation:read`、`worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints.（Doorbellエンドポイント経由でオートメーションを起動します） | |
| `automation:deposit` | Send sealed events to your automations.（暗号化されたイベントをオートメーションに送信します） | |
| `artifact:read` | Read your saved artifacts and their revision history.（保存されたアーティファクトと、その改訂履歴を読み取ります） | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs.（保存されたアーティファクトの公開、改訂、リンク、非表示、復元を行い、アーティファクトを表示するタブを開閉します） | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions.（ターミナルセッションの出力を読み取ります） | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands.（ターミナルセッションを開き、制御します。任意のコマンドの実行も含まれます） | `terminal:read`、`worker:exec` |
| `file:read` | Browse and read files on your machines.（マシンのファイルを参照し、読み取ります） | `worker:read` |
| `file:write` | Create and replace files on your machines.（マシンにファイルを作成し、既存のファイルを置き換えます） | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history.（リポジトリのGitの状態として、ステータス、ブランチ、差分、履歴を読み取ります） | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories.（リポジトリでコミットとプッシュを行い、ブランチを作成または削除します） | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach.（プライベートネットワークの内側から、そこから接続できる任意のアドレスへのネットワーク接続を開きます） | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests.（ブラウザータブのページを、テキスト、スクリーンショット、コンソールメッセージ、ネットワークリクエストも含めて閲覧します） | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them.（ブラウザータブを制御し、ページを開いたり、クリックや入力を行ったり、ファイルをアップロードしたり、スクリプトを実行したりします） | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers.（オプトインしたWorkerのデスクトップ画面、ウィンドウおよびアクセシビリティのメタデータ、録画、Computer Useの監査ログを閲覧します） | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers.（オプトインしたWorkerでクリック、入力、プログラムの起動、アプリケーションの制御を行います） | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit.（ローカルでのオプトインの上限内で、モード制限や停止ショートカットなどのComputer Useポリシー設定を変更します） | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential.（このHubの管理情報として、すべてのアカウント、設定、Worker、認証情報を読み取ります） | |
| `admin:users` | Administer every account on this hub, including resetting passwords.（このHubのすべてのアカウントを管理します。パスワードの再設定も含まれます） | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers.（このHubの設定を変更します。セキュリティポリシーとサインインプロバイダーも含まれます） | `admin:read` |
| `admin:workers` | Administer every worker on this hub.（このHubのすべてのWorkerを管理します） | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations.（このHubのアプリの登録を追加、編集、保証、廃止、削除します） | `admin:read` |

`worker:exec`、`terminal:write`、`agent:write`、`automation:write`、`file:write`、`browser:write`、`computer:write`、`computer:admin`、`worker:setup`のいずれかがあると、アプリはWorkerのアカウントの権限でマシンを操作できます。`file:write`も含まれるのは、シェルが実行するファイルを、アプリが書き込めるためです。`automation:write`は、アプリが切断された後もエージェントを起動してコマンドを実行できます。`computer:read`、`computer:write`、`computer:admin`がデフォルトの権限セットに含まれることはありません。これらを使用するには、Workerマシンでの明示的なローカルオプトインが必要です。コマンドを実行するだけのアプリには、`worker:exec`を選択してください。この権限では、ターミナルにアクセスできません。`memory:write`自体は何も実行しませんが、エージェントは、この権限を持つアプリが書き込んだ指示に従います。

[ブラウザータブ](/docs/cli/agent-browser/)での2つの操作には、権限がもう1つ必要です。Workerのファイルをアップロードするには`file:read`、別のWorkerのネットワークを使うには`tunnel:open`が必要です。

## アプリを保証する {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="Deploy Botという名前のアプリについて、Authorize an unverified app?と尋ねるページ。赤い警告、アカウント、アプリの戻り先アドレス、チェックマーク付きの権限の一覧と、DenyボタンおよびAllowボタンを表示" caption="誰も保証していないアプリの場合に、ユーザーに表示される画面です。" >}}

新しい登録は、すべて未検証の状態で始まります。未検証の間は、同意ページに警告が表示され、アプリのアイコンは表示されません。アプリの運営者と動作を把握している場合は、アプリの横にある**Vouch**をクリックするか、次のコマンドを実行してください。

```bash
leapmux admin app verify <client-id>
```

警告が表示されなくなり、アプリの一覧に、保証した人が表示されます。保証を取り消すには、**Withdraw Vouch**をクリックするか、`leapmux admin app unverify <client-id>`を実行します。

## アプリが権限の昇格を要求できるようにする {#let-an-app-ask-for-elevation}

機密性の高い操作には、[権限の昇格](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)が必要です。ユーザーは、ブラウザーで本人確認をもう一度行います。デフォルトでは、新しいアプリはこの昇格を要求できません。信頼できるアプリに必要な場合は、**Allow Step-Up**をクリックするか、次のコマンドを実行してください。

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
ユーザーが本人確認を行うと、アプリは{{< duration elevation-window >}}、自身のすべての権限を機密性の高い操作に使えます。使うたびに時間が延長され、合計で最大{{< duration elevation-cap >}}続きます。`account:write`も許可されている場合は、パスワードの変更も含まれます。
{{< /callout >}}

この許可を取り消すには、**Refuse Step-Up**をクリックするか、`leapmux admin app deny-elevation <client-id>`を実行します。有効な昇格も、アプリの次のリクエストで終了します。

## アプリの利用を終了する {#end-an-app}

- **Retire**を使うと、Hubのすべてのユーザーについて、登録と、その登録のすべての認証情報が無効になります。アプリを信頼できなくなったときに使ってください。権限の昇格は不要なので、すぐに実行できます。

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete**を使うと、登録が完全に削除されます。この操作はコマンドでだけ実行でき、認証情報が一度も発行されていないアプリに限り使えます。

  ```bash
  leapmux admin app delete <client-id>
  ```

3つの組み込みアプリ（`leapmux`コマンド、LeapMux Desktop、`leapmux admin api-token issue`で発行したトークンが属するアプリ）は、廃止、削除、編集ができません。変更できるのは、権限の昇格を要求できるかどうかだけです。

## アプリが自身を登録できるようにする {#let-apps-register-themselves}

一部のプログラムは、自身をHubに登録します（RFC 7591）。この機能はオフになっています。オンにすると、Hubにアクセスできるすべての人が、信頼できそうな名前のアプリを作成できるためです。必要な場合は、次のコマンドでオンにしてください。

```bash
leapmux admin settings set open_app_registration true
```

自身を登録したアプリは、すべてのユーザーに表示されます。最初は未検証の状態です。`admin:`の権限を要求することはできません。権限の昇格も、管理者が許可するまで要求できません。

## Soloモード {#solo-mode}

Soloモードでも、アプリが得るのは、許可した権限だけです。ただし、同じコンピューターで、自分のOSアカウントで動作するプログラムには、権限は必要ありません。そのようなプログラムには、[すべてのアクセス権](/docs/security/trust-model/#solo-mode)があります。

## 関連ページ {#related}

- [OAuth API](/docs/reference/oauth-api/): リクエストと応答の仕様です。
- [サインインと権限の昇格](/docs/security/authentication/): 有効期間を説明しています。アクセス権を取り消す方法は、「[アクセス権を取り消す](/docs/security/end-access/)」で説明しています。
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register): すべてのフラグの一覧です。
