---
title: "SSHでマシンを追加する"
description: "sshで接続できるLinuxマシンまたはMacで、エージェントとターミナルを実行します。LeapMuxのプログラムは自動的にそのマシンにコピーされるため、事前に何もインストールする必要はありません。"
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

`ssh`で接続できるマシンを追加し、そのマシンでエージェントとターミナルを実行します。LeapMuxのプログラムは自動的にマシンにコピーされるため、事前にLeapMuxをインストールする必要はありません。

LeapMuxは、ユーザーのコンピューターの`ssh`コマンド、`~/.ssh/config`ファイル、SSH鍵を使います。接続したマシンのエージェント、ターミナル、ファイル、Git worktreeは、自分のコンピューターと同じように使えます。自分のコンピューターがスリープしている間も、エージェントはそのマシンで動き続けます。

{{< video-clip src="remote-workers-ssh" alt="外向きに接続するWorkerがすでに表示されているサイドバーからConnect SSH Hostを開き、SSH設定にあるLinuxマシンを選択して、SHA-256フィンガープリントを確認するアニメーション。続いて、LeapMuxがそのマシンにWorkerをアップロードして起動し、開いたターミナルでunameとgit statusを実行する様子" caption="SSH設定からマシンを選択し、鍵を確認して、そのマシンでターミナルを開きます。" >}}

## 始める前に {#before-you-start}

- 自分のコンピューターで、SoloモードのLeapMux Desktopまたは`leapmux up`が動作していること。ほかの構成については、「[sshを実行するマシンを選ぶ](#choose-the-machine-that-runs-ssh)」を参照してください。
- 自分のコンピューターのターミナルで、`ssh <machine>`が成功すること。`~/.ssh/config`に設定した踏み台ホストも使えます。
- マシンで、Linux（`amd64`または`arm64`）、またはAppleシリコンのmacOSが動作していること。Windowsの場合、または`ssh`で接続できないマシンの場合は、「[SSHで接続できないマシンを追加する](/docs/machines/outbound-worker/)」を参照してください。
- `claude`や`codex`などのコーディングエージェントがマシンにインストールされていて、そのマシンでサインイン済みであること。

## マシンを接続する {#connect-the-machine}

{{% steps %}}

### フォームを開く {#open-the-form}

左サイドバーの**Workers**セクションで、`>_`（**Connect SSH Host**）をクリックします。

### マシンを選択する {#choose-the-machine}

**From ~/.ssh/config**の下にある名前をクリックします。マシンが一覧にない場合は、`gpu-box`、`alice@10.0.0.42`、`alice@10.0.0.42:2222`のように、**SSH host**に入力します。

### 接続をテストする {#test-the-connection}

**Test Connection**をクリックします。LeapMuxは、マシンのオペレーティングシステムと、見つけたコーディングエージェントを表示します。

{{< screenshot src="ssh-host-dialog" alt="SSH設定にある2台のマシンのうちml-trainが選択され、緑色のテスト結果に、linux amd64と、検出されたエージェントagy、claude、codexが表示されたConnect SSH Hostダイアログ" caption="テスト結果に、オペレーティングシステムと、LeapMuxが見つけたエージェントが表示されます。" >}}

### マシンの鍵を確認する {#check-the-key-of-the-machine}

自分のコンピューターがこのマシンに一度も接続したことがない場合は、**Verify SSH Host Key**が開きます。表示されたフィンガープリントを、サーバーの管理者またはクラウドのコンソールから入手したものと比較します。一致する場合は、**Trust & Test**をクリックします。一致しない場合は、別のサーバーが代わりに応答している可能性があるため、**Cancel**をクリックします。LeapMuxは、信頼した鍵をユーザーのコンピューターの`known_hosts`ファイルに追加します。

### 接続する {#connect}

**Save & Connect**をクリックします。LeapMuxが、先に[本人確認](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)を求めることがあります。その後、LeapMuxは、自身のプログラムをマシンにコピーして起動します。マシンは、緑色の点と**SSH**バッジが付いて**Workers**に表示されます。

### 新しいマシンでエージェントを起動する {#open-an-agent-there}

新しいエージェントまたはターミナルを起動します。ランチャーで、マシンの名前が表示されているボタンをクリックし、**Worker**メニューで新しいマシンを選択します。次に、そのマシンのフォルダーを選択します。

{{% /steps %}}

**Save**をクリックすると、マシンは保存されますが、接続されません。保存したマシンは**Workers**に表示され、クリックすると接続されます。

## パスワード、パスフレーズ、セキュリティキー {#passwords-passphrases-and-security-keys}

SSHがパスワード、パスフレーズ、ワンタイムコード、またはセキュリティキーへのタッチを必要とする場合は、LeapMux Desktopが入力や操作を求めます。この機能を使うには、自分のコンピューターにOpenSSH 8.5以降が必要です。LeapMuxがパスワードまたはパスフレーズを保持する期間は、次の中から選択します。

- **Use once:** LeapMuxはすぐに破棄します。
- **Until LeapMux quits**（パスフレーズの場合）、または**This session**（パスワードの場合）: LeapMuxはメモリに保持します。デフォルトでは、12時間後、または4時間使わなかったときに破棄します。
- **オペレーティングシステムのパスワードストア**（macOSのキーチェーンなど）: ユーザーが削除するまで、LeapMuxは保持し続けます。パスワードを削除するには、マシンのメニューで**Forget Saved Password**を選択します。この操作では、保存したパスフレーズは削除されません。パスフレーズを削除するには、パスワードストアを開き、`LeapMux SSH Credentials`の項目のうち、アカウントが`key-v1`で始まるものを削除します。

LeapMuxが、ワンタイムコードまたはPINの保存を提案することはありません。2つの保持期間を変更する場合、または入力を求める機能をオフにする場合は、[**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked)を開いてください。

`leapmux up`と`leapmux`コマンドでは、LeapMuxが入力を求めることはありません。そのため、`ssh-agent`を使うなどして、入力を求められずに使える鍵が必要です。`ssh`を実行するコンピューターで、次のコマンドが成功する必要があります。

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMuxは、システムまたはパスワードマネージャーのSSHエージェントも使います。LeapMuxがこれらのシークレットを保護する方法については、「[信頼モデル](/docs/security/trust-model/)」を参照してください。

## 再接続する {#reconnect}

スリープまたはネットワーク障害の後、LeapMuxは自動的に再接続します。失敗するたびに待ち時間は長くなりますが、1分を大きく超えることはありません。すぐに接続を試すには、マシンの名前の下にある**Retry Now**または**Reconnect**をクリックしてください。

- **Sign-in required:** 自動接続時にパスワードの入力を求められることはありません。**Sign In**をクリックしてください。
- **マシンが再起動した場合:** LeapMuxは再接続し、そのマシンで自身のプログラムを起動します。エージェントは再び起動し、会話を維持します。ただし、[再起動によって中断したターンは再開されません](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)。マシンに緑色の点が付いているのに応答しない場合は、メニューで**Reconnect SSH**を選択してください。
- **自分のコンピューターでLeapMuxが再起動した場合:** **Reconnect**をクリックしてください。LeapMuxが起動するたびにマシンを接続するには、[詳細オプション](/docs/machines/ssh-options/#advanced-options)で**Auto-connect when LeapMux starts**をオンにします。

## 切断、停止、削除 {#disconnect-stop-or-remove}

マシンのメニューで操作を選択します。

| 操作 | そのマシンのエージェントとターミナル | LeapMuxでのマシンの状態 |
| --- | --- | --- |
| **Disconnect SSH** | 動き続ける | 残りますが、オフラインになります。[**Direct**トランスポート](/docs/machines/ssh-options/#transport)を使っている場合は、オンラインのままです。 |
| **Restart Worker…** | 停止し、エージェントは再び起動する | 残る |
| **Stop Worker…** | 停止する | 残ります。LeapMuxが再接続するのは、ユーザーが接続を選択したときだけです。 |
| **Remove SSH Host…** | 停止する | なくなる |

{{< callout type="warning" >}}
**Remove SSH Host…**\ を実行すると、接続中のマシンのエージェントとターミナルは終了します。残すには、ダイアログで**Deregister linked LeapMux Worker**の選択を解除してください。マシンが接続されていない場合、そのエージェントは、LeapMuxに表示されないまま動き続けます。終了するには、**Stop remote Worker daemon**を選択してください。

これが唯一のマシンの場合は、削除すると、[ワークスペースのタイトルと共有メモリ](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)も失われます。
{{< /callout >}}

## マシンのLeapMuxを更新する {#update-leapmux-on-the-machine}

より新しいバージョンをマシンにインストールできる場合、**Update available**と表示されます。更新すると、そのマシンのエージェントとシェルは終了します。更新後、エージェントは再び起動します。

1. マシンの名前の下にある**Update**をクリックします。
2. **Refresh remote LeapMux binary before restarting**を選択したままにします。
3. バージョンを比較し、**Update & Restart**をクリックします。実行中の作業がある場合、ボタンには**Stop Work, Update and Restart**と表示されます。

ボタンに**Downgrade & Restart**と表示される場合は、マシンにある現在のバージョンより古いバージョンがインストールされます。一部の開発ビルドでは、LeapMuxはどちらのバージョンが古いかを判断できません。その場合は、ダイアログに警告が表示されます。

## `ssh`を実行するマシンを選ぶ {#choose-the-machine-that-runs-ssh}

Webブラウザーは`ssh`を実行できず、Hubが実行することもありません。代わりにWorkerが実行します。LeapMuxでは、このWorkerをSSHゲートウェイと呼びます。ゲートウェイにはSSH鍵が必要です。また、リモートマシンを使っている間、ゲートウェイはオンラインである必要があります。

| LeapMuxの使い方 | `ssh`を実行する場所 |
| --- | --- |
| SoloモードのLeapMux Desktop、または`leapmux up` | 自分のコンピューターです。必要な操作はありません。 |
| 別のマシンのHubに接続したLeapMux Desktop | 自分のコンピューターです。先に**Connect SSH Host**で**Run Local Worker on This Device**をクリックします。 |
| 別のマシンのHubに接続したWebブラウザー | 自分のSSH鍵がある[別のWorker](/docs/machines/outbound-worker/)です。 |

複数のWorkerが`ssh`を実行できる場合は、**Connect via Worker**で1つを選択してください。選択すると、**Workers**の一覧で、各SSHマシンの下に`via <gateway>`と表示されます。

ほかにWorkerがない場合は、自分のコンピューターで`leapmux`コマンドを使ってください。`Ctrl+C`を押すまで、マシンは接続されたままになります。

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## コマンドラインでの操作 {#from-the-command-line}

次のコマンドでも、同じ操作ができます。LeapMuxの外のターミナルで実行してください。LeapMuxのタブで使えるのは、`leapmux ssh list`と`leapmux ssh get`だけです。

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

マシンで1つのコマンドを実行するには、そのコマンドに`--ssh <host>`を追加します。「[別のマシンでコマンドを実行する](/docs/cli/remote-commands/)」を参照してください。

## 問題が起きた場合 {#if-something-goes-wrong}

### SSH host key changed（SSHホスト鍵が変更された場合） {#ssh-host-key-changed}

マシンが、以前とは異なる鍵を提示しています。誰かがサーバーを再構築したか、別のサーバーが代わりに応答しています。LeapMuxは接続を拒否します。この確認を省略するボタンはありません。

1. **Presented**の下にあるフィンガープリントを、サーバーの管理者またはクラウドのコンソールから入手したものと比較します。
2. 一致する場合は、ダイアログに表示された`ssh-keygen -R`コマンドを、`ssh`を実行するコンピューターで実行します。
3. もう一度接続し、新しい鍵を確認します。

### 鍵を信頼するボタンが無効になっている場合 {#the-button-to-trust-the-key-is-disabled}

ボタンには、**Trust & Test**または**Trust & Connect**と表示されます。踏み台ホストの鍵が不明な場合、このボタンは無効になります。LeapMuxが追加できるのは、最後に接続するマシンの鍵だけであるためです。`ssh`を実行するコンピューターのターミナルで`ssh <jump-host>`を一度実行し、そこで鍵を受け入れてください。

### マシンがプログラムを実行できない場合 {#the-machine-cannot-run-the-program}

一部のマシンは、マウントオプション`noexec`によって、ホームディレクトリにあるプログラムの実行を禁止しています。[詳細オプション](/docs/machines/ssh-options/#advanced-options)の**Remote dir**で、別のフォルダーを指定してください。または、自分でマシンに`leapmux`をインストールし、最初に接続する前に、[プログラムの入手元](/docs/machines/ssh-options/#binary-source)として**Existing**を選択する方法もあります。

### Reset SSH Worker registration?（SSH Workerの登録をリセットする） {#reset-ssh-worker-registration}

LeapMuxはマシンに接続できましたが、Hubがそのマシンを認識しなくなっています。これは、古いバックアップからHubを復元した後などに起こります。

リセットすると、マシンのエージェントとシェルは終了し、古い登録は削除され、マシンがもう一度登録されます。先に、ダイアログに正しいマシンが表示されていることと、正しいHubを使っていることを確認してください。その後、**Reset Registration**をクリックし、確定します。確信が持てない場合は、**Cancel**をクリックしてください。

そのほかのエラーについては、「[マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/)」を参照してください。

## 関連ページ {#related}

- [SSHのオプションとホスト鍵](/docs/machines/ssh-options/): 別のポート、鍵、フォルダーと、マシンがLeapMuxに接続する方法を設定します。
- [自分のマシン（Worker）](/docs/machines/workers/): マシンの点とメニューの意味を確認します。
- [別のマシンのサービスに接続する](/docs/machines/tunnels/): このマシンのデータベースまたは開発サーバーを開きます。
- [SSHのコマンド](/docs/reference/commands/workers-and-events/#leapmux-ssh): `leapmux ssh`のすべてのフラグを調べます。
