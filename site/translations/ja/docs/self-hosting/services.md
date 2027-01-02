---
title: "サービスとして実行する"
description: "macOS、Linux、WindowsでLeapMuxをバックグラウンドで実行する方法です。ログイン時またはシステム起動時の自動起動、状態とログの確認、設定の変更、データの移動を扱います。"
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start`は、LeapMuxをオペレーティングシステムのバックグラウンドサービスとしてインストールし、起動します。その後はターミナルを閉じても、LeapMuxは動作し続けます。このページでは、このサービスを起動、確認、変更、移動する方法を説明します。

コマンドは、`solo`、`hub`、`worker`、`dev`のどの[モード](/docs/self-hosting/run-modes/)でも同じです。例では`hub`を使います。`solo`では、`leapmux up`と`leapmux down`が、それぞれ`start`と`stop`の短縮形です。コンテナーでは、これらのコマンドを使わないでください。「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。

## LeapMuxを起動する {#start-leapmux}

{{< callout type="warning" >}}
`leapmux`の前に`sudo`を付けないでください。また、`root`で作業しないでください。サービスは、それを起動したアカウントで動作します。`root`で起動すると、すべてのエージェントとターミナルが、マシンに対するすべての権限を持ちます。必要な手順では、LeapMux自身が`sudo`を呼び出します。
{{< /callout >}}

{{< callout type="warning" >}}
システム起動時の自動起動を承認すると、Windowsは選択したアカウントに「サービスとしてログオン」（**Log on as a service**）の権利を付与します。サービスを削除した後も、この権利はアカウントに残ります。

ほかの人のためにシステム起動時の自動起動を承認すると、Windowsはセットアップ中に、その人のLeapMuxをすべての管理者権限で実行します。その人と、その人が使うLeapMuxの両方を信頼できる場合に限り、リクエストを承認してください。
{{< /callout >}}

1. コードまたはHubを所有するアカウントでログインします。
2. Workerの場合は、先に[登録](/docs/machines/outbound-worker/)します。
3. モードを指定してLeapMuxを起動します。

   ```bash
   leapmux daemon hub start
   ```

4. LeapMuxが自動的に起動するタイミングを選択します。2つの選択肢の違いは、次のセクションで説明します。1つ目を選ぶには`Enter`キーを押し、2つ目を選ぶには`2`と入力します。

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   デスクトップ環境のないLinuxサーバーでは、1つ目の選択肢が機能しないため、`Enter`キーを押すと`2`が選択されます。

5. インストールするサービスの内容として、アカウント、プログラム、設定ファイル、データディレクトリが表示されます。インストールするには、`y`と入力します。`Enter`キーだけを押した場合は、何も変更されません。

コマンドは、LeapMuxの準備が完了するまで待機します。その後、`Hub started.`、開くアドレス、このインスタンス用のコマンドを出力します。

Workerは、Hubに接続する前でも準備完了とみなされます。接続の状態は、`leapmux daemon worker status`の出力の別の行に表示されます。

## 自動起動のタイミングを選ぶ {#choose-login-or-boot-startup}

| | ログイン時の自動起動 | システム起動時の自動起動 |
| --- | --- | --- |
| 適した用途 | 自分のコンピューター | サーバー、または誰もログインしていない間も動作するコンピューター |
| 起動するとき | ログインしたとき | コンピューターが起動したとき |
| 停止するとき | 最後のログインセッションが終了したとき | コンピューターが停止したとき |
| macOSとLinuxでの`sudo` | 不要 | `start`、`restart`、`enable`、`disable`で必要 |
| Linuxの場合 | グラフィカルデスクトップが必要です。SSHでのログインは対象になりません。 | systemdを使うすべてのマシンで動作します。 |

質問を省略するには、コマンドで回答を指定します。

```bash
leapmux daemon hub start --startup=boot
```

ログイン時の自動起動を選んだ場合、画面をロックしたり、リモートデスクトップを切断したりしても、LeapMuxは停止しません。

Windowsでログイン時の自動起動を選択すると、LeapMuxはログイン中のセッションで動作し、そのセッションからログアウトすると停止します。パスワードも管理者の承認も必要ありません。システム起動時の自動起動には、Windowsアカウントのパスワードと管理者の承認が必要です。LeapMuxはパスワードをWindowsに渡すだけで、保存しません。

### サービスの権限 {#permissions-for-a-service}

Macでは、ログイン時にSoloモードを起動するプログラムを1つだけ選択してください。macOSがLeapMux Desktopを再び開き、サービスも起動する場合、同じデータディレクトリを使えるのはどちらか一方だけです。

macOSでは、`worker`、`solo`、`dev`で`enable`または`start`を実行すると、[フルディスクアクセス（Full Disk Access）とComputer Useの設定](/docs/getting-started/operating-system-permissions/#macos)を案内するメッセージが表示されます。Computer Useの設定は任意です。macOSはログイン前に確認画面を表示できません。エージェントが保護されたファイルを使う場合は、システム起動時の自動起動を使う前に、**LeapMux Service**にフルディスクアクセスを許可してください。LeapMuxがSSH経由でコピーするWorkerのような単体の実行ファイルは、更新によってパスが変わるとアクセス権を失うことがあります。

現在求められている権限だけをスキップするには、コマンドが入力を待っている間に`Enter`を押してください。サービスは、すでに持っている権限で引き続き動作します。`--yes`を指定した場合、SSH経由の場合、またはターミナルを使わない場合は、権限の設定画面は開きません。不足している権限を確認するには、`leapmux daemon worker status`を実行してください。`worker`は使用中のモードに置き換えてください。

Computer Useをオンにするかどうかを尋ねられたときに断ると、LeapMuxが再度確認することはありません。オンにするには、[ローカルでコマンドを実行](/docs/workspace/computer-setup/#turn-computer-use-on)してください。WindowsでComputer Useを使うには、ログイン時の自動起動を選択してください。システム起動時の自動起動では、デスクトップを制御できません。[Windowsの権限](/docs/getting-started/operating-system-permissions/#windows)を参照してください。

## 日常的に使うコマンド {#everyday-commands}

| コマンド | 機能 |
| --- | --- |
| `leapmux daemon hub status` | LeapMuxが動作しているかどうか、アドレス、最後に失敗した理由を表示します。 |
| `leapmux daemon hub logs -f` | ログを表示し、新しい内容を続けて表示します。 |
| `leapmux daemon hub restart` | LeapMuxを停止し、もう一度起動します。 |
| `leapmux daemon hub stop` | 次のログインまたはシステム起動まで、LeapMuxを停止します。 |
| `leapmux daemon hub start` | 同じ設定で、すぐにもう一度起動します。 |
| `leapmux daemon hub enable` | サービスを起動せずに、インストールまたは修復します。 |
| `leapmux daemon hub disable` | サービスを削除し、保存されたフラグを消去します。先にLeapMuxを停止してください。 |

`solo`、`worker`、`dev`では、停止または再起動すると、そのマシンのすべてのエージェント、シェル、コマンドが終了します。エージェントは、次にLeapMuxが起動したときに再び起動しますが、中断したターンは再開されません。エージェントはWorkerで動作しているため、`hub`を停止してもエージェントは終了しません。詳しくは、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

`systemctl`、`launchctl`、Windowsのサービス管理ツールではなく、これらのコマンドを使ってください。これらのコマンドは、LeapMuxの準備が完了するまで、またはデータの保存が終わるまで待機します。すべてのフラグの一覧は、[`leapmux daemon`のリファレンス](/docs/reference/commands/daemon/)にあります。

システム起動時の自動起動を選んだ場合、`sudo`を使えないアカウントでも、`status`、`logs`、`stop`は実行できます。`start`と`restart`の代わりに、別のアカウントでコンピューターを再起動してください（例: `sudo reboot`）。

## 状態とログを確認する {#check-status-and-logs}

```bash
leapmux daemon hub status
```

最初の行に、`Hub: Running`や`Hub: Failed`などの状態が表示されます。`Full log:`には、現在の起動分のログファイルが表示されます。スクリプトでは、`status --json`と[終了コード](/docs/reference/cli-reference/)を使えます。終了コードは、LeapMuxの動作中は`0`、停止中は`8`、失敗した場合は`1`です。

```bash
leapmux daemon hub logs -n 200
```

`logs`は、現在の起動分のログから、最後の部分を出力します。デフォルトは100行です。LeapMuxが動作していない場合は、直近の起動分のログの最後の部分を出力します。それより古いログは、起動ごとに1つずつ、`~/.local/state/leapmux/<mode>/logs/`にあります。LeapMuxは、現在の起動分と、その前の10回の起動分のログを保持します。1回の起動につき保持するのは最大12 MiBのため、何か月も動作しているHubでは、最も古い行から失われます。

## クラッシュした後 {#after-a-crash}

サービスがクラッシュした場合や、起動に失敗した場合、LeapMuxがサービスを再び起動することはありません。サービスは、次のログインまたはシステム起動まで、あるいは手動で起動するまで停止したままです。たとえば、マシンの起動中にPostgreSQLサーバーの準備ができていないと、Hubは停止したままになります。

- ほかの人も使うHubの場合は、監視ツールで[`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)を確認し、確認に失敗したら手動でHubを起動してください。
- 停電やクラッシュの後は、データベースが最大30秒間、以前のHubを動作中とみなす場合があります。その間に起動すると、`another Hub is already running`というメッセージで失敗します。マシンが30秒以内に再び起動した場合も同じです。しばらく待ってから、`leapmux daemon hub start`を実行してください。

自動的な再起動が必要な場合は、再起動ポリシーを設定した[コンテナー](/docs/self-hosting/containers/)、または独自のスーパーバイザーを使ってください。`leapmux daemon hub run`は、このような用途のために、サービスを使わずにLeapMuxをフォアグラウンドで実行するコマンドです。

## サービスの設定を変更する {#change-the-settings-of-a-service}

オプションを[設定ファイル](/docs/self-hosting/configuration/)に追加し、再起動してください。

```bash
leapmux daemon hub restart
```

サービスには、独自の設定もあります。LeapMuxは、最初の起動時にこれらの設定を保存します。

| 保存される設定 | 変更方法 |
| --- | --- |
| `start`または`restart`に指定したフラグ（`--listen`など） | `leapmux daemon hub restart --listen 127.0.0.1:4400`のように、フラグをもう一度指定します。ほかのフラグはそのまま残ります。 |
| ログイン時またはシステム起動時の自動起動 | `leapmux daemon hub restart --startup=boot` |
| `leapmux`プログラムのパス | 新しいパスにあるプログラムで`stop`、`enable`、`start`を実行します。アップグレードの後は、[通常は再起動だけで十分です](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)。 |
| シェルの`PATH` | `stop`、`disable`、`start`を実行します。この操作では、フラグも消去されます。 |

- 保存されたフラグは、次のシステム起動時も含めて、設定ファイルより優先されます。すべてのオプションを1か所で確認できるように、設定ファイルを使うことをお勧めします。
- `--listen`に新しい値を指定すると、保存された一覧全体が置き換えられます。
- LeapMuxは、サービスの変更内容をすべて表示し、適用する前に確認を求めます。

## サービスに環境変数を渡す {#give-the-service-environment-variables}

サービスには、`PATH`と、設定している場合の`XDG_STATE_HOME`および`XDG_DATA_HOME`を除いて、シェルの環境変数が引き継がれません。次の2つの場合、ほかの環境変数を渡す必要はありません。

- **エージェントのAPIキー:** Workerは、ログインシェルを通じてエージェントを起動します。そのため、エージェントは、`~/.zshrc`や`~/.bashrc`など、シェルのプロファイルで設定した環境変数を使えます。
- **LeapMuxのオプション:** `LEAPMUX_`で始まる環境変数ではなく、設定ファイルを使ってください。

ネットワークプロキシなど、ほかの環境変数を渡すには、変数名ごとに値を1つの文字列で書いたYAMLファイルを作成します。

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

ファイルの絶対パスを一度指定します。LeapMuxはこのパスを保存します。

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMuxは起動のたびにファイルを読み取るため、後で変更したときは、再起動するだけで反映されます。ファイルにシークレットが含まれる場合は、自分のアカウントだけがファイルを読み取れるようにしてください。

- パスを付けずに`--environment-file=`を指定すると、サービスからファイルの指定が削除されます。
- 後でファイルに`PATH`を追加した場合は、フラグをもう一度指定してください。指定しないと、保存された`PATH`が引き続き使われます。
- このファイルでアカウントを変更することはできません。`HOME`、`USER`、`LOGNAME`、`UID`、`EUID`、`SUDO_USER`と、対応するWindowsの環境変数`USERNAME`、`USERPROFILE`、`HOMEDRIVE`、`HOMEPATH`は、ファイルに含めないでください。

## スクリプトでコマンドを使う {#use-the-commands-in-a-script}

スクリプトは`start`の質問に回答できないため、フラグで回答を指定してください。

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes`は、サービスのインストールを承認します。`sudo`やWindowsのシステム起動時の自動起動に必要なパスワードを渡すことはできません。パスワードは、`ssh -t`などを使って、人が入力する必要があります。
- `--timeout`は、コマンドが待機する時間を変更します。デフォルトは、`start`が1分、`stop`が3分、`restart`が4分、`status`が3秒です。この時間を過ぎても、LeapMuxが起動または停止の処理を続けている場合があります。もう一度試す前に、`status`を実行してください。
- シャットダウンに3分を超える時間がかかると、オペレーティングシステムがLeapMuxを強制終了します。

## データディレクトリを移動する {#move-the-data-directory}

インスタンスは、大容量のディスクなど、同じマシンの別のパスに移動できます。別のマシンに移す場合は、代わりに[バックアップを復元](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)してください。

1. サービスを停止し、削除します。

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. ディレクトリを移動します。移動先の親ディレクトリは、自分のアカウントが所有している必要があります。データをコピーしないでください。Workerのデータが2つあると、両方が同じ識別情報を使うことになります。`solo`と`dev`では、`hub/`と`worker/`を含むディレクトリ全体を移動します。

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. 新しいパスを設定ファイル（ここでは`~/.config/leapmux/hub/hub.yaml`）に書き込みます。

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. サービスを起動します。保存された設定は古いパスのものなので、もう一度質問が表示されます。

   ```bash
   leapmux daemon hub start
   ```

ログは移動しません。Workerの場合は、保存されたほかのWorkerの鍵も移動しないため、移動したWorkerは、ほかの各Workerが次に提示する鍵を信頼します。古い鍵を引き継ぐには、移動の前後に、`Full log:`の行で`logs/`の上のディレクトリを確認してください。Workerを停止し、`cross-worker-pins.json`ファイルを古いディレクトリから新しいディレクトリにコピーして、Workerを再び起動してください。

## 複数のインスタンスを実行する {#run-several-instances}

インスタンスは、データディレクトリによって識別されます。1台のマシンで2つのHubを実行するには、それぞれに専用の設定ファイルを用意し、異なる`data_dir`と`listen`を設定します。そのうえで、すべてのコマンドに同じ`--config`を指定します。

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## サービスの名前 {#names-of-the-services}

これらの名前が必要になるのは、オペレーティングシステムのツールでサービスを探すときだけです。`<id>`は16文字です。完全な名前は、`start`の出力の`Definition:`の後に表示されます。

| システム | ログイン時の自動起動 | システム起動時の自動起動 |
| --- | --- | --- |
| macOS（launchd） | `~/Library/LaunchAgents/`の`com.leapmux.<mode>.<id>` | `/Library/LaunchDaemons/`の同じ名前 |
| Linux（systemd） | `~/.config/systemd/user/`の`leapmux-<mode>-<id>.service` | `/etc/systemd/system/`の同じ名前 |
| Windows | スケジュールされたタスク`leapmux-<mode>-<id>` | Windowsサービス`leapmux-<mode>-<id>` |

## 問題が起きた場合 {#if-something-goes-wrong}

まず、`leapmux daemon <mode> status`を実行してください。最後に失敗した理由が表示されます。メッセージの意味は、「[サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/)」で説明しています。

## 関連ページ {#related}

- [アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/): 新しいバージョンのインストール、データの保存、LeapMuxの削除を行います。
- [自分のマシン（Worker）](/docs/machines/workers/): アプリからWorkerを停止または再起動します。
