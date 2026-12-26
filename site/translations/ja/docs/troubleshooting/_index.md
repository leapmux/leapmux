---
title: "トラブルシューティング"
description: "画面に表示された症状を探し、確認を行って、対処方法のページに進みます。確認によって何かが変更されることはありません。ログの場所と、問題の報告方法も説明します。"
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

表の中から該当する症状を探し、その横に書かれた確認を行ってください。次に、症状のリンクをクリックして対処方法を開いてください。どの確認を行っても、構成が変わることはありません。

## よくある問題 {#the-most-frequent-problems}

以下の確認に、`leapmux`コマンドは必要ありません。

| 症状 | 最初に確認すること |
| --- | --- |
| [ランチャーに「No agents available」と表示される、または使いたいエージェントがない](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | LeapMuxでターミナルタブを開き、`claude`などのコマンドで、そこからエージェントを起動してください。 |
| [ウィンドウを閉じたらエージェントが停止した](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | **Preferences → Desktop**で、**Menu bar icon**（macOS）または**Tray icon**がオンになっていますか。 |
| [メッセージを送信しても、エージェントが何もしない](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | コンポーザー（チャットのメッセージ入力欄）の上を見てください。エージェントが質問をしていませんか。または、キューが一時停止していませんか。 |
| [**Workers**セクションのマシンに赤い点が表示される](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | マシンの電源が入っていて、スリープしておらず、ネットワークに接続されていますか。 |
| [LeapMux Desktopが接続できない](/docs/troubleshooting/desktop-app/) | **Connect**ボタンの下のメッセージを読んでください。 |

## 該当するページを探す {#find-the-right-page}

```mermaid
flowchart TD
  Open{"LeapMuxは開きますか？"}
  Open -- "いいえ、デスクトップアプリが開かない" --> Desktop["LeapMux Desktop"]
  Open -- "いいえ、Webページが開かない" --> Services["サービスとコンテナー"]
  Open -- "サインインできない" --> Auth["サインインとデータ"]
  Open -- "はい" --> Machine{"マシンは接続されていますか？"}
  Machine -- "いいえ" --> Network["マシンとネットワーク"]
  Machine -- "はい" --> What{"何が動作しませんか？"}
  What -- "エージェントまたはターミナル" --> Agents["エージェントとターミナル"]
  What -- "アーティファクトまたはそのプレビュー" --> Artifacts["アーティファクト"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

左サイドバーの**Workers**セクションに表示される緑色の点は、マシンが接続されていることを示します。

## 確認するマシンを特定する {#know-which-machine-to-check}

LeapMuxには3つの要素があり、それぞれが別のコンピューターで動作していることもあります。確認は、該当する要素が動作しているコンピューターで行わなければ、役に立ちません。

| 要素 | 役割 | 動作する場所 |
| --- | --- | --- |
| アプリ | タブを表示する | 目の前のコンピューターまたはスマートフォン |
| Worker | エージェントとターミナルを実行する | コードがあるマシン |
| Hub | アプリとWorkerを接続し、アカウントを保持する | サーバー |

LeapMux DesktopをSoloモードで使う場合、または`leapmux up`を使う場合は、3つとも1台のコンピューターで動作します。

[`leapmux`コマンド](/docs/cli/cli-guide/)がある場合は、まず目の前のコンピューターで`leapmux doctor`を実行してください。このコマンドは、Hub、サインインの状態、マシンの鍵、接続中の各マシンを確認します。LeapMuxのターミナルタブでは、このコマンドをすぐに使えます。ただし、`.AppImage`版のLeapMux Desktopでは使えません。

`leapmux doctor`は「no local daemon running」と出力することがあります。LeapMux Desktopを使っている場合や、Hubが別のコンピューターで動作している場合、これは正常です。

## LeapMux Desktop {#leapmux-desktop}

以下の確認は、アプリを実行しているコンピューターで行ってください。すべての対処方法は、「[LeapMux Desktopの問題を解決する](/docs/troubleshooting/desktop-app/)」に記載されています。

| 症状 | 最初に確認すること |
| --- | --- |
| [アプリが開かない](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | macOSとLinuxでは、ターミナルからアプリを起動し、出力を読んでください。 |
| [**Connect**をクリックできず、フルディスクアクセスを求められる](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | 「システム設定」→「プライバシーとセキュリティ」→「フルディスクアクセス」（System Settings → Privacy & Security → Full Disk Access）を開いてください。LeapMux Desktopがオンになっていますか。 |
| [「the data directory is in use by another instance」](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [「cannot reach Hub」](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | 同じアドレスをWebブラウザーで開いてください。 |
| [アプリが意図しないHubで開く](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | サインインページで、「Hub:」の後のアドレスを読んでください。 |
| [Linuxでトレイアイコンが表示されない](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | **Preferences → Desktop**で、**Tray icon**の下のメッセージを読んでください。 |
| [自分のターミナルで`leapmux`が見つからない](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | macOSでは、**Preferences → Developer Tools**の**Terminal**列を見てください。このコンピューターのスイッチがオンになっていますか。 |

## エージェントとターミナル {#agents-and-terminals}

すべての対処方法は、「[エージェントとターミナルの問題を解決する](/docs/troubleshooting/agents-and-terminals/)」に記載されています。

| 症状 | 最初に確認すること | 確認する場所 |
| --- | --- | --- |
| [エージェントがランチャーに表示されない](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | サインイン済みの任意のコンピューター |
| [エージェントが起動しない](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | 同じエージェントをターミナルタブで起動し、エラーを読んでください。 | エージェントのマシン |
| [ZCodeへの最初のメッセージが失敗する](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | ZCodeのデスクトップアプリを開いてください。そこでサインインしていますか。 | エージェントのマシン |
| [コマンドまたはAPIキーが、ターミナルでは使えるのにエージェントでは使えない](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | そのコマンドを、LeapMuxの新しいターミナルタブで実行してください。 | エージェントのマシン |
| [タブが見当たらない](/docs/workspace/tabs/#a-tab-is-gone) | タブバーの矢印メニューを開いてください。**Reopen Closed Tab**をクリックできますか。 | アプリ |
| [ターミナルに入力できず、「Press Enter to restart」と表示される](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | シェルが終了しています。メッセージの上の行を読んでください。 | アプリ |
| [使いたいシェルがランチャーに表示されない](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | サインイン済みの任意のコンピューター |
| [`leapmux`で「no Hub selected」と表示される](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | エラーが表示されたタブまたはターミナル |
| [「This Worker cannot run a browser」](/docs/self-hosting/worker-browser/) | タブで、このメッセージの下に表示される理由を読んでください。 | アプリ |

## マシンとネットワーク {#machines-and-network}

すべての対処方法は、「[マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/)」に記載されています。

マシンがオフラインの場合は、次の順序で確認してください。`https://hub.example.com`は、使用しているHubのアドレスに置き換えてください。

1. サインイン済みの任意のコンピューターで`leapmux worker list`を実行すると、Hubが認識しているマシンを確認できます。
2. 該当するマシンで`leapmux daemon worker status`を実行すると、Workerが動作しているかどうか、登録されているかどうかを確認できます。
3. 該当するマシンで`leapmux daemon worker logs -n 100`を実行すると、接続できない理由を確認できます。
4. 該当するマシンで`curl -sI https://hub.example.com/`を実行すると、Hubがそもそも応答するかどうかを確認できます。

SSHで追加したマシンの場合は、2番目と3番目の確認の代わりに、サインイン済みのコンピューターで`leapmux ssh list`を実行してください。その後、「[マシンにSSHで接続できない](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)」を参照してください。

| 症状 | 最初に確認すること | 確認する場所 |
| --- | --- | --- |
| [Hubが登録キーを拒否する](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | 管理者のコンピューター |
| [「Worker public key changed」](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | メッセージが表示されたコンピューター |
| [「SSH host key changed」](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>`を実行すると、古い鍵が表示されます。 | SSH接続を開くコンピューター |
| [マシンに「Connection interrupted」と表示される](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | このコンピューターがスリープしたり、ネットワークが切り替わったりしませんでしたか。 | アプリ |
| [マシンのログにHTTP 401または403が記録される](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | 該当するマシン |
| [ページは読み込まれるが、ターミナルが空のままになる](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | サーバー |
| [プロキシの背後で何度もサインインを求められる](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | 管理者のコンピューター |
| [すべてのセッションにプロキシのアドレスが表示される](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | **Preferences → Administration → Network Access**で、信頼済みプロキシを確認してください。 | アプリ（管理者として） |

## サインインとデータ {#sign-in-and-data}

すべての対処方法は、「[サインインとデータの問題を解決する](/docs/troubleshooting/auth-and-data/)」に記載されています。

| 症状 | 最初に確認すること | 確認する場所 |
| --- | --- | --- |
| [Hubがパスワードを拒否する](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | 管理者のコンピューター |
| [最初の管理者を作成するよう求められる](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | 新しいHubですか。新しくない場合、Hubは空のデータディレクトリで起動しています。 | サーバー |
| [サインインページに**Sign Up**のリンクがない](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | 管理者のコンピューター |
| [パスキーを使えない](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Hubのアドレスは、HTTPSで、IPアドレスではなくホスト名を使っていますか。 | アプリ |
| [ブラウザーに自分のパスキーが表示されない](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | パスキーがあるのは、このデバイスですか。それとも、別のデバイスですか。 | ブラウザー |
| [サインインプロバイダーでのサインインに失敗する、またはボタンがない](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | 管理者のコンピューター |
| [コマンドまたはアプリで`permission_denied`が表示される](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | コマンドを実行するコンピューター |
| [アプリで`invalid_grant`が表示される](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | サインイン済みの任意のコンピューター |
| [再起動後にワークスペースがなくなった](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`、またはボリュームを確認する場合は`docker inspect <container>` | サーバー |
| [バックアップを復元した後、Hubが起動しない](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | サーバー |
| [ブラウザーまたはアプリのローカルストレージが破損している](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | **Menu → Troubleshooting…**\ を開き、ローカルストレージをリセットしてください。 | アプリ |

## サービスとコンテナー {#services-and-containers}

以下の確認は、サービスまたはコンテナーが動作しているコンピューターで行ってください。`<mode>`は、`solo`、`hub`、`worker`、`dev`のいずれかです。すべての対処方法は、「[サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/)」に記載されています。

| 症状 | 最初に確認すること |
| --- | --- |
| [「Startup wait expired」](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [「Shutdown could not be confirmed.」](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [コンピューターの再起動後やクラッシュ後に、LeapMuxが動作していない](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [Windowsのパスワードを変更した後、サービスが起動しない](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [「the data directory … belongs to …」](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [ポート4327が使用中](/docs/troubleshooting/services-and-containers/#address-already-in-use) | macOSとLinuxでは`sudo lsof -nP -iTCP:4327`、Windowsでは`netstat -ano` |
| [別のコンピューターまたはスマートフォンからLeapMuxを開けない](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status`でアドレスを確認できます。`127.0.0.1`を含むアドレスは、同じコンピューターでだけ使えます。 |
| [コンテナーがすぐに停止する、またはデータを書き込めない](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## アーティファクト {#artifacts}

すべての対処方法は、「[アーティファクトの問題を解決する](/docs/troubleshooting/artifacts/)」に記載されています。

| 症状 | 最初に確認すること | 確認する場所 |
| --- | --- | --- |
| [エージェントがアーティファクトを公開できない](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | 同じマシンのターミナルタブ |
| [CSVまたはTSVの表にエラーが表示される](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | メッセージに含まれるレコード番号を読んでください。 | アプリ |
| [「Cannot open the artifact link」](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | リンクを作成したアカウントでサインインしていますか。 | アプリ |
| [HTMLプレビューが静的な表示のままになる](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | プレビューの上のメッセージを読んでください。 | アプリ |

## エージェントに原因の調査を依頼する {#ask-an-agent-to-find-the-cause}

これらの確認は、LeapMuxのエージェントに任せることもできます。問題が起きているマシンでエージェントを起動し、次のプロンプトを送信してください。最後の行に、問題の内容を書いてください。

{{< copy-prompt label="コーディングエージェントにLeapMuxの診断を依頼する" >}}
https://leapmux.dev/docs/troubleshooting/index.md を読み、LeapMuxが期待どおりに動作しない理由を調べてください。読み取り専用のコマンドだけを実行し、何も変更しないでください。原因、その根拠、対処方法を教えてください。問題の内容は次のとおりです:
{{< /copy-prompt >}}

## ログを確認する {#find-the-logs}

| 動作するもの | ログの確認方法 |
| --- | --- |
| LeapMux Desktop | **Menu**ボタン（☰）をクリックし、**About LeapMux Desktop…**\ を選択して、**Open Log Folder**をクリックしてください。[アプリが開かない場合](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)は、フォルダーを自分で開いてください。 |
| `leapmux up` | `leapmux daemon solo logs` |
| Worker | `leapmux daemon worker logs` |
| Hub | `leapmux daemon hub logs` |
| コンテナー | `docker logs <container>` |

コマンドは、その要素が動作しているコンピューターで実行してください。表示する行を増やすには`-n 500`を、新しい行を随時表示するには`-f`を追加してください。`leapmux up`、Worker、Hubのログファイルは、`~/.local/state/leapmux/<mode>/logs/`にあります。Windowsでは`%LOCALAPPDATA%\leapmux\state\<mode>\logs`にあります。

バックグラウンドサービスのログを読んでも問題の原因がわからない場合は、より詳しい情報をLeapMuxに記録させてください。その場合、Workerのログにはチャットの本文とファイルの内容も含まれるため、ログを公開しないでください。次の手順の`<mode>`は、`solo`、`hub`、`worker`のいずれかです。

1. そのコンピューターのエージェントとターミナルの作業が終わるまで待ちます。手順3の再起動で、これらは停止するためです。Hubを再起動しても、エージェントは停止しません。
2. [設定ファイル](/docs/self-hosting/configuration/#set-a-startup-option)の`~/.config/leapmux/<mode>/<mode>.yaml`に、`log_level: debug`という行を追加します。ファイルが存在しない場合は、作成します。
3. `leapmux daemon <mode> restart`を実行します。
4. 問題が起きたときと同じ操作を行い、もう一度ログを読みます。
5. 追加した行を削除し、もう一度再起動します。そうしないと、LeapMuxはデバッグログを書き込み続けます。

## 問題を報告する {#report-a-problem}

次の情報を添えて、[GitHubでissueを作成](https://github.com/leapmux/leapmux/issues)してください。

1. 行ったこと、期待した結果、実際に起きたこと。メッセージは、表示されたとおりにコピーしてください。
2. バージョン。`leapmux version`を実行するか、**Menu**ボタン（☰）をクリックして**About LeapMux Desktop…**\ を選択してください。Webブラウザーでは**About…**\ を選択してください。
3. オペレーティングシステムと、LeapMuxの実行方法（LeapMux Desktop、`leapmux up`、コンテナー、自分のHubのいずれか）。
4. 問題が起きた時刻のログ。

issueは誰でも読めるため、パスワード、トークン、非公開のパスを必ず先に取り除いてください。
