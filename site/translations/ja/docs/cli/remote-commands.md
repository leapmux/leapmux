---
title: "別のマシンでコマンドを実行する"
description: "別のマシンでプログラムを実行して出力と終了コードを受け取ったり、マシンとの間でファイルをコピーしたり、SSHでしか接続できないマシンを使ったりする方法を説明します。"
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

1つのシェルから、自分のどのマシンでもプログラムを実行できます。このページのコマンドは、アプリと同じ暗号化された接続を使います。そのため、相手のマシンでポートを開く必要も、ログインする必要もありません。エージェントを実行するマシンは、Workerと呼ばれます。

例では、`build-box`という名前のWorkerを使います。`leapmux worker list`は、ユーザーのWorkerの名前を出力します。

## プログラムを実行する {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

出力は、プログラムの実行中に表示されます。プログラムが終了すると、`leapmux worker exec`は同じ終了コードで終了します。そのため、テストが失敗するとスクリプトも失敗します。

- `leapmux`のフラグは、すべて`--`の前に置いてください。その後ろは、すべてプログラムとその引数です。Worker名を省略すると、デフォルトのWorkerが使われます。
- `--dir`には、Worker上の絶対パスを指定するか、Worker側で展開されるように`~/`で始まるパスを引用符で囲んで指定します（`--dir '~/app'`）。指定しない場合、プログラムはそのマシンのホームフォルダーで起動します。
- `--timeout 20m`を指定すると、20分後にプログラムが停止し、コマンドは終了コード6で終了します。指定しない場合、制限はありません。最大値は24時間です。
- `--env NAME=value`は変数を設定し、`--stdin`は標準入力をプログラムに送ります。

LeapMuxは、シェルを使わずにプログラムを直接起動します。`&&`、パイプ、`*`を使うには、`--shell`（または`--shell=<shell>`）を指定し、`--`の後ろに1つのコマンド文字列を渡してください。Workerが`npm`などのプログラムを見つけられない場合は、`bash -lc`のようなログインシェルを直接起動し、アカウントのプロファイルを読み込むようにしてください。

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

引用符の外にある`<`と`>`は、自分のシェルが処理します。次のコマンドは、手元のファイル`data`をWorkerに送り、結果を自分のコンピューターの`data.gz`に書き込みます。

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

プログラムにはターミナルがないため、ユーザーに質問できません。ターミナルを必要とするプログラムには、`leapmux worker shell name:build-box`でシェルを開くか、[ターミナルタブ](/docs/workspace/terminals/)を使ってください。

### プログラムの失敗と接続の失敗を見分ける {#tell-a-failed-program-from-a-failed-connection}

プログラムの終了コードが、`leapmux`自体のエラーを示す番号と同じになることがあります。たとえば、7は、Workerを利用できないことも意味します。スクリプトで両者を区別する必要がある場合は、レポートを保存してください。

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

このファイルは、実行前に存在していてはいけません。実行後のファイルには、プログラムの終了コードを含む`data`、またはLeapMuxがプログラムを実行できなかった理由を含む`error`が入ります。

`--json`を指定すると、コマンドはレコードを出力します。プログラムの出力はbase64形式で、最後のレコードの`.data.exit_code`に終了コードが入ります。この場合、プログラムが失敗すると、コマンド自体は必ず1で終了します。

## ファイルをコピーする {#copy-files}

先にコピー元、次にコピー先の正確なパスを指定します。Worker側のパスは、絶対パスで指定する必要があります。

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| フラグ | 機能 |
| --- | --- |
| `-r` | フォルダーをコピーします。コピー先が存在していてはいけません。 |
| `--mkdir` | コピー先の上位にある、存在しないフォルダーを作成します。 |
| `--overwrite` | 既存の1つのファイルを置き換えます。指定しない場合、コマンドは5で終了します。 |
| `--dry-run` | 両方のパスを確認し、何もコピーしません。サイズを調べるために、コピー元全体を読み取ります。 |

- 1回にコピーできるのは、最大2 GiB、ファイルとフォルダーを合わせて最大100,000個です。どちらのマシンにも、一時コピーのための空き容量が必要です。
- LeapMuxは、シンボリックリンクをコピーしません。シンボリックリンクを含むフォルダーを指定すると、コマンドは失敗します。
- 標準入力から読み取るか、標準出力に書き込むには、手元のパスの代わりに`-`を使います。
- コピーに数秒以上かかる場合、進捗が標準エラー出力に表示されます。表示しないようにするには、`-q`を指定してください。

ソースコードのコピーには、多くの場合、`git push`と`git fetch`を使うほうが簡単です。

## SSHでマシンを使う {#use-a-machine-over-ssh}

`ssh`で接続できるマシンであれば、LeapMuxを一度も実行したことがなくても、同じコマンドで使えます。`gpu-box`は、SSH設定にあるホスト、または`user@host`に置き換えてください。

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

初めて使うときに、LeapMuxは自身のプログラムをそのマシンにコピーします。対応するシステムについては、「[SSHでマシンを追加する](/docs/machines/ssh-hosts/)」を参照してください。

- `--worker`を指定できるコマンドには、`--worker ssh:gpu-box`も指定できます。
- すべてのコマンドでそのマシンを使うには、`LEAPMUX_SSH=gpu-box`を設定するか、`leapmux context use --ssh gpu-box`を実行します。コマンドに`--worker`を指定すると、そちらが優先されます。
- スクリプトでは、不明なホスト鍵についてSSHがユーザーに質問できません。鍵を確認し、`leapmux ssh trust gpu-box`で一度だけ保存してください。`--yes`を付けると、このコマンドは質問しません。
- Hubへのサインインが必要な場合は、マシンへの初回の接続時に、LeapMuxが[本人確認](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)を求めることがあります。スクリプトでは本人確認を行えないため、スクリプトを実行する前に、そのマシンに一度接続しておいてください。

### SSH接続を開始する場所 {#where-the-ssh-connection-starts}

| 状況 | `ssh`を実行する場所 |
| --- | --- |
| 自分のWorkerの1つが`ssh`を実行できる（たとえば、Soloモードの自分のコンピューター） | そのWorker。複数ある場合は、`--via-worker`で1つを選択します。 |
| Hubを使っているが、そのようなWorkerがオンラインではない | コマンドを入力したコンピューター（コマンドが終了するまで） |
| Hubをまったく使っていない | コマンドを入力したコンピューター（コマンドが終了するまで） |
| LeapMuxのタブの中でコマンドを実行する | コマンドは接続を開始しません。すでに接続されているマシンだけを使えます。 |

コマンドを入力したコンピューターが`ssh`を実行する場合は、コマンドを実行するたびに接続し直します。マシンの接続を維持するには、別のターミナルウィンドウで`leapmux ssh bridge gpu-box`を実行してください。マシン自体がHubに接続できる場合は、`leapmux ssh connect gpu-box`を使うと、ウィンドウを開いておかなくても接続できます。

### Hubを使わない場合 {#without-a-hub}

一度もHubにサインインしたことがなく、自分のコンピューターでLeapMuxが動作していない場合も、`--ssh`は使えます。コマンドは、その実行のためだけに、専用のLeapMuxを一時的に起動します。終了時に、相手のマシンに置いたものを、LeapMuxのプログラムを除いてすべて削除します。

この場合は、次のコマンドを使えます。

- `worker exec`、`worker shell`、`worker ping`、`worker info`
- `file list`、`read`、`search`、`put`、`get`
- `git`と`worktree`（スナップショットとその検証を除く）
- `tunnel`、`usage`、`terminal shells`、`skill list`
- `agent open --wait`、`terminal open --wait`、`agent providers`、`agent sessions`

`tree`、`workspace`、`tab`、または`--wait`を付けない`agent open`など、そのほかのコマンドには、動作し続けるLeapMuxが必要です。先に`leapmux up`で起動してください。

## 問題が起きた場合 {#if-something-goes-wrong}

- **`worker exec`の実行中に接続が切れた:** Workerは直ちにプログラムを停止します。プログラムが完了したかどうかはわかりません。何かを変更するコマンドをもう一度実行する前に、マシンの状態を確認してください。
- **コマンドの終了後、または`Ctrl+C`を押した後も、プログラムが動作し続ける:** LeapMuxは、プログラムと、そのプログラムが起動したプログラムを停止します。macOSとLinuxでは、バックグラウンドサービスのように、起動元から自身を切り離すプログラムは、残ることがあります。この方法でサービスを起動しないでください。
- **コピーが結果を表示せずに終了した:** コマンドを繰り返す前に、コピー先を確認してください。
- **Hubが応答しないため、`--ssh`が失敗する:** 一度サインインすると、コマンドは常にそのHubを使います。1つのコマンドだけを[Hubなしで](#without-a-hub)実行するには、`LEAPMUX_CONTROL_CONFIG_DIR`に新しい空のフォルダーを設定してください。
- **SSHがマシンの鍵を認識しない、または鍵が変わった:** 「[SSHでマシンを追加する](/docs/machines/ssh-hosts/)」を参照してください。

## 関連ページ {#related}

- [マージ前に並列作業を検証する](/docs/guides/verify-parallel-work/): 統合した変更のテストを、別のマシンで実行します。
- [別のマシンのサービスに接続する](/docs/machines/tunnels/): リモートマシンのポートを使います。
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec)と[`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): すべてのフラグを調べます。
