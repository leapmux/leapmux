---
title: "アップグレード、バックアップ、削除"
description: "LeapMux HubとWorkerのバックアップと復元、正しい順序での新しいバージョンのインストール、古いバージョンへの戻し方、インスタンスの完全な削除について説明します。"
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

このページでは、Hubのデータを保存する方法、新しいバージョンをインストールする方法、サーバーからLeapMuxを削除する方法を説明します。自分のコンピューターで使うLeapMuxについては、インストールページの「[更新する](/docs/getting-started/installation/#update)」と「[削除する](/docs/getting-started/installation/#remove)」を参照してください。

例では、Hubを[サービス](/docs/self-hosting/services/)として実行し、デフォルトのディレクトリとSQLiteを使っています。`root`ではなく、Hubを実行しているアカウントでログインしてください。Dockerの場合は、[コンテナーのセクション](#containers)を参照してください。

「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」の手順を行った後のように、このアカウントが`sudo`を使えない場合は、このページの`sudo`コマンドをすべて別のアカウントで実行してください。また、`leapmux daemon hub start`と`leapmux daemon hub restart`の代わりに、その別のアカウントで`sudo reboot`を実行してください。これにより、Hubが[サーバーとともに起動](/docs/self-hosting/services/#everyday-commands)します。

## Hubをバックアップする {#back-up-a-hub}

Hubのバックアップは2つの部分で構成され、一方だけでは役に立ちません。

- **データベース:** アカウント、ワークスペース、設定が保存されています。
- **`encryption.key`:** データベースを復号する鍵です。この鍵がないと、Hubは起動しません。

バックアップは、Hubの稼働中に作成できます。SQLiteのコマンドラインプログラムを使うと、使用中のデータベースの完全なコピーを作成できます。このプログラムは、先に`sudo apt install sqlite3`などでインストールしてください。

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

ディレクトリを暗号化し、別のマシンに保管してください。両方のファイルを持っている人は、Hubが暗号化したすべての内容を読み取れます。

{{< callout type="warning" >}}
Hubの稼働中に、`cp`で`hub.db`をコピーしないでください。[SQLiteの変更がほかのファイルに残っていることがあり](https://www.sqlite.org/howtocorrupt.html)、コピーが破損するおそれがあります。上記のコマンドを使うか、先にHubを停止してください。
{{< /callout >}}

- **PostgreSQLまたはMySQLの場合:** `pg_dump`や`mysqldump`など、データベースのツールを使い、同時に`encryption.key`もコピーしてください。
- **別のデータディレクトリまたは`encryption_key_path`を使う場合:** 設定ファイルに書いたパスを使ってください。`leapmux recover db path --config <file>`を実行すると、SQLiteデータベースのパスが出力されます。
- **設定ファイルがある場合:** `~/.config/leapmux/hub/hub.yaml`もコピーしてください。
- **`leapmux up`と`dev`モードの場合:** ファイルは、それぞれ`~/.local/share/leapmux/solo/hub/`と`~/.local/share/leapmux/dev/hub/`にあります。

## Workerをバックアップする {#back-up-a-worker}

Hubには、エージェントとの会話は保存されていません。会話は、各Workerの`~/.local/share/leapmux/worker/`にあります。

| ファイル | バックアップがない場合 |
| --- | --- |
| `credentials.json` | [マシンを登録し直す](/docs/machines/outbound-worker/)必要があり、新しいWorkerになります。 |
| `worker.db` | 会話、ターミナルの出力、保存したSSHホストが失われます。アカウントにほかのマシンがない場合は、ワークスペースのタイトルと共有メモリも失われます。 |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

両方のファイルを保護してください。`credentials.json`を持つ人は、このWorkerになりすませます。`worker.db`は暗号化されていません。リポジトリと、エージェントのサインイン情報は、このバックアップに含まれません。

macOSでは、Workerのバックアップから`LeapMux Computer Use.app`を除外できます。Workerはコンパニオンアプリを起動するときに、LeapMux Desktopからコピーします。データディレクトリを削除するとコピーも削除されますが、[macOSの権限](/docs/workspace/computer-setup/#permissions-for-macos)はそのまま残ります。

一部のWorkerは、これらのファイルを別のディレクトリに保存します。

- **`leapmux up`と`dev`モードの場合:** `~/.local/share/leapmux/solo/worker/`と`~/.local/share/leapmux/dev/worker/`
- **LeapMuxがSSHで接続するマシンの場合:** そのマシンの`~/.local/share/leapmux/ssh-worker/hubs/<id>/`

## Hubを復元する {#restore-a-hub}

同じサーバーにも、新しいサーバーにも復元できます。新しいサーバーでは、先に[LeapMuxをインストールし、設定ファイルを作成](/docs/guides/host-a-hub/)してください。管理者は作成せず、Hubも起動しないでください。

1. 同じサーバーに復元する場合は、Hubを停止し、古いファイルを別の場所に移動します。この操作で、古いデータベースに属する`hub.db-wal`と`hub.db-shm`も移動します。

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. 同じバックアップの2つのファイルを、データディレクトリにコピーします。

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Hubを起動します。

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. サインインします。Hubのアドレスが以前と同じ場合、Workerは数分以内に自動的に再接続します。

Hubのバックアップには、ワークスペースのタイトルと[共有メモリ](/docs/workspace/shared-memory/)は含まれません。これらはWorkerにあります。復元の後、WorkerはHubを介して互いに同期し、最新の状態になるため、特別な操作は必要ありません。それより前に2台のマシンが同じエントリーを変更していた場合は、後の変更が有効になります。バックアップの後に作成したワークスペースは失われます。そのエントリーは共有メモリに残り、移動または削除できます。

コピーするのはこれらのファイルだけにし、別のアカウントのデータディレクトリ全体はコピーしないでください。`lifecycle/`ディレクトリは作成したアカウントのもので、別のアカウントでは使えません。

- **PostgreSQLまたはMySQLの場合:** データベースのツールでダンプを読み込み、`encryption.key`を復元してください。
- **バックアップの後に登録したWorkerがある場合:** 復元したHubはそのWorkerを認識せず、`HTTP 401`で拒否します。[古い登録を削除し、もう一度登録](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)してください。
- **`another Hub is already running`と表示された場合:** バックアップの作成から30秒経過していません。しばらく待ってから、Hubをもう一度起動してください。

Workerを復元するには、Workerを停止し、古い`worker.db*`ファイルを別の場所に移動し、`credentials.json`と`worker.db`をデータディレクトリにコピーして、Workerを起動します。同じ`credentials.json`を、2台のマシンで絶対に使わないでください。タイトルと共有メモリは、同じアカウントの別のマシンから届く変更によって最新の状態になるため、ほかのマシンを1台オンラインにしておいてください。ほかのマシンがない場合は、バックアップの時点の状態になります。

## アップグレードする {#upgrade}

{{< callout type="warning" >}}
先にHubとWorkerをバックアップし、古いプログラムを保管してください。LeapMuxがプレリリースの間は、新しいバージョンでデータベースの構造が変わり、既存のデータが変換されない場合があります。その場合、元に戻す方法は、古いプログラムとバックアップを使うことだけです。
{{< /callout >}}

LeapMuxは、異なるバージョンの組み合わせでの動作を保証していません。先にHubをアップグレードし、続けて、間を空けずにすべてのWorkerをアップグレードしてください。Hubを再起動しても、エージェントは停止しません。Workerを再起動すると、そのマシンのエージェントとシェルが停止します。エージェントは後で再び起動しますが、再起動によって中断したターンは再開されません。

次の手順をHubのサーバーで行い、その後、`hub`を`worker`に置き換えて各Workerで行います。

1. 上記の方法でバックアップを作成します。
2. 古いプログラムのコピーを保管します。

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. 前回と同じ方法で、新しいバージョンをインストールします。インストールスクリプトと`/usr/local/bin`ディレクトリを使う場合は、次のコマンドを実行します。

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. サービスを再起動します。LeapMuxは、起動時にデータベースを更新します。

   ```bash
   leapmux daemon hub restart
   ```

   アカウントが`sudo`を使えない場合は、代わりに別のアカウントで`sudo reboot`を実行します。

5. Hubの場合は、バージョンを確認します。`cli`はこのマシンのプログラム、`hub`は稼働中のHubを示します。

   ```bash
   leapmux version --hub https://hub.example.com
   ```

その後、開いているブラウザーのウィンドウを再読み込みしてください。**Workers**セクションでは、Hubとバージョンが異なるマシンにマークが表示されます。

### プログラムのパスが変わった場合 {#when-the-program-has-a-new-path}

サービスは、プログラムの絶対パスを記憶しています。インストールスクリプトとHomebrewでは、このパスは変わらないため、再起動だけで十分です。新しいバージョンを別のディレクトリに展開すると、パスが変わります。

`start`、`restart`、`leapmux up`は、保存されたプログラムを、コマンドの実行に使ったプログラムと比較します。

- **保存されたプログラムがすでに存在しない場合:** LeapMuxはそのことを知らせ、変更後のサービスを表示し、確認を求めます。`y`と入力してください。以後、サービスは、このコマンドに使ったプログラムを実行します。ログイン時やシステム起動時の自動起動では、この変更を行えないため、アップグレードの直後に`restart`を実行してください。
- **保存されたプログラムがまだ存在する場合:** サービスは、そのプログラムを使い続けます。これにより、サービスがテスト版に切り替わることはありません。LeapMuxは、両方のパスと、切り替えるためのコマンドを出力します。

切り替えるには、サービスを停止し、新しいプログラムで`enable`と`start`を実行します。たとえば、新しいバージョンが`/opt/leapmux-new`にある場合は、次のように実行します。

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### ほかのマシン {#other-machines}

- **SSHで接続するマシン:** **Workers**セクションで、マシンのメニューを開きます。「[自分のマシン（Worker）](/docs/machines/workers/)」を参照してください。
- **LeapMux Desktop:** 新しいバージョンのアプリをインストールします。「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。

## 古いバージョンに戻す {#go-back-to-the-old-version}

新しいバージョンが動作しない場合は、古いプログラムに戻し、バックアップを復元します。

1. `leapmux daemon hub stop`でサービスを停止します。
2. 古いプログラムを元に戻します。

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Hubのアカウントとは別のアカウントを使う場合は、`/home/leapmux/leapmux-old`のように、コピーの絶対パスを指定します。

3. [バックアップを復元](#restore-a-hub)します。新しいバージョンがすでに変更したデータベースでは、古いプログラムが失敗する場合があるためです。バックアップの後に行った変更は、すべて失われます。

古いバージョンを後からもう一度ダウンロードできるとは限りません。入手できるのは、最新の3つのプレリリース版だけです。

## コンテナー {#containers}

新しいバージョンには、新しいコンテナーが必要です。アプリからの再起動も含めて、再起動では古いイメージが使われ続けます。以下の例では、コンテナーやボリュームの名前に、「[コンテナーで実行する](/docs/self-hosting/containers/)」と同じものを使います。

Hubをバックアップします。Dockerでは、停止中のコンテナーからファイルをコピーできます。Workerの場合は、パスと名前の`hub`を`worker`に置き換えてください。

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

同じボリュームを使ってアップグレードします。

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

最初のコマンドは、後で元に戻せるように、古いイメージを`leapmux-old`という名前で残します。

その後、同じオプションを指定して、Hubの`docker run`コマンドをもう一度実行してください。Composeの場合は、代わりに`docker compose pull`と`docker compose up -d`を実行してください。[独自のイメージ](/docs/self-hosting/containers/#add-a-coding-agent)の場合は、`docker pull`の代わりに`docker build --pull -t my-leapmux .`を実行してください。

復元するには、2つのファイルを新しいボリューム（ここでは`leapmux-restored`）にコピーします。その後、このボリュームを使ってHubを起動します。

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## サーバーからLeapMuxを削除する {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
手順4を行うと、このインスタンスのアカウント、ワークスペース、鍵、会話が削除されます。バックアップがなければ、元に戻せません。
{{< /callout >}}

1. `Full log:`の後のパスを控えます。このパスは手順4で必要です。

   ```bash
   leapmux daemon hub status
   ```

2. LeapMuxを停止します。

   ```bash
   leapmux daemon hub stop
   ```

   Workerの場合は、各コマンドの`hub`を`worker`に置き換えます。停止した後、`leapmux daemon worker deregister`を実行して、Hubからも削除します。

3. サービスを削除します。

   ```bash
   leapmux daemon hub disable
   ```

   コンピューターとともに起動するサービスの場合、この手順には`sudo`が必要です。アカウントにこの権限がない場合は、先に別のアカウントで`sudo usermod -aG sudo leapmux`を実行します。ログイン中は古い権限のままなので、その後、Hubのアカウントでログインし直します。

4. データディレクトリと状態ディレクトリを削除します。デフォルトでは、`~/.local/share/leapmux/<mode>`と`~/.local/state/leapmux/<mode>`です。別のデータディレクトリを選んだ場合、状態ディレクトリは、手順1のパスで`logs/`の上にあるディレクトリです。
5. ほかのインスタンスが使っていない場合は、`~/.config/leapmux`の設定ファイル、`~/.cache/leapmux`のダウンロードファイル、プログラムを削除します。プログラムを削除するコマンドは、`sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`です。

コンテナーの場合は、`docker rm -f leapmux-hub`を実行します。続けて`docker volume rm leapmux-hub`を実行すると、データが削除されます。

## 関連ページ {#related}

- [暗号化とデータ](/docs/security/encryption-and-data/): 各ファイルの内容と、鍵の変更方法を説明しています。
- [サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/): アップグレード後にLeapMuxが起動しない場合の対処方法です。
- [アクセスを回復する](/docs/self-hosting/recover/): 誰もサインインできない場合の対処方法です。
