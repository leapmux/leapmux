---
title: "Workerを管理する"
description: "スクリプトからのLeapMux Workerの登録、ファイルの保護、Workerの移動または削除、SSH接続の制御、管理者によるすべてのWorkerの一覧表示について説明します。"
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

このページは、Hubを運用する人や、スクリプトでマシンを準備する人を対象としています。スクリプトからマシンを登録する方法、Workerが保持するファイル、Workerを移動または削除する方法、管理者が確認できる内容を説明します。

Workerは、マシン上で動作するLeapMuxのプログラムで、そのマシンでエージェントとターミナルを実行します。マシンのユーザー向けには、ほかに2つのページがあります。「[SSHで接続できないマシンを追加する](/docs/machines/outbound-worker/)」では、アプリでの登録方法を説明しています。「[自分のマシン（Worker）](/docs/machines/workers/)」では、**Workers**の一覧を説明しています。

計画を立てる際は、次の3つの点を考慮してください。

- **WorkerがHubに接続します。** Workerへの接続は発生しないため、マシンのポートを開く必要はありません。ファイアウォールの内側やプライベートネットワークでも動作します。
- **Workerは1つのアカウントに属します。** 登録時に表示されるコードを承認したアカウント、または登録キーを作成したアカウントが所有者です。ほかのユーザーは、管理者であっても、そのWorkerを使えません。チームでは、各自が自分のWorkerを登録します。
- **エージェントは、WorkerのOSアカウントとして動作します。** そのアカウントが読み書きできるものは、エージェントもすべて読み書きできます。`root`ではなく、パスワードなしで`sudo`を使えない専用のアカウントを使用してください。確認方法は、「[信頼モデル](/docs/security/trust-model/#what-an-agent-can-reach)」で説明しています。

LeapMux Desktopと`leapmux up`には専用のWorkerが含まれているため、登録は不要です。

## スクリプトから登録する {#register-from-a-script}

新しいマシンは、人がブラウザーで承認します。スクリプトでは、代わりに登録キーを使います。マシン（ここでは`build-box`）には、`leapmux`コマンドが[インストール](/docs/getting-started/installation/)されている必要があります。次のコマンドは、自分のコンピューターで実行してください。先に、Workerを使うアカウントで、そのコンピューターからサインインしておきます。

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **最初のコマンド:** しばらく本人確認をしていない場合は、ブラウザーでの本人確認を求めます。自分が立ち会わずにスクリプトを実行する場合は、先に`leapmux worker key create`を一度実行し、本人確認を済ませてください。1回の本人確認は{{< duration elevation-window >}}有効です。それより後にスクリプトを実行する場合は、もう一度本人確認が必要です。[権限の昇格](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)を参照してください。
- **キー:** 1回だけ使用でき、有効期間は{{< duration registration-key-ttl >}}間です。`--registration-key-stdin`は標準入力からキーを読み取るため、キーがプロセスの一覧やシェルの履歴に残ることはありません。キー自体を値として受け取るフラグはありません。
- **最後のコマンド:** サービスをインストールして起動します。`--yes`は、サービスのインストールを承認します。このフラグを指定しても、macOSとLinuxでは`sudo`がパスワードを求める場合があります。`ssh -t`を使うと、パスワードを入力できます。
- **`ssh`がマシン上の`leapmux`を見つけられない場合:** プログラムの絶対パスを指定してください。

その後、`leapmux worker ping name:build-box`で接続を確認してください。最初のコマンドがエラーを出力した場合は、「[登録に失敗する場合](/docs/machines/outbound-worker/#when-registration-fails)」を参照してください。

## `--hub`に指定するアドレス {#addresses-for---hub}

| 形式 | 例 | 用途 |
| --- | --- | --- |
| `https://`または`http://` | `https://hub.example.com` | 別のマシンのHub |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | 同じMacまたはLinuxマシンのHub |
| `npipe:<name>` | `npipe:leapmux-hub` | 同じWindowsマシンのHub |

このフラグを指定できるのは、`register`だけです。後で別のアドレスを使うには、[Workerを登録し直して](#move-a-worker-to-another-hub)ください。

## Workerのファイル {#files-of-a-worker}

Workerは、次のファイルをデータディレクトリに保存します。デフォルトは`~/.local/share/leapmux/worker`です。

| ファイル | 内容 | 保護 | バックアップ |
| --- | --- | --- | --- |
| `credentials.json` | Hubのアドレス、Workerのトークン、Workerの秘密鍵 | 必要。コピーを持つ人は、このWorkerになりすませます。 | 必要 |
| `worker.db` | 会話、ターミナルの出力、すべてのワークスペースのタイトル、共有メモリ（暗号化なし） | 必要。ソースコードやパスワードが含まれる場合があります。 | 履歴を残す場合は必要。マシンが1台だけの場合は、タイトルと共有メモリの唯一のコピーにもなります。 |
| `scratch/` | 保存されているスクラッチフォルダーとそのマーカー | 必要。個人のファイルが含まれる場合があります。 | `worker.db`および2つのマーカーと一緒に保存 |
| `lifecycle/` | ロック | 変更しないでください。 | 不要 |

`scratch/`ディレクトリ全体を`worker.db`と一緒にバックアップし、復元するときも両方を一緒に復元してください。Workerがスクラッチフォルダーごとに生成した名前は変更しないでください。Workerはその名前を使って、データベースから該当するフォルダーを探します。また、共通のファイル`scratch-base-id`と、各フォルダーの`.leapmux/scratch-token`ファイルに保存されたフォルダー固有のトークンを確認します。

たとえば、`--data-dir /srv/leapmux/worker`を指定して起動したスタンドアロンのWorkerは、1つのスクラッチフォルダーに対して次のファイルを保存します。最後のパスでは、Workerが生成したフォルダー名は`Ab12`で始まります。

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

後からGitリポジトリを初期化しても、トークンはスクラッチフォルダーに残ります。Gitが`.leapmux/scratch-token`を未追跡ファイルとして表示する場合があります。コミットする前に、ステージ済みのファイルを確認してください。

状態ディレクトリには、ログ、サービス用に保存されたフラグ、このWorkerが信頼するほかのWorkerの鍵が保存されます。デフォルトは`~/.local/state/leapmux/worker`です。登録が完了するまでの間は、秘密鍵を含む`pending-registration.json`も保存されます。

別のデータディレクトリを使う場合、状態ディレクトリは`~/.local/state/leapmux/instances/<hash>`です。`leapmux daemon worker status`が出力するログのパスから、このディレクトリを確認できます。

バックアップの方法は、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」で説明しています。

## Workerを別のHubに移す {#move-a-worker-to-another-hub}

Hubのアドレスを変更する場合や、Workerに新しい鍵を設定する場合も、同じ手順を使います。登録し直したWorkerは別の新しいWorkerとして扱われ、古いタブは引き継がれません。エージェントとシェルは終了します。

マシンで次のコマンドを実行してください。3つ目のコマンドがアドレスを出力します。Workerを起動する前に、そのアドレスを開いてコードを承認してください。「[コードを承認する](/docs/machines/outbound-worker/#approve-the-code)」を参照してください。

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

共有メモリを別のHubに移すには、先に[ファイルに保存](/docs/workspace/shared-memory/#keep-a-backup)し、移行先のHubでインポートしてください。

`deregister`を実行するには、古いHubに接続できる必要があります。古いHubがすでに存在しない場合や、古いHubがこのWorkerを認識しない場合は、2つ目のコマンドの代わりに、データディレクトリの`credentials.json`を削除してください。古いHubにWorkerがまだ表示される場合は、古いHubでも削除してください。

## Workerを削除する {#remove-a-worker}

Workerの登録を解除すると、Hubは、そのWorkerで動作しているものをすべて終了し、アクセスをすぐに遮断します。この操作は元に戻せません。`worker.db`ファイルは、ワークスペースのタイトルと[共有メモリ](/docs/workspace/shared-memory/)のコピーとともに、マシンに残ります。それ以降の変更は、そのマシンに届きません。

- **アプリの場合:** **Workers**セクションでWorkerのメニューを開き、**Deregister…**\ を選択します。
- **コマンドラインで自分のWorkerを削除する場合:** `leapmux worker deregister <worker>`を実行します。
- **マシン上で操作する場合:** `leapmux daemon worker stop`を実行してから、`leapmux daemon worker deregister`を実行します。
- **管理者がユーザーのWorkerを削除する場合:** `leapmux admin worker deregister <worker>`を実行します。どのユーザーのWorkerにも使えます。

オンラインのWorkerは、自身の登録を削除して終了します。オフラインのWorkerも、7日以内に接続すれば、その接続時に同じ処理を行います。7日を過ぎると、HubはそのWorkerを認識しなくなります。Workerは、手動で停止するまで[接続を試み続けます](/docs/troubleshooting/workers-and-network/#http-401-or-http-403)。

バックグラウンドサービスも削除するには、マシンで`leapmux daemon worker disable`を実行してください。

{{< callout type="warning" >}}
アカウントの唯一のマシンを削除すると、そのアカウントのワークスペースのタイトルと共有メモリが失われます。そのため、LeapMuxは、これに同意するよう求めます。コマンドラインでは、`--remove-only-copy`を追加してください。
{{< /callout >}}

`worker.db`が残っていれば、タイトルと共有メモリは元に戻せます。同じマシンを同じアカウントで登録し直すと、マシンにあるコピーが再び使われます。また、マシンからまだ送信されていない変更がある場合は、アプリとコマンドがそのことを知らせます。

次の2種類のWorkerでは、操作が異なります。

- **LeapMuxがSSHで接続するマシン:** **Deregister…**\ の代わりに、[**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)があります。
- **LeapMux Desktopまたは`leapmux up`のWorker:** オンラインの間は、**Deregister…**\ が表示されません。LeapMuxが自動的に登録するためです。

## SSH接続を制御する {#control-ssh-connections}

Workerは、[SSHを使って](/docs/machines/ssh-hosts/)ほかのマシンに接続できます。このとき、Worker自身のOSアカウントのSSH鍵とSSH設定を使います。Hubが`ssh`を実行することはなく、SSH鍵も、これらのマシンの一覧も保存しません。

WorkerのSSH接続を禁止するには、`--ssh-enabled=false`を指定してWorkerを起動するか、設定ファイルに`ssh_enabled: false`を追加してください。

| Worker | ほかのマシンへの接続 | 変更の可否 |
| --- | --- | --- |
| 自分で登録したWorker | 可能 | `ssh_enabled`で変更可能 |
| `solo`または`dev`のWorkerと、LeapMux DesktopのWorker | 可能 | 不可 |
| LeapMuxがSSHで起動したWorker | 不可 | 不可 |

別のSSHファイルを使うには、環境変数`LEAPMUX_SSH_CONFIG`と`LEAPMUX_SSH_KNOWN_HOSTS`を設定してください。インターネットに接続できないネットワークでは、`LEAPMUX_SSH_WORKER_BINARY`で、LeapMuxがほかのマシンにコピーするプログラムを指定します。これらの環境変数は、「[CLIリファレンス](/docs/reference/cli-reference/)」に記載しています。バックグラウンドサービスの場合は、サービスの[環境変数ファイル](/docs/self-hosting/services/)に追加してください。

## ほかのWorkerからのコマンドを拒否する {#refuse-your-other-workers}

1つのWorkerにあるエージェントとターミナルは、同じアカウントのほかのすべてのWorkerを使えます。ほかのWorkerのファイルを読み取ったり、そこでターミナルを開いたり、エージェントを起動したりできます。こうしたアクセスを防ぐ必要があるマシンでは、この機能をオフにしてください。

```bash
leapmux daemon worker start --accept-worker-calls=false
```

Workerの設定ファイルに`accept_worker_calls: false`を追加することもできます。[`solo`のWorker](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev)の場合は、`solo.yaml`に追加してください。

リモートのHubを使っている間に[LeapMux Desktopがユーザーのコンピューターで実行するWorker](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)の場合は、**Preferences → Desktop → Let agents on your other machines use this computer**をオフにしてください。LeapMuxはこの変更を再起動せずに適用するため、そのコンピューターのエージェントは動作し続けます。オフにすると、LeapMuxは、ほかのWorkerが開いているトンネルと接続をすぐに終了します。

このオプションがオフの場合、Workerは、ほかのWorkerにあるエージェントやターミナルからのコマンドとトンネルをすべて拒否します。また、ほかのWorkerのブラウザータブが[このWorkerのネットワークを使う](/docs/workspace/browser/#use-the-network-of-another-machine)ことも拒否します。ユーザーが自分で開いたタブも例外ではありません。このオプションでは、次のことは防げません。

- **ユーザー自身による使用:** アプリと、LeapMuxの外で実行する`leapmux`コマンドでは、引き続きこのWorkerを使えます。
- **ユーザー自身のサインインを使うプログラム:** このWorkerは、こうしたプログラムをユーザー本人と区別できません。そのため、このWorkerにアクセスさせてはならないエージェントがあるマシンでは、`leapmux auth login`を実行しないでください。
- **タブを閉じる操作:** タブを閉じるのはHubです。そのため、ほかのWorkerにあるエージェントやターミナルは、引き続きこのWorkerのタブを閉じられます。閉じると、そのタブのエージェントまたはシェルは終了します。
- **タイトルと共有メモリの受け取り:** アカウントのすべてのマシンに保存されるため、このマシンにも引き続き届きます。そのため、別のマシンのエージェントが保存したエントリーを、このマシンのエージェントが読み取り、それに従うことがあります。
- **逆方向のアクセス:** このWorkerのエージェントは、引き続きほかのWorkerを使えます。それも防ぐには、ほかのWorkerでこのオプションをオフにしてください。

LeapMuxがSSHで起動したWorkerには、このオプションはありません。

## Workerが接続を維持する仕組み {#how-a-worker-keeps-its-connection}

Hubは、10秒ごとに各Workerにpingを送信します。2回続けて応答がないと、Hubは接続を閉じます。Workerは、30秒間pingが届かないと接続を閉じます。

その後、Workerは、動作している限り自動的に再接続を試みます。最初の試行までの待ち時間は1秒で、失敗するたびに2倍になり、最大3分まで延びます。多数のWorkerが同時に接続しないように、各待ち時間は、最大20%の範囲で増減します。この間も、エージェントは作業を続けます。

## すべてのユーザーのWorkerを確認する {#see-the-workers-of-all-users}

管理者は、すべてのWorkerを確認し、削除できます。[管理者権限でサインイン](/docs/self-hosting/admin-cli/)した後、LeapMuxの外のシェルで次のコマンドを実行してください。

| コマンド | 機能 |
| --- | --- |
| `leapmux admin worker list` | Workerの一覧を表示します。1人のユーザーに絞り込むには`--user alice`を、削除済みのWorkerも含めるには`--status all`を追加します。 |
| `leapmux admin worker get <worker>` | 1つのWorkerの情報を表示します。削除済みのWorkerも表示できます。 |
| `leapmux admin worker deregister <worker>` | Workerを削除します。 |
| `leapmux admin worker reg-key list` | 有効な登録キーの一覧を表示します。ほかのキーも表示するには、`--include-expired`を追加します。 |
| `leapmux admin worker reg-key revoke <reg-key>` | キーを無効にします。 |
| `leapmux admin worker reg-key purge-expired` | 期限切れのキーと、取り消したキーを削除します。 |

一覧のステータス`active`は、Workerが登録済みであることを示します。`ONLINE`列は、現在接続されているかどうかを示し、`LAST SEEN`は、最後に接続していた時刻を示します。

管理者は、ほかのユーザーのキーを作成できません。各ユーザーが自分のキーを作成します。

## 関連ページ {#related}

- [自分のマシン（Worker）](/docs/machines/workers/): マシンの状態、停止と再起動、変更された鍵について説明しています。
- [マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/): マシンがオフラインになる理由を説明しています。
- [Workerのブラウザー対応](/docs/self-hosting/worker-browser/): ブラウザータブを使えるようにマシンを準備します。
- [アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/): Workerのファイルを保存し、新しいバージョンをインストールします。
