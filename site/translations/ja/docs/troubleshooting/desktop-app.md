---
title: "LeapMux Desktopの問題を解決する"
description: "Connectが無効のままになる、スタート画面にエラーが表示される、ウィンドウを閉じるとエージェントが停止する、leapmuxコマンドがない場合の対処方法を説明します。"
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

このページでは、LeapMux Desktopが起動しない場合、接続できない場合、エージェントが停止してしまう場合の対処方法を説明します。すべての確認は、問題が起きているコンピューターで行います。

**スタート画面**は、LeapMux Desktopの最初の画面です。**Solo**と**Distributed**のカードがあります。

## スタート画面でフルディスクアクセスを求められる（macOS） {#the-start-screen-asks-for-full-disk-access-macos}

スタート画面に**Full Disk Access required**（フルディスクアクセスが必要です）というカードが表示され、**Connect**をクリックできません。

Soloモードでは、LeapMux DesktopがこのMacでエージェントを実行し、ホームディレクトリのフォルダーを表示します。LeapMux Desktopにアクセスを許可するまで、macOSはこれらのフォルダーの一部をブロックします。

1. カードの**Open System Settings**をクリックします。フルディスクアクセスのページが開きます。
2. 一覧で**LeapMux Desktop**をオンにします。
3. LeapMux Desktopに戻ります。少し待つと自動的に再起動し、**Connect**が使えるようになります。

**Distributed**では、エージェントがほかのマシンで動作するため、このアクセス権は必要ありません。ただし、**Run local Worker on this device**を有効にした場合は、このMacでもエージェントを実行するため、アクセス権が必要です。アクセス権がない場合は、**Preferences → Desktop**に、**Open Settings**ボタンを含む警告が表示されます。アクセスを許可した後、LeapMux Desktopを終了し、もう一度開いてください。

## スタート画面に「the data directory is in use by another instance」と表示される {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

このコンピューターで、LeapMuxがすでに動作しています。通常は、`leapmux up`で起動したことが原因です。SoloモードのLeapMux Desktopは`leapmux up`と同じデータを使うため、同時に実行できるのはどちらか一方だけです。

動作中のインスタンスを確認するには、ターミナルで次のコマンドを入力してください。

```sh
leapmux daemon solo status
```

次に、どちらかを選んでください。

- **動作中のインスタンスを使い続ける:** スタート画面で**Distributed**を選択し、`http://127.0.0.1:4327`を入力して、**Connect**をクリックし、サインインしてください。このアドレスは、Webブラウザーでも開けます。どちらでも、同じワークスペースが表示されます。
- **LeapMux Desktopを使う:** この方法では、動作中のインスタンスのエージェントとターミナルが停止します。次の2つのコマンドを実行してから、もう一度**Connect**をクリックしてください。

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  2つ目のコマンドは、バックグラウンドサービスを削除します。このコマンドを実行しないと、ログイン時またはコンピューターの起動時にサービスが再び起動し、このエラーがもう一度表示されます。

`leapmux daemon solo status`で動作中のインスタンスが表示されない場合、または`leapmux`コマンドを一度もインストールしていない場合は、以前に起動したLeapMux Desktopの一部が、まだ動作しています。コンピューターを再起動してください。

## スタート画面に「cannot reach Hub」と表示される {#the-start-screen-says-cannot-reach-hub}

**Distributed**に入力したアドレスで、LeapMux DesktopがHubを見つけられませんでした。

1. このコンピューターのWebブラウザーで、同じアドレスを開きます。
2. ブラウザーにLeapMuxのページが表示されない場合は、Hubが動作していないか、ネットワークからHubに接続できません。VPNを確認し、Hubを運用している人に問い合わせます。
3. ブラウザーにページが表示される場合は、2つのアドレスを比較します。先頭の部分を省略すると、LeapMux Desktopは`https://`を使用します。HTTPSを使わないHubの場合は、`http://192.168.1.20:4327`のような完全なアドレスを入力します。

## アプリが意図しないモードまたはHubで開く {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

LeapMux Desktopは、起動すると前回の選択先に接続します。選び直すには、**Menu**ボタン（☰）をクリックし、**Switch Mode…**\ を選択してください。Hubのサインインページが表示されている場合は、ページの下部にある**Switch Mode…**\ をクリックしてください。スタート画面が表示されます。

モードを切り替えると、LeapMux Desktopがこのコンピューターで実行しているエージェントとターミナルは停止します。作業中のものがある場合、LeapMuxは先に確認を求めます。

## ウィンドウを閉じたらエージェントが停止した {#my-agents-stopped-when-i-closed-the-window}

ウィンドウを閉じるとLeapMux Desktopが終了し、LeapMux Desktopが実行しているエージェントも一緒に停止します。これを防ぐには、次の手順に従ってください。

1. **Preferences → Desktop**を開きます。
2. macOSでは**Menu bar icon**を、WindowsとLinuxでは**Tray icon**をオンにします。

これ以降は、ウィンドウを閉じても非表示になるだけです。もう一度表示するには、アイコンのメニューから**Show LeapMux**を選択してください。

会話は失われていません。LeapMux Desktopを開き、エージェントのタブを選択してください。中断したターンを、LeapMuxが再実行することはありません。コンポーザー（チャットのメッセージ入力欄）の上に**Resume**が表示されている場合は、クリックしてください。その後、「中断したところから続けてください」のようなメッセージを送信してください。スリープやログアウトなど、ほかのすべてのケースについては、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

## Linuxでトレイアイコンが表示されない {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop**の**Tray icon**の下に、「LeapMux could not create a tray icon on this desktop」と表示されます。このようなアイコンを表示するためのライブラリが、システムにありません。

1. ライブラリをインストールします。DebianとUbuntuでは、`sudo apt install libayatana-appindicator3-1`を実行します。
2. **Preferences → Desktop**で、**Tray icon**をオフにし、もう一度オンにします。

アイコンが表示されるまでは、ウィンドウを閉じるとLeapMux Desktopが終了します。

## ランチャーに「No agents available」と表示される {#the-launcher-shows-no-agents-available}

ランチャーは、タブを開くためのフォームです。LeapMux Desktopは、エージェントをインストールしません。このコンピューターで、ユーザーのシェルから実行できるエージェントを見つけます。Windowsでは、このシェルはPowerShellです。そのため、WSLにだけインストールしたエージェントは見つかりません。

LeapMuxでターミナルタブを開き、`claude`などのコマンドで、そこからエージェントを起動してください。起動できた場合は、ランチャーのエージェントメニューで**Refresh Agents and Models**をクリックしてください。シェルがコマンドを見つけられない場合は、「[エージェントとターミナルの問題を解決する](/docs/troubleshooting/agents-and-terminals/)」を参照してください。

## ターミナルに`leapmux`が見つからないと表示される {#a-terminal-says-that-leapmux-is-not-found}

このセクションでは、LeapMuxの外にある自分のターミナルについて説明します。対処方法は、LeapMux Desktopをインストールした方法によって異なります。

- **macOS:** **Preferences → Developer Tools**を開いてください。このコンピューターの行で、**Terminal**列のスイッチをオンにしてください。その後、新しいターミナルウィンドウを開いてください。
- **Windowsと、Linuxの`.deb`パッケージ:** インストーラーがコマンドを追加します。新しいターミナルウィンドウを開いてください。
- **Linuxの`.AppImage`ファイル:** このファイルにはコマンドが含まれていないため、LeapMuxのターミナルタブでもコマンドを使えません。別途、[`leapmux`コマンドをインストール](/docs/getting-started/installation/#install-the-leapmux-command)してください。

## LeapMux Desktopが開かない {#leapmux-desktop-does-not-open}

ターミナルからアプリを起動してください。macOSとLinuxでは、アプリのエラーがターミナルに出力されます。

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

`.AppImage`ファイルの場合は、ファイル自体を実行してください。`fusermount`が見つからないと出力された場合は、オプション`--appimage-extract-and-run`を追加してください。

出力に``version `GLIBC_2.39' not found``が含まれている場合は、システムが古すぎるため、LeapMux Desktopは動作しません。対応しているシステムと、古いシステムで代わりに使用できるものについては、「[LeapMuxをインストールする](/docs/getting-started/installation/#install-leapmux-desktop)」を参照してください。
{{< /tab >}}
{{< tab name="Windows" >}}
Windowsでは、アプリはターミナルに何も出力しません。代わりに、[ログファイル](#where-the-log-of-leapmux-desktop-is)を読んでください。次に、[インストーラー](/download/#windows)をもう一度実行してください。アプリにはMicrosoft Edge WebView2が必要です。インストールされていない場合は、インストーラーが追加します。
{{< /tab >}}
{{< /tabs >}}

出力と[ログファイル](#where-the-log-of-leapmux-desktop-is)を、[報告](/docs/troubleshooting/#report-a-problem)に添えてください。

## LeapMux Desktopのログの場所 {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktopは、起動するたびに1つのログファイルを作成します。Soloモードでは、アプリの中で動作するHubとWorkerのメッセージも、このファイルに記録されます。

フォルダーを開くには、**Menu**ボタン（☰）をクリックし、**About LeapMux Desktop…**\ を選択して、**Open Log Folder**をクリックしてください。ダイアログには、現在のファイルのパスも表示されます。スタート画面では、エラーの下に同じパスとボタンが表示されます。

アプリが開かない場合は、フォルダーを自分で開いてください。

| システム | フォルダー |
| --- | --- |
| macOSとLinux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

ファイルを名前順に並べると、最も新しいファイルが最後になります。LeapMux Desktopは、現在の起動分と、直前10回の起動分のファイルを保持します。1回の起動につき、名前が`.log`、`.log.1`、`.log.2`で終わるファイルに、合わせて約12 MiBを残します。3つの中で最も新しいファイルは`.log`です。

LeapMuxが、パスワード、トークン、チャットの本文をこのファイルに書き込むことはありません。ただし、フォルダーとブランチの名前、Hubとトンネルのアドレスは含まれます。エージェントとGitのエラーメッセージも含まれます。ほかのプログラムが書き込む内容を、LeapMuxは確認できません。ファイルを誰かに送る前に、内容を読んでください。

### ウィンドウのメッセージ {#messages-of-the-window}

チャットの描画中に起きたエラーなど、ウィンドウ自体のメッセージは、ログファイルに含まれません。これらのメッセージは、アプリの動作中に限り、Webインスペクターで確認できます。

1. **Menu**ボタン（☰）をクリックし、**Open Web Inspector**を選択します。`⌥⌘I` / `Ctrl+Alt+I`を押して開くこともできます。
2. インスペクターの**Console**タブを選択します。
3. より詳しい情報が必要な場合は、**Preferences → Advanced**で**Debug logging**をオンにします。
4. 問題が起きる操作をもう一度行い、メッセージをコピーします。

LeapMux Desktopではなく`leapmux up`でLeapMuxを実行している場合は、`leapmux daemon solo logs`を実行すると、ログが出力されます。
