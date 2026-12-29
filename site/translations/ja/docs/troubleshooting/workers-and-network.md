---
title: "マシンとネットワークの問題を解決する"
description: "マシンがオフラインと表示される、Workerを登録できない、SSH接続に失敗する、Hubがリバースプロキシの背後で動作しないなどの問題の対処方法を説明します。"
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

LeapMuxがいずれかのマシンに接続できない場合、またはHubがリバースプロキシの背後で動作しない場合は、このページを参照してください。各セクションでは、最初に症状を示します。

多くの確認は、特定の1台のコンピューターでだけ行えます。そのため、各確認には、行う場所を示しています。Workerは、エージェントを実行するマシンで動作するLeapMuxのプログラムです。Hubは、ユーザーとWorkerを接続するサーバーです。

## マシンがオフラインと表示される {#a-machine-shows-offline}

**Workers**セクションでマシンに赤い点が表示されるか、ランチャーでマシンを選択できません。このマシンのWorkerが、Hubに接続されていません。

Workerは、少なくとも4分に1回、自動的に再接続を試みます。この段階では、Workerを再起動しないでください。エージェントがまだ作業している可能性があり、再起動するとそのエージェントが終了します。次の確認を、順番に行ってください。

1. **自分のコンピューターで:** マシンの名前の下の**Refresh Status**をクリックします。コマンドラインを使える場合は、`leapmux worker list`を実行します。点が緑色になるか、`ONLINE`列に`true`と表示されれば、マシンに問題はありません。
2. **マシンのある場所で:** マシンの電源が入っていて、スリープしておらず、ネットワークに接続されていることを確認します。
3. **マシン上で:** `leapmux daemon worker status`を実行し、次の行を確認します。
   - `Registration: Unregistered`: 「[Workerが登録されていない](#the-worker-is-unregistered)」を参照してください。
   - `Worker: Stopped`または`Worker: Failed`: `leapmux daemon worker start`を実行してください。
   - `Hub:`に間違ったアドレスが表示される: 正しいアドレスで[Workerをもう一度登録](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)してください。
   - `Connection: Disconnected`: `Last error`を読み、次の確認に進んでください。
4. **マシン上で:** `curl -sI https://hub.example.com/`などで、Hubのアドレスにアクセスします。応答がない場合は、ファイアウォール、プロキシ、またはマシンのDNSが接続を妨げているか、Hubが動作していません。マシンに必要なのは、Hubのポートへの外向きの接続だけです。内向きの接続は必要ありません。
5. **マシン上で:** `leapmux daemon worker logs -n 100`を実行し、最後のメッセージを次の表で探します。

| ログの内容 | 原因 | 対処 |
| --- | --- | --- |
| `connection refused`、`no such host`、またはタイムアウト | マシンがHubに接続できません。 | 手順4の確認を行ってください。Hubが`127.0.0.1`でだけ待ち受けている場合、ほかのマシンにはHubの[プロキシのアドレス](/docs/self-hosting/reverse-proxy/)が必要です。 |
| `no such host`またはタイムアウト（Linuxで、Hubのアドレスが`.local`で終わる場合） | Linuxの`leapmux`コマンドは、`/etc/hosts`とDNSだけで名前を検索します。`.local`の名前は通常、ローカルネットワークの名前解決の仕組みであるmDNSによって提供されますが、このコマンドはmDNSを使用しません。 | マシンの`/etc/hosts`に、HubのIPアドレスと名前を追加してください。例: `192.168.1.20 nas.local` |
| `x509: certificate …` | マシンがHubの証明書を信頼していません。 | 公的な認証局が発行した証明書を使用するか、独自の認証局をマシンのシステムに追加してください。 |
| `HTTP 401`または`HTTP 403` | HubがWorkerを認識していないか、プロキシがWorkerを拒否しています。 | 「[HTTP 401またはHTTP 403](#http-401-or-http-403)」を参照してください。 |
| `HTTP 426 Upgrade Required` | プロキシがWebSocket接続を転送していません。 | `/ws/`以下のWebSocket接続を転送してください。「[リバースプロキシ](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do)」を参照してください。 |
| 一定の間隔で、`disconnected from hub, reconnecting...`が繰り返される | プロキシが、通信のない接続を早く閉じすぎています。 | プロキシのタイムアウトを1分以上に設定してください。 |
| `the hub refused this worker's public keys` | Hubに保存されている、このWorkerの鍵が異なります。 | 「[HubがWorkerの鍵を拒否した](#the-hub-refused-the-keys-of-a-worker)」を参照してください。 |
| `the hub reports that this worker was deleted` | 誰かがWorkerを削除しました。 | [Workerをもう一度登録](/docs/machines/outbound-worker/)してください。 |

4分を超えても新しい接続の試行がログに記録されない場合は、`leapmux daemon worker restart`でWorkerを再起動してください。再起動すると、Workerのエージェントとシェルが終了し、その後、エージェントは自動的に再び起動します。

次の2種類のマシンでは、マシン上での確認方法が異なります。

- **LeapMuxがSSHで接続するマシン:** 「[マシンにSSHで接続できない](#a-machine-does-not-connect-over-ssh)」に進んでください。
- **コンテナー内のWorker:** `leapmux daemon worker logs`の代わりに、`docker logs <container>`を実行してください。

### HTTP 401またはHTTP 403 {#http-401-or-http-403}

Workerは登録を保持し、再試行を続けます。最初に、何がWorkerを拒否しているかを調べてください。

- **プロキシが拒否している場合:** 403の場合は、通常これが理由です。プロキシが、`/ws/worker`でサインインを求めています。`/ws/`では、サインインの要求をオフにしてください。Workerは、自身のトークンをHubに送信するためです。
- **Hubがトークンを認識していない場合:** 401で5回拒否されると、そのことがログに記録されます。原因は、次のいずれかです。
  - Workerが別のHubに属しています。
  - 誰かが、7日以上前にWorkerを削除しました。
  - Hubのデータベースが、古いバックアップから復元されました。
  - 管理者がトークンのペッパーを変更したか、`encryption.key`を置き換えました。この場合、HubのすべてのWorkerが影響を受けます。

Hubがトークンを認識しなくなった場合は、Workerをもう一度登録してください。

1. **アプリで:** **Workers**の一覧にマシンがまだ表示されている場合は、マシンのメニューから**Deregister…**\ を選択します。
2. **マシン上で:** `leapmux daemon worker stop`を実行します。
3. **マシン上で:** データディレクトリ（デフォルトでは`~/.local/share/leapmux/worker`）の`credentials.json`を削除します。
4. [マシンをもう一度登録](/docs/machines/outbound-worker/)します。

`worker.db`は削除しないでください。このファイルには、ワークスペースのタイトルと共有メモリが入っています。手順1で、唯一のコピーを削除することへの同意をLeapMuxが求めた場合は、同意してください。マシンをもう一度登録すると、そのコピーが再び使われます。

### Workerが登録されていない {#the-worker-is-unregistered}

`start`または`run`で「the Worker is unregistered」と表示されます。コマンドが使用するデータディレクトリに、マシンの登録情報がありません。

- マシンを一度も登録していない場合は、[マシンを登録](/docs/machines/outbound-worker/)してください。
- `register`で`--data-dir`または`--config`を使用した場合は、今回も同じフラグを指定してください。
- `sudo`を使った場合など、`register`を別のアカウントで実行した場合は、そのアカウントを使用するか、正しいアカウントでもう一度登録してください。

### HubがWorkerの鍵を拒否した {#the-hub-refused-the-keys-of-a-worker}

Hubは、登録時にWorkerの鍵を保存します。その後、Workerの`credentials.json`ファイルの鍵が変わると、HubはWorkerを拒否し、Workerは停止します。

- **自分で登録したWorker:** 同じHubに[もう一度登録](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)してください。
- **LeapMux Desktop、`solo`、または`dev`のWorker:** LeapMuxを再起動してください。LeapMuxが、新しいWorkerを自動的に登録します。

## マシンはオンラインだが、「Connection interrupted」と表示される {#a-machine-is-online-but-says-connection-interrupted}

Hubはマシンを認識していますが、使用中のウィンドウとマシンとの接続が失われています。これは、スリープの後やネットワークの変更後に起こります。マシンの名前の下の**Retry Connection**をクリックしてください。解決しない場合は、ページを再読み込みしてください。この間も、エージェントは作業を続けます。

## 「Worker public key changed」と表示される {#leapmux-says-worker-public-key-changed}

マシンが、以前とは別の鍵を提示しています。ユーザーが判断するまで、LeapMuxはこのマシンに何も送信しません。最初に**Reject**を選択してください。次に、マシン上で`leapmux daemon worker status`を実行し、[鍵を比較](/docs/machines/workers/#when-the-key-of-a-machine-changed)してください。

## Workerを登録できない {#i-cannot-register-a-worker}

`leapmux daemon worker register`のメッセージを読んでください。各メッセージの意味については、「[登録に失敗する場合](/docs/machines/outbound-worker/#when-registration-fails)」を参照してください。

## マシンにSSHで接続できない {#a-machine-does-not-connect-over-ssh}

LeapMuxは、いずれかのコンピューターで`ssh`コマンドを実行します。実行するのは、自分のコンピューター、または一覧で`via`の後に表示されるWorkerです。そのコンピューターで、次の確認を行ってください。

```bash
ssh -o BatchMode=yes <machine> true
```

コマンドがエラーを出力する場合、問題はLeapMuxではなく、SSHの設定にあります。LeapMux Desktopはパスワードの入力を求めることができるため、LeapMux Desktopの場合、パスワードに関するエラーは問題になりません。コマンドが何も出力しない場合は、マシンの名前の下にLeapMuxが表示するテキストを、次の一覧で探してください。

- **「Sign-in required」:** LeapMuxには、パスワードまたはパスフレーズが必要です。自動接続の際に、LeapMuxがその入力を求めることはありません。**Sign In**をクリックしてください。
- **「Permission denied」:** マシンが鍵を拒否したか、LeapMuxがパスワードの入力を求めることができませんでした。入力を求めるのは、LeapMux Desktopだけです。`leapmux up`または別のWorkerの場合は、パスフレーズのない鍵を使用するか、鍵を`ssh-agent`に読み込んでください。
- **「SSH host key changed」:** 「[SSH host key changed（SSHホスト鍵が変更された場合）](/docs/machines/ssh-hosts/#ssh-host-key-changed)」を参照してください。
- **「OpenSSH client ('ssh') was not found on PATH」:** `ssh`を実行するコンピューターにOpenSSHをインストールし、そのコンピューターでLeapMuxを再起動してください。
- **「unsupported remote platform」または「unsupported remote OS」:** SSH経由では、LeapMuxはLinux（`amd64`、`arm64`）と、Appleシリコン搭載MacのmacOSに対応しています。Windowsの場合は、[マシンにLeapMuxをインストール](/docs/machines/outbound-worker/)してください。
- **「is mounted noexec」または「is not writable」:** [詳細オプション](/docs/machines/ssh-options/#advanced-options)の**Remote dir**で、別のフォルダーを選択してください。
- **「direct transport mode requires a valid http(s) Hub URL」:** マシンから接続できるアドレスが、LeapMuxに設定されていません。**Transport**を**Auto**に設定するか、[アドレスを追加](/docs/machines/ssh-options/#direct-in-solo-mode)してください。
- **「identity_file … must reside inside …」:** 秘密鍵を`~/.ssh`に移動するか、SSHの設定ファイルで`IdentityFile`を設定してください。

### LeapMux Desktopがパスワードの入力を求めない {#leapmux-desktop-does-not-ask-for-a-password}

**Preferences → Desktop → Interactive SSH authentication**を開いてください。LeapMuxが検出した内容が、**Diagnostics**の部分に表示されます。

- **入力を求める機能がオフになっている:** **Enable interactive SSH prompts**をオンにしてください。また、マシンのオプションで、**Require non-interactive SSH only**がオフになっていることを確認してください。
- **OpenSSHが8.5より古い:** OpenSSHを更新し、**Refresh**をクリックしてください。
- **「SSH agent: Not detected」:** デスクトップから起動したアプリには、`SSH_AUTH_SOCK`が引き継がれないことがあります。`~/.ssh/config`で`IdentityAgent`を設定するか、ログインシェルのプロファイルで`SSH_AUTH_SOCK`をエクスポートしてください。その後、**Refresh**をクリックしてください。1Password、Secretive、BitwardenのSSHエージェントの場合も同様です。
- **Linuxで、パスワードを保存する選択肢がない:** LeapMuxには、`secret-tool`プログラムと、GNOME Keyringなどの動作中のパスワードストアが必要です。

### 保存したパスワードの入力をもう一度求められる {#leapmux-asks-again-for-a-saved-password}

LeapMuxが保存済みのパスワードを使用するのは、サーバーの鍵と質問がどちらも同じ場合だけです。サーバーがパスワードを1回拒否すると、LeapMuxはそのパスワードを再び送信しません。**Sign In**をクリックし、パスワードをもう一度入力してください。古いパスワードを削除するには、マシンのメニューから**Forget Saved Password**を選択してください。

### WebアプリにSSHを実行できないと表示される {#the-web-app-says-that-it-cannot-run-ssh}

ブラウザーは、`ssh`を実行できません。「[sshを実行するマシンを選ぶ](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)」で、そのようなマシンを追加する3つの方法を説明しています。

### マシンを削除した後、リモートのエージェントが停止した {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…**\ を選択すると、**Deregister linked LeapMux Worker**の選択を解除しない限り、エージェントも終了します。接続だけを閉じるには、**Disconnect SSH**を選択してください。

## ページは読み込まれるが、ターミナルが接続されない {#the-page-loads-but-terminals-do-not-connect}

アプリはプロキシのアドレスで開きますが、ターミナルは空のままで、ほかのウィンドウでの変更も表示されません。プロキシが、WebSocket接続を正しく転送していません。

サーバーで`leapmux daemon hub logs`を実行し、Hubのログを確認してください。

- **`websocket upgrade failed`と`is not authorized for Host`が記録されている場合:** プロキシが`Host`ヘッダーを変更しているか、ポートを取り除いています。ヘッダーを変更せずに渡してください。443以外のポートでnginxを使用している場合は、`$host`の代わりに`$http_host`を使用してください。
- **メッセージがない場合:** プロキシが接続を転送していません。使用しているファイルを、[テスト済みの設定ファイル](/docs/self-hosting/reverse-proxy/)と比較してください。

## プロキシの背後で何度もサインインを求められる {#i-must-sign-in-again-and-again-behind-a-proxy}

1. ブラウザーのアドレスを確認します。**Secure cookies**がオンの場合、または**Public base URL**に同じホストの`https://`で始まるアドレスを設定している場合、サインインできるのは、`https://`で始まるアドレスだけです。`http://`では、ブラウザーがCookieを拒否します。
2. [Hubの3つの設定に関する手順](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)を行います。その手順の順序に従ってください。その後、すべてのユーザーがもう一度サインインする必要があります。
3. 数日間使用しなかったときにだけサインアウトされる場合は、[セッションの有効期間](/docs/self-hosting/configuration-reference/#hub-settings)を長くします。

## すべてのセッションにプロキシのアドレスが表示される {#all-sessions-show-the-address-of-the-proxy}

セッションの一覧で、すべてのユーザーに同じアドレスが表示されます。または、1人のユーザーがパスワードを間違えると、ほかのユーザーもブロックされます。Hubは、まだプロキシを信頼していません。

1. **Preferences → Administration → Network Access → Trusted reverse proxies**に、プロキシのアドレスを追加します。コンテナー内のHubの場合、このアドレスは[Dockerネットワークのゲートウェイ](/docs/self-hosting/reverse-proxy/#other-setups)です。**Secure cookies**がオフで、**Public base URL**が`https://`で始まらない場合、この変更の後、このプロキシ経由でLeapMuxを使うすべてのユーザーが、もう一度サインインする必要があります。
2. 何も変わらない場合は、プロキシがどちらのヘッダーを書き込むかを確認します。同じページの**Header of the trusted proxies**で`Forwarded`を選択しない限り、Hubは`X-Forwarded-For`を読み取ります。プロキシがもう一方のヘッダーだけを書き込む場合、Hubはどのユーザーのアドレスも特定できません。

## 関連ページ {#related}

- [自分のマシン（Worker）](/docs/machines/workers/): 各状態とボタンの意味を確認します。
- [サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/): HubまたはWorkerが起動しない場合に参照します。
- [サインインとデータの問題を解決する](/docs/troubleshooting/auth-and-data/): アカウント、パスキー、データベースについて確認します。
