---
title: "自分のサーバーでHubを運用する"
description: "初期状態のLinuxサーバーに、HTTPSに対応したLeapMuxのHubを構築します。管理者アカウントを安全に作成し、コーディングエージェントを実行する2台のマシンを接続します。"
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

このガイドでは、初期状態のLinuxサーバーに、HTTPSに対応したHubを構築し、2台のマシンを接続します。Hubは、サインインを処理し、メッセージを受け渡すサーバーです。Workerは、1台のマシンでエージェントを実行するプログラムです。

Hubが必要なのは、複数の人がLeapMuxを使う場合、またはどのデバイスからでも自分のマシンに接続したい場合です。1台のコンピューターで使う場合や、SSHで接続できるマシンを使う場合は、[Hubは必要ありません](/docs/getting-started/choose-a-setup/)。

## 始める前に {#before-you-begin}

- **サーバー:** Debian 12、Ubuntu 24.04、またはそれ以降のバージョンが必要です。これより古いバージョンには、このガイドで使うWebサーバーのパッケージがありません。サーバーには、パブリックIPアドレスと、`sudo`を使えるアカウントが必要です。
- **Hubの名前:** `hub.example.com`のような名前です。DNSエントリがサーバーを指している必要があります。すべての手順で、自分のHubの名前に置き換えてください。
- **ポート80と443の開放:** ファイアウォールで、この2つのポートを開いておきます。ポート4327は閉じたままにします。
- **エージェント用の1台または2台のマシン:** LinuxまたはmacOSが必要です。コーディングエージェントがインストールされ、サインインが済んでいる必要があります。

## サーバーをセットアップする {#set-up-the-server}

{{% steps %}}

### Hub用のアカウントを作成する {#create-an-account-for-the-hub}

Hubは、`root`ではなく、専用のアカウントで動作します。

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

最初のコマンドを実行すると、新しいパスワードを求められます。後で`sudo`を使うときに必要になるため、このパスワードを覚えておいてください。そのほかの質問では`Enter`を押します。最後のコマンドで、`leapmux`アカウントに切り替わります。後の手順で終了するように指示されるまで、このシェルを使い続けます。

### LeapMuxとCaddyをインストールする {#install-leapmux-and-caddy}

CaddyはWebサーバーです。後の手順でHTTPSを追加するために使います。

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR`は、プログラムを`/usr/local/bin`に配置します。ここに置くと、すべてのアカウントがすぐにプログラムを使えます。指定しない場合、スクリプトは`~/.local/bin`を使います。新しいアカウントでは、次にログインするまで、そこにあるプログラムをコマンド名だけで実行できません。

スクリプトは`leapmux up`を実行するように案内しますが、実行しないでください。このコマンドは、1台のコンピューターだけで使うLeapMuxを起動し、Hubが使うポートを占有します。

### Hubをまだ公開しない {#keep-the-hub-private-for-now}

次のファイルを作成すると、サーバー上のプログラムだけがHubに接続できます。このファイルがない場合、Hubはすべてのネットワークで待ち受けます。

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### 管理者を作成する {#create-the-administrator}

{{< callout type="warning" >}}
新しいHubを最初に開いた人が、その管理者になります。Hubを公開する前に、自分のアカウントを作成してください。
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

`alice`は自分の名前に置き換え、8文字以上のパスワードを入力します。`Created administrator "alice"`というメッセージと、データベースのパスが表示されます。設定ファイルで変更したのは待ち受けアドレスだけであり、このコマンドはそのアドレスを使わないため、`--config`は必要ありません。

### Hubを起動する {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMuxが、これからインストールするサービスを表示します。`y`を入力します。その後`sudo`がパスワードを求めた場合は、`leapmux`アカウントのパスワードを入力します。`Hub started.`と表示されます。以降は、サーバーが起動するとHubも起動します。

### HTTPSを追加する {#add-https}

ファイルの最初の行には、自分のHubの名前を書きます。

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddyは、証明書を自動的に取得します。しばらく待ってから、`https://hub.example.com`を開きます。サインインページが表示されます。

### Hubのアカウントから`sudo`の権限を削除する {#remove-the-sudo-right-of-the-hub-account}

この時点で、インターネットからHubに接続できます。Hubのアカウントには、`sudo`はもう必要ありません。`exit`で`leapmux`のシェルを終了します。次に、最初に使ったアカウントで、次のコマンドを実行します。

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

再起動すると、以前の権限をまだ持っているプログラムがすべて終了します。1分ほど待ってから、`https://hub.example.com`をもう一度開きます。ページが表示されれば、Hubが自動的に起動したことを確認できます。

Hubのアカウントでは、サービスを再起動できなくなります。別のページに`leapmux daemon hub restart`を実行するように書かれている場合は、代わりに、最初のアカウントで`sudo reboot`を実行してください。

### Hubにアドレスを設定する {#tell-the-hub-its-address}

管理者としてサインインします。左上の**Menu**ボタンをクリックし、**Preferences…**\ を選択します。次に、**Administration**の下にある3つの設定を、次の順序で変更します。

1. **General**で、**Public base URL**を`https://hub.example.com`に設定します。
2. **General**で、**Secure cookies**をオンにします。LeapMuxからサインアウトされます。もう一度サインインし、**Preferences…**\ をもう一度開きます。
3. **Network Access**にある**Trusted reverse proxies**で、**Add → IP Address or Range**をクリックし、`127.0.0.1`を入力します。同じ方法で`::1`を追加し、**Apply**をクリックします。

これらのページが表示されない場合は、**Unlock Administration…**\ をクリックし、パスワードを入力してください。

{{% /steps %}}

## マシンを接続する {#connect-your-machines}

次の手順を、各マシンで行ってください。

{{% steps %}}

### アカウントを確認する {#check-the-account}

コードがあり、エージェントにサインイン済みのアカウントでログインします。エージェントは、このアカウントでできることをすべて実行できるため、絶対に`root`を使わないでください。インストールと起動には`sudo`が必要ですが、`sudo`は必ずパスワードを求める設定でなければなりません。次のコマンドで確認します。

```bash
sudo -k
sudo -n true
```

最初のコマンドは、以前に入力したパスワードによる`sudo`の認証を無効にします。2つ目のコマンドは、パスワードなしで`sudo`を使おうとします。エラーメッセージが表示されれば正常です。

メッセージが何も表示されない場合、`sudo`はパスワードを必要としないため、マシンのすべてのエージェントが`root`になれます。`ubuntu`のような、クラウドサーバーの最初のアカウントでは、よくある設定です。このアカウントは使わないでください。DebianとUbuntuでは、`sudo adduser <name>`と`sudo usermod -aG sudo <name>`で別のアカウントを作成し、`sudo -iu <name>`で切り替えます。そのアカウントにエージェントがインストールされていない場合は、インストールします。そのうえで、エージェントにサインインし、リポジトリをクローンします。

### マシンにLeapMuxをインストールする {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

これは、サーバーで実行したコマンドと同じです。アカウントがすでに`~/.local/bin`を使っている場合は、短い形式の`curl -fsSL https://leapmux.dev/install.sh | sh`も使えます。

ここでも、`leapmux up`は実行しないでください。

### マシンを登録する {#register-the-machine}

LeapMuxで、左サイドバーの**Workers**セクションにある\ **+**\ をクリックします。**Worker name**に`build-1`のような名前を入力します。ダイアログに表示される最初のコマンドをコピーし、マシンで実行します。コマンドは次のような形式です。

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

`Worker registered.`と表示されます。エラーが表示された場合は、「[登録に失敗する場合](/docs/machines/outbound-worker/#when-registration-fails)」を参照してください。

### Workerを起動する {#start-the-worker}

ダイアログに表示される2つ目のコマンドを、マシンで実行します。

```bash
leapmux daemon worker start
```

LeapMuxを起動するタイミングを尋ねられます。誰もログインしていない間もWorkerが動作するように、`2`を入力します。次に`y`を入力し、`sudo`からパスワードを求められた場合は入力します。ダイアログに、マシンがオンラインになったことが表示されます。登録キーは1回しか使えないため、ダイアログを閉じ、次のマシンを登録するときにもう一度開きます。

{{% /steps %}}

## 結果を確認する {#check-the-result}

手元のコンピューターに[`leapmux`コマンドをインストール](/docs/getting-started/installation/)し、次のコマンドを実行してください。

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

最初のコマンドは、サインインを確認するためにブラウザーを開きます。2つ目のコマンドは、暗号化されたメッセージを、Hubを経由してマシンとの間で往復させ、`latency_ms`を表示します。これで、そのマシンで[エージェントを起動](/docs/agents/start-an-agent/)できます。

## 問題が起きた場合 {#if-something-goes-wrong}

- **ブラウザーにページが表示されない、または証明書エラーが表示される:** DNSエントリがサーバーを指していることと、ポート80と443が開いていることを確認してください。Caddyが証明書を取得できなかった理由は、`sudo journalctl -u caddy -n 50`で確認できます。
- **ページに「Create the first administrator account」と表示される:** Hubに管理者がいません。ほかの人が作成する前に、すぐにアカウントを作成してください。
- **Hubが起動しない:** サーバーで、`sudo -iu leapmux`を実行してHubのアカウントに切り替えてください。`leapmux daemon hub status`を実行し、表示されたメッセージを「[サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/)」で探してください。
- **Workerが起動しない、またはマシンがオフラインのままになる:** マシンで`leapmux daemon worker status`を実行し、「[マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/)」を参照してください。

## 次のステップ {#next-steps}

- [本番環境のチェックリスト](/docs/self-hosting/production-checklist/): ほかの人がHubを使い始める前に、追加すべきものを確認します。
- [アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/): 最初のバックアップを作成します。
- [稼働中のHubを管理する](/docs/self-hosting/admin-cli/): チームのアカウントを作成します。
