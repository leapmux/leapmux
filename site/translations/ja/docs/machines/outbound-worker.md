---
title: "SSHで接続できないマシンを追加する"
description: "ファイアウォールの内側にあるマシン、Windowsマシン、常時稼働のサーバーでエージェントを実行します。マシンをHubに登録し、そのマシンでLeapMuxを起動する方法を説明します。"
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

オフィスのワークステーションやWindowsコンピューターなど、`ssh`で接続できないマシンを追加します。マシンにLeapMuxをインストールすると、マシン側からHubに接続します。マシンでポートを開く必要はありません。

自分のコンピューターの電源が切れていても接続できる必要があるサーバーにも、この方法を使ってください。`ssh`で接続できるマシンの場合は、[SSHで追加する](/docs/machines/ssh-hosts/)ほうが手間がかかりません。

```mermaid
flowchart LR
  You["自分のコンピューターまたはスマートフォン"]
  Hub["自分のHub"]
  Machine["新しいマシン"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

両方がHubに接続し、Hubは暗号化された通信を両者の間で受け渡します。マシンは、それを追加したLeapMuxアカウントに属します。ほかのユーザーは、管理者であってもそのマシンを使えません。そのため、各自が自分のマシンを追加します。

## 始める前に {#before-you-start}

- **マシンから接続できるHub:** 次のどちらかです。
  - **サーバー上のHub:** 自分のアカウントがあるHubです。自分のコンピューターの電源が切れている間も、新しいマシンを使えます。セットアップの方法については、「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」を参照してください。
  - **自分のコンピューターで動作するSoloモードのLeapMux:** 先に、新しいマシンから接続できる[ネットワークアドレスを追加](/docs/machines/phone-and-other-devices/)してください。新しいマシンを使えるのは、自分のコンピューターでLeapMuxが動作している間だけです。
- **新しいマシンの`leapmux`コマンド:** 「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。インストールスクリプトは`leapmux up`を実行するように案内しますが、このマシンでは実行しないでください。実行すると、2つ目のLeapMuxが起動します。
- **新しいマシンの、`claude`や`codex`などのコーディングエージェント:** そのマシンでエージェントにサインインしておく必要があります。
- **`root`ではなく、パスワードなしでは`sudo`を使えないOSアカウント:** エージェントは、このアカウントでできることをすべて実行できます。アカウントを確認する方法については、「[エージェントがアクセスできる範囲](/docs/security/trust-model/#what-an-agent-can-reach)」を参照してください。

新しいマシンで、Hubが応答することを確認してください。アドレスには、自分のHubのアドレスを指定します。Windowsでは、`curl`の代わりに`curl.exe`を使います。

```bash
curl -sI https://hub.example.com/
```

## マシンを追加する {#add-the-machine}

{{% steps %}}

### コマンドを取得する {#get-the-commands}

LeapMuxで、左サイドバーの**Workers**セクションにある\ **+**\ をクリックします。**Register Worker**が開きます。`gpu-box`のような名前を**Worker name**に入力します。Windowsの場合は、**PowerShell**を選択します。

{{< screenshot src="register-worker-dialog" alt="Workerの名前を入力する欄、POSIXとPowerShellの選択肢、マシンを登録するコマンド、そのコマンドが出力するコードを入力する欄、Workerを起動するコマンドがあるRegister Workerダイアログ" caption="新しいマシンを追加するための3つの手順が、ダイアログに表示されます。" >}}

最初のコマンドにシークレットは含まれていないため、どのような方法でマシンに送ってもかまいません。

### マシンでコマンドを実行する {#run-the-command-on-the-machine}

最初のコマンドをコピーし、新しいマシンで実行します。PowerShell用のコマンドは、次の例より長くなります。ほかのシェルでは、次のようなコマンドです。

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

Soloモードの場合は、`--hub`の後ろのアドレスを確認します。`127.0.0.1`または`localhost`が含まれている場合は、`http://192.168.1.20:4327`のような、自分のコンピューターのネットワークアドレスに置き換えます。

コマンドは、アドレスと6文字のコードを出力し、待機します。Hubに接続できない場合、コマンドは最大5分間、接続を再試行します。

### コードを承認する {#approve-the-code}

ダイアログにコードを入力するか、サインイン済みのブラウザーでアドレスを開きます。LeapMuxに、マシンのIPアドレスとリクエストの時刻が表示されます。自分のマシンと一致するかどうかを確認し、**Approve**をクリックします。LeapMuxが、先に[本人確認](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)を求めることがあります。

{{< callout type="warning" >}}
承認するのは、自分で実行したコマンドだけにしてください。ほかの人から送られてきたコードは、絶対に承認しないでください。承認すると、そのマシンはユーザーのWorkerになり、ユーザーのワークスペースとほかのマシンにアクセスできるようになります。
{{< /callout >}}

承認すると、コマンドは`Approved by`に続けて自分のユーザー名を出力し、その後に`Worker registered.`と出力します。別のユーザー名が出力された場合、そのWorkerの所有者は、すでにそのユーザーになっています。そのマシンで`leapmux daemon worker deregister`を実行してください。Workerは起動しないでください。

コードは{{< duration registration-code-ttl >}}間有効です。Hubがメールを送信でき、ユーザーのメールアドレスが確認済みの場合は、新しいWorkerが登録されるたびに、メールでも通知されます。

### マシンでLeapMuxを起動する {#start-leapmux-on-the-machine}

マシンで2つ目のコマンドを実行します。

```bash
leapmux daemon worker start
```

コマンドを実行すると、2つの質問が表示されます。

1. **LeapMuxを起動するタイミング:** `Enter`キーを押して、デフォルトの選択肢をそのまま選びます。個人用のコンピューターでは、ログイン時にLeapMuxが起動するようになります。デスクトップのないLinuxサーバーでは、マシンの起動時にLeapMuxが起動し、誰もログインしていない間も動き続けます。それ以外のマシンでこの動作にする場合は、`2`を入力します。
2. **サービスをインストールするかどうか:** `y`を入力します。`Enter`キーを押すだけでは、何も変更されません。

Windowsでは、続けて自分のアカウントのパスワードの入力を求められます。macOSとLinuxでは、マシンの起動時にLeapMuxが起動するように選択した場合、`sudo`がパスワードの入力を求めることがあります。

{{< callout type="warning" >}}
コマンドの前に`sudo`を付けないでください。付けると、LeapMuxとそのすべてのエージェントが`root`として動作します。
{{< /callout >}}

### オンラインになったことを確認する {#check-that-it-is-online}

LeapMuxのダイアログに「gpu-box is online」と表示されます。**Close**をクリックします。**Workers**で、マシンに緑色の点が付いています。

### 新しいマシンでエージェントを起動する {#open-an-agent-there}

新しいエージェントを起動します。ランチャーで、マシンの名前が表示されているボタンをクリックし、**Worker**メニューで新しいマシンを選択します。次に、そのマシンのフォルダーを選択し、メッセージを入力して、**Send**をクリックします。

{{% /steps %}}

ネットワーク障害または再起動の後、マシンは自動的に再び接続します。

新しいマシンは、[ワークスペースのタイトルと共有メモリ](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)を、自分の別のマシンから受け取ります。**Preferences → Memory**で、新しいマシンに**Up to date**と表示されるまで、ほかのマシンを1台以上オンラインにしておいてください。

## コマンドラインでの操作 {#from-the-command-line}

ダイアログを使わずに登録することもできます。上の手順の2つのコマンドを新しいマシンで実行し、最初のコマンドが出力するアドレスを開いてください。

その後、自分のコンピューターから接続を確認し、エージェントを起動します。フォルダーは、新しいマシンにあるリポジトリに置き換えてください。ワークスペースが複数ある場合は、`--workspace <title>`を追加してください。Soloモードでは、最初のコマンドを省略します。

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

マシンごとの承認なしで多数のマシンを準備する場合は、「[スクリプトから登録する](/docs/self-hosting/managing-workers/#register-from-a-script)」を参照してください。

## 問題が起きた場合 {#if-something-goes-wrong}

### 登録に失敗する場合 {#when-registration-fails}

`Ctrl+C`を押した場合やネットワーク障害が起きた場合など、最初のコマンドが結果を出力する前に停止したときは、もう一度実行してください。Hubがすでにマシンを登録していた場合、LeapMuxはその登録を完了します。それ以外の場合は、新しいコードを表示します。

| 表示されるメッセージ | 原因 | 対処 |
| --- | --- | --- |
| 「no machine waits with this code」（ダイアログに表示） | コードの入力が間違っているか、有効期限が切れています。 | コードを確認するか、コマンドをもう一度実行します。 |
| 「A machine at an unknown address asked」（ダイアログに表示） | Hubがリバースプロキシの背後にあり、マシンのアドレスを読み取れません。 | リクエストの時刻が、自分でコマンドを実行した時刻と一致することを確認し、自分で実行したコマンドだけを承認します。管理者は、[プロキシのヘッダー](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)を修正できます。 |
| 「This LeapMux Hub has no owner yet」 | Hubにまだ管理者がいないか、Soloモードでまだパスワードが設定されていません。管理者が作成されるか、パスワードが設定されるまで、Hubは、メッセージに記載されたアドレスでだけ応答します。 | メッセージに記載された操作のいずれかを行い、コマンドをもう一度実行します。 |
| 「nobody approved the registration before its code expired」 | コードの有効期間は{{< duration registration-code-ttl >}}間です。 | コマンドをもう一度実行し、新しいコードを承認します。 |
| 「registration key invalid or already consumed」 | 登録キーは、スクリプトだけで使うキーです。1回だけ使用でき、有効期間は{{< duration registration-key-ttl >}}間です。 | 新しいキーを作成し、そのキーを指定してコマンドを実行します。 |
| 「a pending registration for Hub … exists」 | 以前に別のHubで行った登録が完了していません。 | その登録を破棄するには、メッセージに表示されたファイルを削除し、コマンドをもう一度実行します。その登録を完了するには、その別のHubのアドレスを指定してコマンドを実行します。 |
| 「this worker is already registered」 | マシンはすでに登録されています。 | そのマシンでLeapMuxを起動するか、[もう一度登録します](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。 |
| 「this account already has … workers registered」 | Hubの上限に達しました。 | [古いマシンを削除する](/docs/machines/workers/#remove-a-machine)か、[上限](/docs/self-hosting/configuration/#limits-for-each-user)を引き上げるように管理者に依頼します。 |

### マシンが起動しない、またはオフラインのままの場合 {#when-the-machine-does-not-start-or-stays-offline}

- **Linuxで、起動コマンドでログイン時の自動起動を設定できない:** ログイン時の自動起動には、アクティブなデスクトップセッションが必要です。コマンドをもう一度実行し、`2`を選択してください。
- **起動コマンドで「the Worker is unregistered」と表示される:** 別のアカウントまたは`sudo`でマシンを登録しています。「[Workerが登録されていない](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered)」を参照してください。
- **マシンがオフラインのままになる:** そのマシンで`leapmux daemon worker status`を実行し、[オフラインのマシンの確認手順](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)に従ってください。

## 関連ページ {#related}

- [自分のマシン（Worker）](/docs/machines/workers/): 各マシンの状態と、停止、再起動、削除の方法を確認します。
- [Workerを管理する](/docs/self-hosting/managing-workers/): マシン上のファイルと、マシンを別のHubに移す方法を確認します。
- [サービスとして実行する](/docs/self-hosting/services/): マシンでの起動、状態、ログについて説明します。
- [別のマシンのサービスに接続する](/docs/machines/tunnels/): このマシンのデータベースまたは開発サーバーを開きます。
