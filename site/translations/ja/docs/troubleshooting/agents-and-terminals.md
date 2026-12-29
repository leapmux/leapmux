---
title: "エージェントとターミナルの問題を解決する"
description: "エージェントが表示されない、起動しない、応答しない場合、ターミナルが終了した場合、シェルが表示されない場合、タブに「no Hub selected」エラーが表示される場合の対処方法を説明します。"
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

このページでは、エージェントまたはターミナルが起動しない場合、応答しない場合、自分のシェルとは異なる動作をする場合の対処方法を説明します。どの確認も、エージェントを実行しているマシンで行ってください。そのマシンで開いたLeapMuxのターミナルタブを使うのが、最も手早い方法です。ただし、手順に「自分のターミナル」とある場合は、そちらを使ってください。

## エージェントがランチャーに表示されない {#my-agent-does-not-appear-in-the-launcher}

エージェントとモデルのメニューに**No agents available**と表示されるか、インストールしたエージェントが一覧にありません。**Agents unavailable**と表示される場合は、LeapMuxがマシンに問い合わせできていません。マシンがオンラインであることを確認してください。

LeapMuxがエージェントを一覧に表示するのは、マシンのログインシェルがそのエージェントのコマンドを見つけられる場合だけです。Windowsでは、このシェルはデフォルトでPowerShellです。そのため、WSLにだけインストールしたエージェントは見つかりません。そのようなエージェントは、Windowsにもインストールしてください。各エージェントのコマンドは、「[エージェント機能マトリックス](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for)」に記載されています。

1. **Preferences → Agents**を開くか、**Workers**でマシンのメニューから**Check Agents…**\ を選択し、マシンを展開してログインシェル、`PATH`、見つかった実行ファイル、ヒントを確認します。コマンドラインからは、`leapmux doctor --provider <provider>`（または`leapmux doctor --provider all`）を実行します。
2. ランチャーで、メッセージ入力欄の上にある最初のボタンを確認します。エージェントをインストールしたマシンが表示されている必要があります。
3. そのマシンでターミナルタブを開き、エージェントのコマンド（`claude --version`など）を実行します。
4. シェルがコマンドを見つけられない場合は、そのマシンにエージェントをインストールします。すでにインストールしている場合は、`~/.zshrc`や`~/.bashrc`などのシェルのプロファイルで、エージェントのディレクトリを`PATH`に追加します。
5. ランチャーで、エージェントとモデルのメニューを開き、**Refresh Agents and Models**をクリックします。

これで、エージェントがメニューに表示されます。`leapmux agent providers`でも、同じ一覧を確認できます。

表示されない場合は、次の原因を確認してください。

- **エイリアスまたはラッパー:** エイリアス、関数、スクリプトを、コマンドの代わりに使うこともできます。その場合は、エージェントをフォアグラウンドで実行し、すべての引数を渡し、標準入力と標準出力をエージェントにそのまま使わせ、エージェントの終了ステータスを返す必要があります。
- **Windowsのコマンドプロンプト:** LeapMuxは、コマンドプロンプトを通じてエージェントを起動できません。`LEAPMUX_DEFAULT_SHELL`にコマンドプロンプトを設定している場合は、LeapMuxを実行するプロセスの環境で、この変数を削除するか、PowerShellに設定してください。
- **一般的ではないシェル:** LeapMuxは、Bash、Zsh、Fish、POSIX sh、Dash、BusyBox ash、posh、Ksh 93、mksh、Csh、Tcsh、Elvish、Nushell、Xonsh、Yash、Windows PowerShell 5.1、PowerShell 7のプロファイルを読み込みます。Nushellは、最新のリリースを使用してください。
- **ログインシェルの無効化:** オプション`use_login_shell`は、デフォルトでオンです。オフの場合、LeapMuxはログインプロファイルを読み込みません。詳しくは、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」を参照してください。
- **ZCode:** LeapMuxは、ZCodeのデスクトップアプリも探します。別の場所を設定する方法については、「[LeapMuxでZCodeを使う](/agents/zcode/)」を参照してください。

## エージェントの起動に失敗する {#the-agent-fails-to-start}

タブに**Claude Code failed to start**のようなメッセージが表示され、その下にエラーが表示されます。

1. **Preferences → Agents**を開くか、**Workers**でマシンのメニューから**Check Agents…**\ を選択して、準備状態、サインイン状態、エラー、ヒントを確認します。コマンドラインから確認する場合は、`leapmux doctor --provider <provider>`を実行します。
2. エラーを読みます。ほとんどの場合、エラーはエージェント自体から出力されたものです。
3. 同じマシンの同じフォルダーでターミナルタブを開き、`claude`などのコマンドで、そこからエージェントを起動します。
4. エージェントが報告する問題を修正します。よくある原因は、サインインの有効期限切れと、フォルダーが存在しなくなったことです。
5. エージェントのタブに戻り、エラーの下の**Restart Agent…**\ を選択します。

タブのチャットと設定は保持されます。エージェントが会話を続けられない場合の対処方法については、「[再起動、再開、フォーク](/docs/agents/restart-and-fork/)」を参照してください。

選択したGitのworktreeが変更されたとWorkerから通知されたら、ファイルはそのまま残してください。チェックアウトのパスと選択したブランチを確認してください。Workerは、worktreeのGit管理ディレクトリにある`leapmux/worktree-id`を確認します。このファイルがない場合や内容が変わっている場合、Workerはタブを再起動しません。チェックアウトを確認してから、新しいタブで開いてください。

スクラッチフォルダーが一覧から消えた場合は、元のフォルダーを残してください。マーカーがない場合や変更されている場合、Workerはフォルダーを検証できません。[新しいスクラッチフォルダー](/docs/agents/start-an-agent/#work-without-a-project)を作成してください。必要な計画やアップロード済みのファイルも含めて、ファイルをコピーしてください。その際、新しいフォルダーの`.leapmux/scratch-token`は上書きしないでください。`.leapmux/tmp`だけを削除すれば、トークンはそのまま残ります。

[`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker)がないと、登録済みのスクラッチフォルダーが一覧に表示されない場合があります。一覧が空というだけでは、フォルダーが登録されたことがあるかどうかは判断できません。

ベースディレクトリを別の場所に移動してよいのは、次の両方が確認できた場合だけです。初めてスクラッチフォルダーを作成しようとしたときに、マーカーを書き込む前にWorkerが停止したことと、その後も一度も作成に成功していないことです。Workerを停止してください。`scratch`ディレクトリを丸ごと別の場所に移動し、中身はそのまま残してください。Workerを起動し、もう一度スクラッチフォルダーを作成してください。

### 起動が5分以内に終わらない {#the-start-takes-longer-than-five-minutes}

LeapMuxは、5分たっても準備が整わないエージェントを停止します。処理の遅いマシンでは、制限時間を延ばしてください。新しい制限時間は、再起動後に適用されます。**再起動すると、そのマシンのすべてのシェルと、エージェントのすべてのターンが終了します**。

LeapMux Desktopと`leapmux up`の場合は、**Preferences → Administration → Limits & Timeouts**を開き、**Agent startup timeout**を`600`秒に設定してください。その後、LeapMuxを再起動してください。

Workerを独立したサービスとして実行している場合は、そのマシンの自分のターミナルで、次のコマンドを実行してください。

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## ZCodeへの最初のメッセージが失敗する {#the-first-message-to-zcode-fails}

ZCodeが、モデルプロバイダーが設定されていない、またはLeapMuxに認証情報がないと報告します。この場合、LeapMuxが使用できるZCodeのサインイン情報が、このマシンにありません。

1. エージェントを実行しているマシンで、ZCodeのデスクトップアプリを開きます。
2. サインインし、そこでメッセージを1つ送信します。
3. LeapMuxで、タブのメニューから**Restart Agent…**\ を選択します。

## コマンドまたはAPIキーが、ターミナルでは使えるのにエージェントでは使えない {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMuxは、ログインシェルを通じて各エージェントを起動します。そのため、エージェントには、シェルのプロファイルで設定した変数が引き継がれます。1つのターミナルウィンドウでだけ設定した変数は引き継がれません。

1. 変数をシェルのプロファイルに追加します。たとえば、`~/.zshrc`に`export MY_API_KEY=...`と書きます。
2. LeapMuxで新しいターミナルタブを開き、`printenv MY_API_KEY`を実行します。シェルに値が表示されます。
3. エージェントのタブのメニューから**Restart Agent…**\ を選択します。新しいプロセスが、プロファイルをもう一度読み込みます。

## メッセージが送信待ちのまま、エージェントが何もしない {#my-message-waits-and-the-agent-does-nothing}

コンポーザーの上を確認してください。次のいずれかの理由が表示されています。

- **未回答の承認リクエストまたは質問があります。** エージェントは回答を待っています。次のメッセージは、ターンが終了した後に送信されます。
- **Queue paused because the agent was interrupted.** ユーザーまたは別のエージェントが、このエージェントを中断しました。LeapMuxは、中断のたびにキューを一時停止します。待機中のメッセージを送信するには、**Resume**をクリックしてください。
- **Queue paused because LeapMux restarted while the agent worked.** 再起動によって終了したターンを、エージェントが再実行することはありません。**Resume**をクリックし、「中断したところから続けてください」のようなメッセージを送信してください。
- **Queue paused because the agent stopped.** チャットのエラーを読み、エージェントを再起動してから、**Resume**をクリックしてください。
- **Queue paused because an input may not have reached the agent.**（入力がエージェントに届いていない可能性があるため、キューが一時停止しました。）再試行すると、メッセージが2回送信される可能性があります。**Retry**をクリックする前に、チャットの直近のメッセージを確認してください。

キューの各状態については、「[メッセージのキューへの追加、予約、実行中のターンへの指示](/docs/agents/input-queue/)」を参照してください。

## 設定を変更するとエージェントが再起動する {#the-agent-restarts-after-i-change-a-setting}

これは正常な動作です。ほとんどの設定は実行中のエージェントに適用されますが、新しいプロセスを必要とする設定も、エージェントごとにいくつかあります。その場合、LeapMuxは同じタブでエージェントを再起動し、会話はそのまま続きます。新しいプロセスが起動しない場合は、「[エージェントの起動に失敗する](#the-agent-fails-to-start)」を参照してください。

## チャットの画像をコピーできない {#i-cannot-copy-an-image-from-the-chat}

HTTPS経由またはlocalhostでLeapMuxを開いてください。ブラウザーにクリップボードへの書き込みを許可してください。ブラウザーで画像をコピーできない場合は、**Download Image**をクリックしてください。ダウンロードに失敗した場合は、ブラウザーがダウンロードを許可しているか、保存先に十分な空き容量があるかを確認してください。

## ターミナルに入力できず、「Press Enter to restart」と表示される {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

ターミナルの最後の行は、次のいずれかです。

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

1行目は、`exit`を実行した後など、シェルが終了したことを示します。2行目は、そのマシンでLeapMuxが停止または再起動したことを示します。以前の出力は、画面に残ります。

**Enter**キーを押すと、同じディレクトリで新しいシェルが起動します。`Ctrl+D`を押すと、タブが閉じます。

## 使いたいシェルがランチャーに表示されない {#my-shell-does-not-appear-in-the-launcher}

インストールしたシェルがランチャーの一覧にないか、**No shells available**と表示されます。

LeapMuxは、`PATH`から`sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh`、`powershell`を探し、デフォルトのシェルを追加します。この処理は1回だけ行われ、結果はLeapMuxが再起動するまで保持されます。

- **インストールしたばかりのシェル:** そのマシンでLeapMuxを再起動してください。再起動すると、そのマシンで実行中のシェルと、エージェントのターンが終了します。
- **そのほかのシェル:** LeapMuxを実行するプロセスの環境で、`LEAPMUX_DEFAULT_SHELL`にシェルの名前またはパスを設定してください。
- **独自の一覧:** 同じ環境で`LEAPMUX_SHELLS`を設定してください。LeapMuxは、この一覧のシェルとデフォルトのシェルを選択肢として表示します。項目は、`PATH`と同じ方法で区切ってください。

## `leapmux`で「no Hub selected」と表示される {#leapmux-says-no-hub-selected}

コマンドが、次のエラーを出力します。

```text
error: not_logged_in: no Hub selected
```

**LeapMuxのタブ**では、コマンドは`LEAPMUX_CONTROL_SOCK`と`LEAPMUX_CONTROL_TOKEN`の2つの変数から接続情報を取得します。このエラーは、これらの変数がないことを示します。

1. `env | grep LEAPMUX_CONTROL`を実行します。変数がある場合は、複数の行が出力されます。
2. 何も出力されない場合は、スクリプトまたは入れ子になったシェルが変数を削除しています。新しいターミナルタブを開き、そこでコマンドを実行します。
3. 新しいタブにも変数がない場合は、LeapMuxがタブ用の接続を作成できていません。「[トラブルシューティング](/docs/troubleshooting/)」でそのマシンのログの場所を確認し、ログに記録された理由を読みます。macOSとLinuxでよくある原因は、データディレクトリの権限と、パスが長すぎることです。

**自分のターミナル**では、一度サインインしてください。

```sh
leapmux auth login --hub https://hub.example.com
```

アドレスは、ブラウザーで開くアドレスに置き換えてください。ブラウザーのないマシンでは、`--device-code`を追加してください。詳しくは、「[コマンドラインを使う](/docs/cli/cli-guide/)」を参照してください。

## 関連ページ {#related}

- [対応エージェント](/agents/): 各エージェントのセットアップ手順と制限を確認します。
- [権限と承認](/docs/agents/permissions/): エージェントが承認を求める理由と、求めない理由を確認します。
- [停止する条件と動き続ける条件](/docs/machines/keep-agents-running/): コンピューターの再起動、スリープ、ログアウトで終了するものを確認します。
- [トラブルシューティング](/docs/troubleshooting/): そのほかの症状と、報告に添える情報を確認します。
