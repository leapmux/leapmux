---
title: "サービスとコンテナーの問題を解決する"
description: "LeapMuxのサービスまたはコンテナーが起動しない、コンピューターの再起動後に復帰しない、接続できない場合の対処方法です。メッセージを探し、手順に従ってください。"
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

このページでは、バックグラウンドサービスまたはコンテナーとして実行しているLeapMuxが、起動しない場合、停止しない場合、接続できない場合の対処方法を説明します。コンピューターのアプリについては、「[LeapMux Desktopの問題を解決する](/docs/troubleshooting/desktop-app/)」を参照してください。

## 最初に理由を確認する {#read-the-reason-first}

サービスが動作しているマシンで、LeapMuxを実行しているアカウントを使って、次のコマンドを実行してください。ほかの[モード](/docs/self-hosting/run-modes/)の場合は、`hub`を`solo`、`worker`、`dev`のいずれかに置き換えてください。

```bash
leapmux daemon hub status
```

失敗した場合は、最初の行が`Hub: Failed`になり、`Reason:`にメッセージが表示されます。このメッセージを、以下の見出しから探してください。LeapMuxの起動時に`--config`または`--data-dir`を付けた場合は、ここでも同じオプションを追加してください。追加しないと、コマンドは別のインスタンスを調べます。

コンテナーの場合は、コンテナーのログを読んでください。

```bash
docker logs <container>
```

## サービスが起動しない {#a-service-does-not-start}

### 「Startup wait expired」 {#startup-wait-expired}

LeapMuxの準備が、1分以内に整いませんでした。大きなデータベースを更新している場合など、起動処理がまだ続いている可能性があります。

1. `ready`または失敗のメッセージが表示されるまで、`leapmux daemon hub status`を繰り返し実行します。
2. マシンの処理がいつも遅い場合は、次回から待ち時間を長くします: `leapmux daemon hub start --timeout 5m`

### 「login startup requires an active desktop session」または「Failed to connect to bus」 {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Linuxマシンでログイン時の自動起動を選択しましたが、そのマシンに、アカウントのグラフィカルなデスクトップセッションがありません。SSHでのログインは、デスクトップセッションとして扱われません。システム起動時の自動起動を選択してください。この方法では、誰もログインしていない間もLeapMuxが動作します。

```bash
leapmux daemon hub start --startup=boot
```

アカウントにデスクトップセッションがある場合に「Failed to connect to bus」と表示されるのは、`sudo`または`su`で開いたシェルを使っているときです。`ssh`などで、そのアカウントに直接ログインし、コマンドをもう一度実行してください。

### 「noninteractive setup requires」または「interactive prompts are disabled」 {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

最初の起動では、2つの質問が表示されます。スクリプト、CIジョブ、コーディングエージェントは、これらの質問に回答できません。コマンドの中で回答を指定してください。

```bash
leapmux daemon worker start --startup=boot --yes
```

macOSとLinuxでは、システム起動時の自動起動に`sudo`も必要です。スクリプトがこれを使えるのは、`sudo`がパスワードを求めない場合だけです。Workerのアカウントには、パスワードなしの`sudo`を許可しないでください。許可すると、すべてのエージェントが`root`になれるためです。`ssh -t`を使ってコマンドを実行し、パスワードを入力してください。

### 「address already in use」 {#address-already-in-use}

別のプログラムが、ポート4327を使用しています。多くの場合、すでに動作しているLeapMuxです。

1. プログラムを特定します。
   - macOSとLinux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. 別のモードのLeapMuxである場合は、必要のない方を、`leapmux down`などで停止します。そのサービスは、次回のログイン時またはコンピューターの起動時に再び起動します。これを防ぐには、`leapmux daemon solo disable`も実行します。
3. 両方のプログラムが必要な場合は、LeapMuxの[設定ファイル](/docs/self-hosting/configuration/)で別のポートを指定します。ポートの前のアドレスは、残してください。アドレスがないと、LeapMuxはすべてのネットワークで待ち受けます。

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. LeapMuxをもう一度起動します。リバースプロキシがHubに転送している場合は、リバースプロキシの転送先ポートも変更します。

Dockerでは、ホストのポートだけを変更してください: `-p 127.0.0.1:4400:4327`

### 「another Hub is already running」 {#another-hub-is-already-running}

データベースを同時に使えるHubは、1つだけです。クラッシュまたは停電の後、データベースは以前のHubを、最大30秒間、動作中と見なします。

1. 30秒待ってから、Hubをもう一度起動します。
2. メッセージがもう一度表示される場合は、2つ目のHubが同じデータベースを使用しています。そのHubを見つけて停止します。

### 「the data directory is in use by another instance」 {#the-data-directory-is-in-use-by-another-instance}

これらのファイルを使うLeapMuxが、すでに動作しています。自分のコンピューターでは、SoloモードのLeapMux Desktopと`leapmux up`が同じファイルを使います。`leapmux up`を実行する前に、アプリを終了してください。逆の場合については、「[LeapMux Desktopの問題を解決する](/docs/troubleshooting/desktop-app/)」を参照してください。

### 「the data directory … belongs to …」 {#the-data-directory--belongs-to-}

各データディレクトリは、1つのモードと1つのOSアカウントに属します。このメッセージの原因は、次のいずれかです。

- **別のアカウントを使用した場合:** たとえば、`sudo`で`root`を使用した場合です。ディレクトリを作成したアカウントで、コマンドを実行してください。
- **別のモードを使用した場合:** たとえば、`solo`のディレクトリで`hub`を実行した場合です。`--data-dir`を使って、モードごとに専用のディレクトリを指定してください。
- **ディレクトリの一部だけを移動した場合:** `solo`と`dev`では、`hub/`と`worker/`を同じ親ディレクトリの中に一緒に置いてください。

[ディレクトリ全体](/docs/self-hosting/services/#move-the-data-directory)であれば、別のパスに移動できます。別のアカウントでデータを使うには、[バックアップを復元](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)してください。

### 「The program of the service … does not exist any more」または「The service runs …, not …」 {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

サービスは、プログラムの絶対パスを記憶しています。このメッセージは、現在使っているプログラムが、記憶されているものとは別であることを示します。通常は、アップグレードの後に表示されます。

- **記憶されているプログラムが存在しなくなった場合:** `y`を入力してください。それ以降、サービスは、このコマンドに使用したプログラムを実行します。
- **記憶されているプログラムがまだ存在する場合:** サービスは、引き続きそのプログラムを使用します。切り替えるには、サービスを停止し、LeapMuxが出力するコマンドを実行してから、サービスをもう一度起動してください。

「[プログラムのパスが変わった場合](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)」を参照してください。

### 「boot startup needs sudo」または「is not in the sudoers file」 {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

システム起動時の自動起動では、サービスのインストールと起動に`sudo`が必要ですが、現在のアカウントでは使えません。`sudo`自体が、「Sorry, user … may not run sudo」と出力することもあります。

- **権限のないアカウント:** 管理者に権限の追加を依頼してください。DebianとUbuntuでは、`sudo usermod -aG sudo alice`を実行すると、アカウント`alice`に権限が追加されます。その後、`alice`としてログインし直してください。
- **意図的にこの権限を外したHubのアカウント:** 「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」の手順に従った場合などです。権限を戻さないでください。代わりに、別のアカウントで[コンピューターを再起動](/docs/self-hosting/services/#everyday-commands)してください。

`sudo leapmux`を実行しないでください。実行すると、サービスが`root`として動作します。

### Windowsがパスワードを拒否する {#windows-refuses-the-password}

Windowsは、サービスに指定したパスワードを保持します。アカウントのパスワードを変更すると、WindowsはLeapMuxを起動できなくなります。新しいパスワードを指定してください。

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable`が、パスワードを求めます。Windowsが、アカウントにログオン権限を付与する許可を求めた場合は、承認してください。

### 「The native definition is missing」または「differs from the saved configuration」 {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

別のプログラムまたは手動での変更によって、オペレーティングシステムに登録されたサービスが削除または変更されました。次のコマンドで、もう一度インストールしてください。

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## コンピューターの再起動後やクラッシュ後に、LeapMuxが動作していない {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. `leapmux daemon hub status`を実行し、次の行を確認します。
   - `Startup: Login`は、ユーザーがログインするまでLeapMuxが起動しないことを示します。変更するには、`leapmux daemon hub restart --startup=boot`を実行します。
   - `Configured: false`は、サービスがインストールされていないことを示します。`leapmux daemon hub start`を実行します。
   - `Hub: Failed`は、起動に失敗したか、LeapMuxがクラッシュしたことを示します。理由は、その下に表示されます。
2. 原因となった問題を修正し、`leapmux daemon hub start`を実行します。

クラッシュした後や起動に失敗した後に、LeapMuxが[自動的に再び起動することはありません](/docs/self-hosting/services/#after-a-crash)。

## LeapMuxが動作しているため、コマンドを実行できない {#a-command-refuses-because-leapmux-runs}

`start`を使えるのは、LeapMuxが停止している場合だけです。動作中のインスタンスを再起動するには、`leapmux daemon hub restart`を使用してください。`disable`と`leapmux daemon worker deregister`も、インスタンスが停止している必要があります。先に`stop`を実行してください。

## 「Shutdown could not be confirmed.」 {#shutdown-could-not-be-confirmed}

LeapMuxが、3分以内に停止しませんでした。終了処理がまだ続いている可能性があります。

1. `leapmux daemon hub status`を実行します。`Stopped`と表示されたら、LeapMuxをもう一度起動します。
2. まだ動作している場合は、`leapmux daemon hub logs`でログの末尾を読み、`stop`をもう一度実行します。

## 別のコンピューターからLeapMuxを開けない {#another-computer-cannot-open-leapmux}

別のコンピューターのブラウザーに「connection refused」（接続の拒否）と表示されるか、応答がないまま待機が続きます。

1. `leapmux daemon <mode> status`に`Running`と表示されることを確認します。
2. アドレスを確認します。`solo`と、`listen: 127.0.0.1:4327`を設定した各Hubは、同じマシンからの接続にだけ応答します。
   - `solo`の場合は、[ネットワークアドレスを追加](/docs/machines/phone-and-other-devices/)します。
   - プロキシの背後にあるHubの場合は、代わりにプロキシのHTTPSアドレスを開きます。
3. マシンのファイアウォールが、このポートを許可していることを確認します。

## コンテナーがすぐに停止する {#a-container-stops-immediately}

### 「LEAPMUX_MODE must be one of: hub, worker, dev, solo」 {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

コンテナーに、実行する内容が指定されていません。`-e LEAPMUX_MODE=hub`、または別のモードを追加してください。完全なコマンドは、「[コンテナーで実行する](/docs/self-hosting/containers/)」に記載されています。

### 「The Worker is unregistered」 {#the-worker-is-unregistered}

ボリュームに、このWorkerの登録情報がありません。Workerを登録していないか、コンテナーが別のボリュームを使用しています。同じボリュームを使って[Workerを登録](/docs/self-hosting/containers/#run-a-worker)し、コンテナーをもう一度起動してください。

### 「UID … cannot write …」 {#uid--cannot-write-}

コンテナーが、メッセージに示されたディレクトリの所有者とは別のアカウントで動作しています。

- **ホストのディレクトリ:** `--user root`と、所有者のIDを指定した`LEAPMUX_UID`、`LEAPMUX_GID`を付けてコンテナーを起動してください。「[コンテナーのユーザーを選ぶ](/docs/self-hosting/containers/#choose-the-user-of-the-container)」を参照してください。
- **以前に別のUIDが使用したボリューム:** そのUIDをもう一度使用するか、新しいボリュームで始めてください。`chown`で所有者を変更しても、解決しません。LeapMuxのデータは、作成時のUIDに結び付けられているためです。

ホストのディレクトリが空の場合は、3つ目の方法も使えます: `sudo chown -R 1000:1000 <directory>`

### 「unable to setgid to root」、「Operation not permitted」、または「Read-only file system」 {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

コンテナーの起動に必要な権限を、プラットフォームが取り除いています。それぞれの場合に使うオプションは、「[コンテナーを制限する](/docs/self-hosting/containers/#restrict-the-container)」に記載されています。

## コンテナーは動作しているが、使えない {#a-container-runs-but-it-does-not-work}

### ポートが応答しない {#the-port-does-not-answer}

`solo`モードは、コンテナーの内部でだけ待ち受けます。1つのコンテナーでHubとWorkerを使うには、`LEAPMUX_MODE=dev`を使用してください。モードが`hub`または`dev`の場合は、`127.0.0.1:4327->4327/tcp`のようにポートが公開されていることを、`docker ps`で確認してください。この例のポートは、同じマシンからの接続にだけ応答します。

### launcherに「No agents available」と表示される {#the-launcher-shows-no-agents-available}

公式イメージには、コーディングエージェントが含まれていません。[エージェントを追加したイメージをビルド](/docs/self-hosting/containers/#add-a-coding-agent)してください。

### 設定したデータベースではなく、HubがSQLiteを使う {#the-hub-uses-sqlite-instead-of-my-database}

`LEAPMUX_HUB_STORAGE_TYPE`のような変数には、効果がありません。設定ファイル`/home/leapmux/.config/leapmux/hub/hub.yaml`で、`storage`のオプションを設定してください。

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec`からLeapMuxに接続できない {#docker-exec-cannot-reach-leapmux}

コンテナーが`LEAPMUX_UID`でユーザーを切り替える場合、`docker exec`は`root`として実行され、LeapMuxはこれを拒否します。コマンドにアカウントを指定してください。

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### 新しいコンテナーで、アカウントとworkspaceがなくなった {#the-accounts-and-workspaces-are-gone-in-the-new-container}

新しいコンテナーが、別のボリュームを使用しているか、ボリュームを使用していません。`docker inspect <container>`を実行すると、`Mounts`の下にボリュームが表示されます。以前のボリュームを`/home/leapmux`にマウントして、コンテナーをもう一度起動してください。

## 関連ページ {#related}

- [サービスとして実行する](/docs/self-hosting/services/): 起動、設定、ログについて確認します。
- [マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/): マシンがオフラインの場合、またはプロキシが問題を引き起こしている場合に参照します。
- [サインインとデータの問題を解決する](/docs/troubleshooting/auth-and-data/): 復元後にHubが起動しない場合、または誰もサインインできない場合に参照します。
