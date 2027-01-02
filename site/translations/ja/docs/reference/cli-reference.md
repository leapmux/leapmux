---
title: "CLIリファレンス"
description: "すべてのleapmuxコマンドに共通する内容を調べられます。短縮名、グローバルフラグ、終了コード、Hubを見つける方法、環境変数、使用するファイルを掲載しています。"
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

このページには、すべての`leapmux`コマンドに共通する内容を掲載しています。個々のコマンドの引数とフラグについては、「[コマンドリファレンス](/docs/reference/commands/)」を参照してください。コマンドの使い方を学ぶには、「[コマンドラインを使う](/docs/cli/cli-guide/)」から始めてください。

## 最上位のコマンドグループとグローバルフラグ {#top-level-command-groups-and-global-flags}

`leapmux --help`でも、同じグループが表示されます。

| グループ | コマンド | リファレンス |
|---|---|---|
| Daily Work | `tree`, `digest`、`search`、`show`、`workspace`、`section`、`tab`、`agent`、`artifact`、`terminal`、`browser`、`computer`、`events`、`notify`、`notification`、`usage`、`memory`、`role`、`automation` | [ワークスペースとタブ](/docs/reference/commands/workspaces-and-tabs/)、[検索](/docs/reference/commands/search/)、[エージェント](/docs/reference/commands/agents/)、[アーティファクト](/docs/reference/commands/artifacts/)、[ターミナル](/docs/reference/commands/terminals/)、[ブラウザー](/docs/reference/commands/browser/)、[コンピューター](/docs/reference/commands/computer/)、[イベント](/docs/reference/commands/workers-and-events/)、[使用量](/docs/reference/commands/usage/)、[共有メモリとロール](/docs/reference/commands/memory/)、[オートメーション](/docs/reference/commands/automations/) |
| Files & Git | `file`、`git`、`worktree` | [Gitとファイル](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`、`window`、`layout` | [レイアウトとウィンドウ](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`、`doctor`、`auth`、`context`、`settings`、`worker`、`ssh`、`tunnel`、`setup` | [認証とセッション](/docs/reference/commands/auth-and-session/)、[Worker](/docs/reference/commands/workers-and-events/)、[開発者ツール](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`、`rpc`、`recover` | [管理](/docs/reference/commands/admin/)、[rpc](/docs/reference/commands/auth-and-session/)、[recover](/docs/reference/commands/recover/) |
| Meta | `guide`、`skill`、`version`、`commands`、`completion`、`help` | [開発者ツール](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`、`up`、`down` | [daemon](/docs/reference/commands/daemon/) |

`up`は`daemon solo start`の短縮形、`down`は`daemon solo stop`の短縮形です。`rpc`は、HubまたはWorkerのプロシージャのうち、専用のコマンドがないものを呼び出します。ほかのコマンドが行う[安全性の確認](/docs/cli/cli-guide/#what-a-command-refuses)は、一切行いません。

プログラムも同じ情報を読み取れます。`leapmux commands [prefix] --json`は、各コマンドを引数、フラグ、使用例とともに出力します。`--compact`を付けると、説明、使用例、省略可能なフラグが省かれます。`leapmux guide`は、コーディングエージェント向けのガイドを出力します。

### グローバルフラグ {#global-flags}

| フラグ | デフォルト | 機能 |
|---|---|---|
| `--hub <url>` | 「[Hubの決定順序](#hub-resolution-order)」を参照 | 指定したHubを使用します。 |
| `--ssh <target>` | なし | 指定したマシンを[SSH経由で](/docs/cli/remote-commands/)使用します。保存済みのホスト、`~/.ssh/config`のホスト、`user@host[:port]`、`ssh://…`のいずれかを指定します。 |
| `--via-worker <worker>` | コマンドが選択 | `ssh`を実行するWorkerを選択します。 |
| `--json` | 無効 | 結果ごとに1行のJSONを出力します。 |
| `--format <format>` | `text` | `text`、`json`、`ndjson`、`tsv`のいずれかです。 |
| `-q`、`--quiet` | 無効 | IDだけを1行に1つずつ出力します。 |
| `--fields <names>` | すべて | カンマ区切りで指定した列またはフィールドだけを出力します。 |
| `--no-header` | 無効 | 表のヘッダー行を省きます。 |
| `-w`、`--wide` | 無効 | IDと長い値を省略せずに出力します。 |
| `--color <when>` | `auto` | `auto`、`always`、`never`のいずれかです。 |
| `-v`、`--version` | | プログラムのバージョンを出力します。このフラグを使えるのは、`leapmux`自体だけです。 |

`--quiet`を、`--json`または`--format`と組み合わせないでください。これらのフラグの一部を受け付けないコマンドもあります。該当するコマンドは、「[コマンドリファレンス](/docs/reference/commands/)」に記載しています。

`leapmux version`は、HubとWorkerのバージョンも出力します。

### 短縮名 {#short-names}

次の名前は今後も変わらないため、スクリプトで使用できます。`workspace`を`works`とするなど、自分で短くした名前は、今後のバージョンで2つのコマンドに一致する可能性があります。

| 短縮名 | コマンド |
|---|---|
| `lmx` | `leapmux` |
| `ag`、`term`、`br`、`cu` | `agent`、`terminal`、`browser`、`computer` |
| `ws`、`wt`、`wk`、`win` | `workspace`、`worktree`、`worker`、`window` |
| `ev`、`notif`、`tun`、`ctx` | `events`、`notification`、`tunnel`、`context` |
| `pref`、`prefs`、`skills` | `settings`、`settings`、`skill` |
| `overview`、`ps` | `tree` |
| `ls`、`mv`、`cat` | `list`、`move`、`read` |
| `rm` | `close`、`delete`、`remove`のうち、そのグループにあるコマンド |
| `new` | `create` |
| `agent req`、`agent msg`、`agent q` | `agent requests`、`agent messages`、`agent queue` |
| `file grep`、`file find` | `file search`、`file glob` |
| `tunnel fwd`、`tunnel nc` | `tunnel forward`、`tunnel connect` |

### 時間の指定方法 {#durations}

`--timeout`などのフラグには、`ms`、`s`、`m`、`h`の単位を使用します。たとえば、`90s`や`1h30m`と指定します。`daemon`コマンドと設定ファイルでは`d`と`w`も使用でき、単位のない数値は秒数を意味します。

## 終了コード {#exit-codes}

すべてのコマンドは、次の終了コードを使用します。`--json`を付けたコマンドが失敗すると、`{"error": …}`を標準出力に出力します。フィールドは`code`、`message`、`hints`、`retryable`です。

| 終了コード | エラーの`code` | 意味 | 対処 |
|---|---|---|---|
| 0 | | 成功しました。 | そのまま続けてください。 |
| 1 | `invalid_argument`、`conflict`、`internal`、`version_mismatch` | HubやWorker、または事前の確認でリクエストが拒否されたか、処理が失敗しました。 | メッセージを読んでください。`conflict`の場合は、現在の状態を確認してください。同じ`--request-id`を異なるメッセージに使用した場合も、`conflict`になります。 |
| 2 | `usage` | コマンドラインが誤っているか、選択が必要な項目が指定されていません。LeapMuxは何も送信していません。 | コマンドを修正してください。 |
| 3 | `not_logged_in`、`permission_denied` | 有効なサインインがないか、権限が不足しています。 | もう一度サインインするか、より多くの権限を持つトークンを使用してください。 |
| 4 | `not_found`、`ambiguous_target` | 一致する対象がないか、2つ以上あります。 | IDを使用してください。 |
| 5 | `self_target_refused`、`tab_busy_refused` | 実行すると、コマンド自身のタブを閉じるか、実行中の作業を停止することになります。 | 待つか、メッセージに示されたフラグを指定してください。 |
| 5 | `agent_waiting` | エージェントが回答を待っているため、メッセージは送信されませんでした。 | `leapmux agent requests`を実行してください。 |
| 5 | `browser_refused` | Workerが`browser`コマンドを拒否しました。 | メッセージで理由を確認してください。 |
| 5 | `computer_refused` | Workerが`computer`コマンドを拒否しました。 | メッセージで理由を確認してください。 |
| 5 | `conflict` | `git branch delete`または`worktree remove`: 削除すると、コミットまたは未コミットの変更が失われます。 | 作業内容を残すか、内容を確認してから`--force`を指定してください。 |
| 5 | `conflict` | `file put`または`file get`: コピー先がすでに存在します。`worker exec`: ステータスファイルがすでに存在します。`worktree preview`または`verify`: チェックアウトが変更されたか、`--allow-transfer`が指定されていません。`worktree overlap --fail-on conflict`: 一部のマージをテストできませんでした。`worktree forget`: 実行がまだ続いている可能性があります。 | 別のファイルを選択するか、メッセージで求められている判断をしてください。 |
| 6 | `timeout`、`not_found`、`conflict`、またはエラーなし | 条件が満たされる前に、待機が終了しました。`not_found`の場合は、タブが閉じられたか、誰かがメッセージを削除しました。`conflict`の場合は、スキーマに一致する返信がありませんでした。 | エージェントまたはターミナルを確認してください。 |
| 7 | `worker_offline`、`unavailable` | HubまたはWorkerを現在利用できません。`retryable`は`true`です。 | 後でもう一度試してください。 |
| 7 | | `worktree overlap`、`verify`、`cancel`: 結果が、すべてのチェックアウトまたはマシンを網羅していません。 | 結果に示された対象範囲を確認してください。 |
| 8 | | `daemon <mode> status`の場合のみ: サービスが停止しています。 | |
| 130 | | `Ctrl+C`が押されました。この場合、`leapmux events`は0で終了します。 | |

次の2つのコマンドは、ほかのコードを返します。

- `worker exec`は、実行したプログラムの終了コードで終了します。`--json`を付けた場合は、プログラムが失敗すると1で終了します。
- `daemon <mode> status`は、サービスが動作していれば0で終了します。WorkerがHubに現在接続されていない場合も同じです。サービスの起動や実行に失敗したか、応答しない場合は1で終了します。

また、`browser`コマンドは、Workerがブラウザーをダウンロードしている間と、正常に動作するブラウザーがWorkerにない場合にも、7で終了します。

## Hubの決定順序 {#hub-resolution-order}

コマンドは、次のうち最初に見つかったものを使用します。

| 順序 | 指定元 | 備考 |
|---|---|---|
| 1 | `--hub <url>` | タブの中でも使用できます。ただし、タブの中では`browser`、`computer`、`artifact publish`、`artifact revise`、`artifact group publish`、ファイルまたはマニフェストを指定した`artifact group revise`、`artifact group create`はこのフラグを受け付けず、`admin`は動作しません。 |
| 2 | タブ | `LEAPMUX_CONTROL_SOCK`が、タブの中のコマンドをそのWorkerに接続します。 |
| 3 | `LEAPMUX_HUB` | |
| 4 | 保存済みのHub | `leapmux context use --hub <url>`または`leapmux auth use <url>`で保存します。 |
| 5 | 唯一のサインイン | このコンピューターに保存済みのサインインが1つだけある場合に使用されます。 |
| 6 | このコンピューターのLeapMux | 保存済みのサインインがない場合にだけ使用されます。コマンドは、動作中の`solo`、`dev`、`hub`をこの順に探します。 |

`LEAPMUX_CONTROL_CONFIG_DIR`または`LEAPMUX_CONTROL_STATE_DIR`が設定されている場合、最後の指定元は使用されません。

どれにも該当しない場合、コマンドは「no Hub selected」というエラーで失敗します。`--ssh`を指定すると、その場合でも多くのコマンドが[Hubなしで動作します](/docs/cli/remote-commands/#without-a-hub)。

## Workerの決定順序 {#worker-resolution-order}

1つのWorkerで実行されるコマンドは、次のうち最初に見つかったものを使用します。

1. 引数`<worker>`、`--worker`、または`--ssh`
2. `LEAPMUX_SSH`
3. タブのWorker
4. `leapmux context use --ssh <host>`または`leapmux context use --worker <worker>`で保存したマシン
5. オンラインの自分のWorkerが1つだけの場合は、そのWorker

`file put`と`file get`では、常に`--worker`または`--ssh`の指定が必要です。`leapmux agent open --role <role>`では、アカウントのロールで、ロール内のすべてのエージェントが同じ1つのWorkerだけを完全一致で許可しており、`--worker`も`--ssh`も指定されていない場合、コマンドはそのWorkerを使用します（リポジトリのロールは、選択されているWorkerを変更しません）。`--worker`も`--ssh`も指定しない場合、`agent search`、`usage`、[アーティファクトやグループを検索するコマンド](/docs/workspace/artifacts/#read-from-another-worker)は、ユーザーが所有するオンラインのすべてのWorkerを検索対象にします。

## ローカルサービス {#local-services}

`leapmux daemon <mode>`は、このコンピューターのLeapMuxを制御します。モードは、`solo`、`hub`、`worker`、`dev`のいずれかです。「[実行モード](/docs/self-hosting/run-modes/)」では各モードを比較し、「[サービスとして実行する](/docs/self-hosting/services/)」では手順を説明しています。すべてのフラグは、[daemonコマンド](/docs/reference/commands/daemon/)と[recoverコマンド](/docs/reference/commands/recover/)のページに掲載しています。

| コマンド | 機能 |
|---|---|
| `daemon <mode> start` | サービスがない場合はインストールし、起動して、準備ができるまで待ちます。 |
| `daemon <mode> stop` | サービスを停止し、停止が完了するまで待ちます。 |
| `daemon <mode> restart` | 停止してから、サービスとしてもう一度起動します。 |
| `daemon <mode> status` | 状態、アドレス、直近の失敗を出力します。 |
| `daemon <mode> logs` | 直近の起動のログを出力します。`-f`を付けると、ログを継続して表示します。 |
| `daemon <mode> enable` | ログイン時またはシステム起動時に起動するよう、サービスをインストールします。その場では起動しません。 |
| `daemon <mode> disable` | サービスを削除します。先に停止してください。 |
| `daemon <mode> run` | サービスを使わずにフォアグラウンドで動作します。コンテナー向けです。 |
| `daemon worker register` | このコンピューターをWorkerとして登録します。起動はしません。 |
| `daemon worker deregister` | このコンピューターにある、停止中のWorkerの登録を削除します。 |
| `daemon worker cross-worker-pins` | このWorkerが保存した、ほかのWorkerの鍵の一覧表示と削除を行います。 |
| `daemon worker browser` | ブラウザータブ用のブラウザーのインストールと確認を行います。 |
| `daemon worker computer` | [コンピュータータブ](/docs/workspace/computer-setup/)用のプログラムのインストールと確認、Computer Useのオンとオフの切り替えを行います。 |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json`は、`{"data": <report>}`を1行で出力します。取得できない値は`null`になります。

| フィールド | 値 |
|---|---|
| `instance_id`、`mode` | テキスト |
| `execution` | `service`または`foreground` |
| `startup` | `login`または`boot` |
| `configured` | サービスが保存済みの設定と一致する場合は`true` |
| `process` | `state`、`pid`、`started_at`。状態は`starting`、`running`、`stopping`、`stopped`、`failed`、`unresponsive`のいずれかです。 |
| `readiness` | `starting`、`ready`、`ready_for_setup`、`failed`のいずれか |
| `url` | ブラウザーで開くアドレス。Workerの場合、サービスが停止中の場合、TCPアドレスがない場合は`null`です。 |
| `registration` | `state`、`worker_id`、`hub_url`。状態は`not_applicable`、`unregistered`、`pending`、`registered`、`invalid`のいずれかです。 |
| `worker_key_sha256` | Workerの[鍵のダイジェスト](/docs/machines/workers/#when-the-key-of-a-machine-changed)。`solo`モードと`dev`モードのWorkerの場合も含みます。 |
| `connection` | `state`と`last_error`。状態は`not_applicable`、`pending_setup`、`connecting`、`connected`、`disconnected`のいずれかです。 |
| `attempt` | 直近の起動: `id`、`started_at`、`ended_at`、`exit_code`、`error`、`log_path` |
| `diagnostics` | ログからの抜粋のリスト。それぞれに`kind`、`title`、`body`、`source`があります。 |

### Workerの登録を解除する3つのコマンド {#three-commands-that-deregister-a-worker}

| コマンド | 対象のWorker | 実行する場所 |
|---|---|---|
| `leapmux daemon worker deregister` | このコンピューターのWorker | Workerを停止した後、そのコンピューターで実行します。保存済みの認証情報も削除しますが、会話は残します。 |
| `leapmux worker deregister <worker>` | 自分のWorkerのいずれか | 自分のアカウントでサインインしていれば、どこからでも実行できます。 |
| `leapmux admin worker deregister <worker>` | 任意のユーザーのWorker | タブの外で、管理者として実行します。 |

## 環境変数 {#environment-variables}

### コマンド用に設定する変数 {#variables-that-you-set-for-a-command}

| 変数 | 機能 |
|---|---|
| `LEAPMUX_HUB` | `--hub`を指定せず、コマンドをタブの外で実行する場合に使うHubです。 |
| `LEAPMUX_SSH` | `--ssh`も`--worker`も指定しない場合に使う、SSH接続先のマシンです。 |
| `LEAPMUX_CONTROL_CONFIG_DIR` | [コマンドのすべてのファイル](#files-of-the-leapmux-command)を保存するフォルダーです。保存済みのデフォルト値、サインイン情報、鍵が含まれます。 |
| `LEAPMUX_CONTROL_STATE_DIR` | サインイン情報と鍵だけを保存するフォルダーです。 |
| `LEAPMUX_CONTROL_NO_PROMPT` | どのような値でも、設定されていれば、コマンドが質問することはなく、進行状況のアニメーションも表示しません。回答が必要な場合、コマンドは失敗します。エージェントタブの中と、`CI=true`の場合も同じ動作になります。 |
| `LEAPMUX_FOCUS_NEW` | `1`の場合は新しいタブをすぐに表示し、`0`の場合はバックグラウンドで開きます。`--focus`と`--no-focus`が優先されます。 |
| `LEAPMUX_NO_CONTROL_HANDOFF` | どのような値でも、設定されていれば、タブの中の`leapmux`は各コマンドを自身で実行します。設定されていない場合、タブとバージョンが異なるプログラムは、タブのバージョンのプログラムにコマンドを引き渡します。 |
| `NO_COLOR`、`CLICOLOR_FORCE` | `--color`が`auto`の場合に、色を無効または有効にします。 |
| `XDG_CONFIG_HOME`、`XDG_DATA_HOME`、`XDG_STATE_HOME`、`XDG_CACHE_HOME`、`XDG_RUNTIME_DIR` | [LeapMuxのフォルダー](#files-and-directories)の場所を変更します。値は必ず絶対パスで指定してください。 |
| `LEAPMUX_RUNTIME_DIR` | ソケットを置くフォルダーです。ソケットのパスが長すぎるとLeapMuxが報告した場合は、短いパスを設定してください。 |

**スクリプトを自分のサインインから分離するには、`LEAPMUX_CONTROL_CONFIG_DIR`だけに新しいフォルダーを設定してください。**\ `LEAPMUX_CONTROL_STATE_DIR`では不十分です。この場合も、コマンドはユーザー自身の`context.json`を読み取ります。そこにHubを保存していると、コマンドは新しくサインインしたHubではなく、保存済みのHubを使用します。

### タブの中の変数 {#variables-in-a-tab}

LeapMuxは、各エージェントとターミナルに次の変数を設定します。読み取るだけにし、設定しないでください。

| 変数 | 設定される場所 | 値 |
|---|---|---|
| `LEAPMUX_DIR` | すべて | [一時ファイル用のフォルダー](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | すべて | `leapmux`が接続するソケット |
| `LEAPMUX_CONTROL_TOKEN` | すべて | このタブの認証情報 |
| `LEAPMUX_CONTROL_USER_ID` | すべて | 自分のユーザーID |
| `LEAPMUX_CONTROL_WORKER_ID` | すべて | タブのWorker |
| `LEAPMUX_CONTROL_CLI` | すべて（`.AppImage`の場合を除く） | Workerに対応する`leapmux`の絶対パス |
| `LEAPMUX_CONTROL_WORKING_DIR` | すべて | タブを開いたときの作業フォルダー |
| `LEAPMUX_CONTROL_TAB_ID`、`LEAPMUX_CONTROL_TAB_TYPE` | すべて（Quakeターミナルを除く） | タブのIDと、`agent`または`terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | ターミナル | ターミナルのID |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | エージェント | エージェントの種類。`--provider`のデフォルト値にもなります。 |

あるタブから別のタブを開いても、元のタブの値が引き継がれることはありません。

### Workerの変数 {#variables-of-a-worker}

Workerは、起動時に次の変数を読み取ります。サービスに変数を設定する方法については、「[サービスとして実行する](/docs/self-hosting/services/)」を参照してください。

| 変数 | 機能 |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`、`LEAPMUX_SHELLS` | [ターミナルタブのシェル](/docs/workspace/terminals/)を選択します。 |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | モデルを選択しない場合に、新しいエージェントが使うモデルです。`<AGENT>`は、`CLAUDE`、`CODEX`、`COPILOT`、`ANTIGRAVITY`、`GROK`、`MUSE`、`DEVIN`、`OPENCODE`、`COMMANDCODE`、`PI`、`OHMYPI`、`HERMES`、`ZCODE`、`QODER`、`DEEPSEEK_HARNESS`のいずれかです。 |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | 推論強度を選択しない場合に、新しいエージェントが使う推論強度です。対象のエージェントは、上の行と同じです。Claude Codeでは、モデルも設定または選択した場合にだけ機能します。 |
| `LEAPMUX_ZCODE_SCRIPT`、`LEAPMUX_ZCODE_NODE` | LeapMuxがZCodeを見つけられない場合に使う、`zcode.cjs`のパスと、それを実行するNode.jsです。 |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | GitHub CLIのログイン情報があるフォルダーの絶対パスです。`leapmux worktree inspect --verbose`は、これを使ってプルリクエストとそのチェックを読み取ります。Workerがこの目的でほかのGitHubログイン情報を使うことはありません。 |

`ssh`を実行するプログラム（Workerまたは`leapmux`コマンド）は、次の変数も読み取ります。

| 変数 | 機能 |
|---|---|
| `LEAPMUX_SSH_CONFIG` | `~/.ssh/config`の代わりに使うファイルです。 |
| `LEAPMUX_SSH_KNOWN_HOSTS` | 既知のホスト鍵を保存する別のファイルです。 |
| `LEAPMUX_SSH_WORKER_BINARY` | SSH接続先のマシンにコピーする、このコンピューター上の`leapmux`プログラムです。 |
| `LEAPMUX_RELEASES_URL` | リリースファイルのHTTPSアドレスです。デフォルトは`https://leapmux.dev/releases`です。 |
| `LEAPMUX_CHANNEL` | `default`、`stable`、`prerelease`のいずれかです。開発ビルドは`prerelease`、リリース版は`default`を使用します。 |

HubとWorkerのほとんどのオプションには、`LEAPMUX_HUB_`または`LEAPMUX_WORKER_`で始まる変数もあります。`storage.type`のように名前にドットを含むオプションには、変数がありません。すべてのオプションの一覧は、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」にあります。コンテナーは、[`LEAPMUX_MODE`](/docs/self-hosting/containers/)も読み取ります。

## ファイルとディレクトリ {#files-and-directories}

LeapMuxは、OSアカウントごとに、自身のファイルを次の5つのフォルダーの下に保存します。

| フォルダー | macOSとLinux | Windows | `XDG_*`変数 |
|---|---|---|---|
| 設定（config） | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| データ（data） | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| 状態（state） | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| キャッシュ（cache） | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| ランタイム（runtime） | `/tmp/leapmux-<uid>` | 一時フォルダー内のフォルダー | `$XDG_RUNTIME_DIR/leapmux` |

### HubとWorkerのファイル {#files-of-a-hub-and-a-worker}

`<mode>`は、`solo`、`hub`、`worker`、`dev`のいずれかです。`<data>`は、そのモードのデータフォルダーです。`solo`と`dev`では、データフォルダーと状態フォルダーのそれぞれに`hub`フォルダーと`worker`フォルダーがあり、この2つの構成要素のファイルが入っています。

| ファイル | 内容 |
|---|---|
| `<config>/<mode>/<mode>.yaml` | 自分で指定したオプション。LeapMuxは、このファイルがなくても動作します。 |
| `<data>/` | デフォルトでは、アカウントのデータフォルダーの下にある`<mode>`フォルダー。`--data-dir`で別のフォルダーを選択できます。 |
| `<data>/hub.db` | SQLiteを使うHubのデータベース |
| `<data>/encryption.key` | Hubの鍵ファイル。秘密情報として扱ってください。 |
| `<data>/worker.db` | Workerの会話、キュー、ターミナルと、すべてのワークスペースのタイトル、共有メモリ |
| `<data>/credentials.json` | Workerの登録情報。秘密鍵が含まれます。秘密情報として扱ってください。 |
| `<data>/lifecycle/` | ロックファイルと、動作中のサービスの状態。編集しないでください。 |
| `<state>/<mode>/service.yaml` | サービスの保存済みの設定 |
| `<state>/<mode>/logs/` | 現在の起動分と、その前の10回の起動分のログ |
| `<state>/<mode>/pending-registration.json` | 完了していない登録の情報。秘密鍵が含まれます。登録が成功するか、Hubが登録を拒否すると、LeapMuxが削除します。 |
| `<state>/<mode>/cross-worker-pins.json` | このWorkerが信頼する、ほかのWorkerの鍵 |
| `<state>/worker-directories/` | このコンピューターにある各Workerのデータディレクトリの場所の記録。`leapmux daemon worker computer`は、この記録を使ってWorkerを見つけます。 |
| `<data>/hub.db.setup.lock`、`<data>/worker.db.setup.lock` | 空のファイル。このファイルによって、データベースを作成または更新するプログラムは、一度に1つだけになります。 |
| `<runtime>/…/hub.sock`、`endpoints.json` | 動作中のサービスのローカルソケットとそのアドレス |

アカウントのデータフォルダーの外にあるデータフォルダーを選択した場合、状態は`<state>/instances/<id>/`に保存されます。スクリプトでは、これらのファイルから状態を読み取らず、必ず`status --json`で読み取ってください。

Soloモードでは、LeapMux Desktopは`solo`モードのファイルを使用しますが、[自身のログ](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)は`<state>/desktop/logs/`に書き込みます。

### `leapmux`コマンドのファイル {#files-of-the-leapmux-command}

| ファイル | 内容 |
|---|---|
| `<config>/control/context.json` | `leapmux context use`で保存した値 |
| `<config>/control/ssh-hosts.json` | コマンド自身がSSHで接続するマシン |
| `<state>/control/credentials/<hub>.json` | 1つのHubに対する自分のサインイン情報。秘密情報として扱ってください。 |
| `<state>/control/<hub>/pins.json` | コマンドが信頼するWorkerの鍵 |

`LEAPMUX_CONTROL_CONFIG_DIR`は、`<config>/control`と`<state>/control`の両方のフォルダーを置き換えます。`LEAPMUX_CONTROL_STATE_DIR`は、両方の変数を設定した場合も含め、`<state>/control`だけを置き換えます。

### ダウンロードされるファイル {#downloads}

`<cache>/browser/chrome/`にはブラウザータブ用のブラウザーが、`<cache>/ssh-binaries/`にはSSH接続先のマシン用のプログラムが保存されます。どちらも削除できます。LeapMuxがもう一度ダウンロードします。

`<cache>/computer/`にはコンピュータータブ用のプログラムが保存されます。削除した場合は、`leapmux daemon worker computer install`でもう一度インストールしてください。

バックアップについては、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」を参照してください。

## 関連ページ {#related}

- [コマンドリファレンス](/docs/reference/commands/): 各コマンドの引数とフラグを掲載しています。
- [設定リファレンス](/docs/self-hosting/configuration-reference/): HubとWorkerのオプションを掲載しています。
- [エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/): スクリプトで終了コードを使う方法を説明します。
