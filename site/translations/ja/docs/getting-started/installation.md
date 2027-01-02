---
title: "LeapMuxをインストールする"
description: "LeapMux Desktopまたはleapmuxコマンドを、macOS、Windows、Linuxにインストールします。要件、初回の起動、更新、削除の方法を説明します。"
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

このページでは、LeapMuxをコンピューターにインストールするすべての方法を説明します。インストールしてすぐに最初のエージェントを起動するには、「[クイックスタート](/docs/getting-started/quick-start/)」の手順に従ってください。

- **LeapMux Desktop:** 専用のウィンドウで動作するアプリです。普段作業するコンピューターに適しています。
- **`leapmux`コマンド:** LeapMuxがバックグラウンドで動作し、Webブラウザーから操作します。サーバーや、アプリを開いていなくてもエージェントを動作させる必要があるコンピューターに適しています。

どちらも表示される画面は同じです。両者の比較については、「[構成を選ぶ](/docs/getting-started/choose-a-setup/)」を参照してください。

## 要件 {#requirements}

| システム | LeapMux Desktop | `leapmux`コマンド |
| --- | --- | --- |
| macOS（Appleシリコン） | 対応 | 対応 |
| macOS（Intel） | 非対応 | [ソースからのビルド](#other-ways-to-install)に限り対応 |
| Windows（x64） | 対応 | 対応 |
| Linux（x64またはARM64） | 対応 | 対応 |

次のものも必要です。

- 1つ以上の[対応コーディングエージェント](/agents/)。エージェントを実行するコンピューターにインストールし、サインインしておく必要があります。LeapMuxがエージェントをインストールすることはありません。Windowsでは、エージェントをWindows自体にインストールしてください。LeapMuxは、WSLにだけインストールしたエージェントを見つけられません。
- Git（エージェントごとに専用のworktreeを用意する場合）

## LeapMux Desktopをインストールする {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [`.dmg`ファイルをダウンロード](/download/#macos)して開きます。
2. **LeapMux Desktop**を「アプリケーション」（Applications）フォルダーにドラッグします。

[Homebrew](https://brew.sh/)を使う場合は、代わりに次のコマンドを実行します。

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [`.msi`ファイルをダウンロード](/download/#windows)します。
2. このインストーラーにはコード署名がありません。実行する前にファイルを確認するには、ダウンロード先のフォルダーでPowerShellを開き、SHA-256チェックサムを計算します。

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   `Hash`の下の値が、[ダウンロードページ](/download/#windows)のチェックサムと一致する必要があります。大文字と小文字の違いは関係ありません。
3. ファイルを実行します。管理者権限なしで、自分のアカウントにLeapMuxがインストールされます。発行元が不明であるという警告がWindowsに表示された場合は、「詳細情報」（More info）をクリックし、続けて「実行」（Run anyway）をクリックします。

インストーラーは、`leapmux`コマンドも`PATH`に追加します。
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktopには、システムのCライブラリであるglibcのバージョン2.39以降が必要です。Ubuntu 24.04以降とDebian 13以降は、この要件を満たしています。使用中のglibcのバージョンは、`ldd --version`で確認できます。glibcが2.39より古いシステムでは、代わりに[`leapmux`コマンドをインストール](#install-the-leapmux-command)し、WebブラウザーでLeapMuxを使用してください。このコマンドにglibcは必要ありません。

パッケージは2種類あり、[どちらもダウンロード](/download/#linux)できます。

- **`.deb`（DebianとUbuntu向け）:** このパッケージは、`leapmux`コマンドもインストールします。ダウンロード先のフォルダーで、次のコマンドを実行します。

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`（そのほかのディストリビューション向け）:** インストールせずに実行できる1つのファイルです。ダウンロード先のフォルダーで、次のコマンドを実行します。

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  `fusermount`が見つからないというエラーが表示された場合は、2つ目のコマンドに`--appimage-extract-and-run`オプションを追加します。

AppImageには`leapmux`コマンドが含まれていません。エージェントは動作しますが、ほかのエージェントを起動したり、メッセージを送ったりすることはできず、[Agent Skills](/docs/cli/agent-skills/)も動作しません。これらの機能を使うには、[`leapmux`コマンドもインストール](#install-the-leapmux-command)してください。
{{< /tab >}}
{{< /tabs >}}

## LeapMux Desktopを初めて開く {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="SoloとDistributedのカードがあるLeapMux Desktopのスタート画面" caption="スタート画面。Soloでは、すべてがこのコンピューターで動作します。" >}}

このコンピューターで起動するには、**Solo**をクリックしてください。macOSでアプリがアクセスを求めた場合は、**LeapMux Desktop**に[フルディスクアクセス（Full Disk Access）を許可](/docs/getting-started/operating-system-permissions/#full-disk-access)してください。**Computer Use**をオンにすることもできます。**Launch**をクリックすると、アプリが1回再起動します。

チームのHubを使うには、**Distributed**をクリックしてください。**Hub URL**を入力し、**Connect**をクリックしてください。選択を変更するには、**Back**をクリックするか、`Escape`を押してください。

LeapMuxは選択した内容を記憶します。後で変更するには、左上の**Menu**ボタンをクリックし、**Switch Mode…**\ を選択してください。

macOSでは、アプリは普段使うターミナル用の`leapmux`コマンドをインストールしません。このコマンドを追加するには、**Preferences → Developer Tools**を開き、**Terminal**スイッチをオンにしてください。これらのツールについては、「[開発者ツールをセットアップする](/docs/cli/developer-tools/)」を参照してください。

## `leapmux`コマンドをインストールする {#install-the-leapmux-command}

macOSとLinuxでは、インストールスクリプトがプログラムをダウンロードし、SHA-256チェックサムを検証して、`leapmux`とその短縮名`lmx`を`~/.local/bin`にインストールします。macOSでは、どちらのコマンドも、このフォルダーにある`LeapMux Service.app`内の実行ファイルを指します。更新時には、コマンドの実行ファイルがリンクに置き換わります。このアプリにはLeapMux Computer Useが含まれています。Linuxでは、インストーラーが両コマンドと同じフォルダーに`leapmux-computer-use`もインストールします。

{{< install-command kind="install-script" >}}

実行する前に、[スクリプトの内容を確認](/install.sh)できます。3つの変数で動作を変更できます。`curl … | LEAPMUX_CHANNEL=prerelease sh`のように、`sh`に対して設定してください。

- `LEAPMUX_INSTALL_DIR`は、プログラムを置く別のフォルダーを指定します。
- `LEAPMUX_CHANNEL`は、`stable`または`prerelease`を選択します。指定しない場合、スクリプトは最新の安定版をインストールします。安定版がまだない間は、最新のプレリリース版をインストールします。
- `LEAPMUX_VERSION`は、特定のリリースをインストールします。`1.2.3`のようなバージョン、または`prerelease-20261222-083440`のようなプレリリース版のタグを指定します。値は[リリースの一覧](https://github.com/leapmux/leapmux/releases)で確認してください。入手できるプレリリース版は、最新の3つだけです。この変数を`LEAPMUX_CHANNEL`と組み合わせないでください。

[Homebrew](https://brew.sh/)を使う場合は、代わりに次のコマンドを実行します。

{{< install-command kind="homebrew-cli" >}}

Windowsの場合、またはスクリプトを使わない場合は、[アーカイブファイル](/download/#install-from-an-archive)を使ってください。

インストールを確認します。

```sh
leapmux --version
```

次に、LeapMuxを起動し、2つの質問に答えます。

```sh
leapmux up
```

質問の内容と、ブラウザーで初めて開くときの操作については、「[クイックスタート](/docs/getting-started/quick-start/#install-and-open-leapmux)」を参照してください。複数の人が使うサーバーの場合は、「[構成を選ぶ](/docs/getting-started/choose-a-setup/#a-team)」に進んでください。

## 更新する {#update}

LeapMuxが自動的に更新されることはありません。更新すると、その時点で作業中のエージェントは停止します。ワークスペースと会話は、通常はそのまま残ります。

{{< callout type="warning" >}}
LeapMuxはプレリリース版のソフトウェアです。新しいバージョンが、古いバージョンのデータベースを読み取れないことがあります。会話を残しておきたい場合は、更新する前に、LeapMuxを終了するか`leapmux down`を実行し、`~/.local/share/leapmux/solo`フォルダーをコピーしてください。Windowsでは、`%LOCALAPPDATA%\leapmux\data\solo`フォルダーです。
{{< /callout >}}

- **LeapMux Desktop:** アプリを終了し、最新のインストーラーをダウンロードして、古いバージョンに上書きインストールします。Homebrewを使う場合は、`brew upgrade`を実行します。
- **`leapmux`コマンド:** インストールスクリプトをもう一度実行するか、`brew upgrade`を実行します。その時点ではまだ古いバージョンが動作しているため、続けてLeapMuxを再起動します。

  ```sh
  leapmux down
  leapmux up
  ```

サーバーの場合は、先に「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」をお読みください。バックアップ、マシンを更新する順序、古いバージョンに戻す方法を説明しています。

Homebrewの各パッケージは、1つのリリースチャンネルに属します。名前の末尾に`@prerelease`が付いたパッケージは、プレリリース版だけを受け取ります。安定版のチャンネルに切り替えるには、そのパッケージをアンインストールしてから、もう一方のパッケージをインストールしてください。

## 削除する {#remove}

1. LeapMuxが専用のフォルダー以外に保存したものを削除します。
   - **Developer Tools:** **Preferences → Developer Tools**で、**Terminal**と**Coding agents**をオフにします。
   - **Start at login:** LeapMux Desktopで**Preferences → Desktop**を開き、**Start at login**をオフにします。ほかのコンピューターでも同じアカウントを使っている場合は、先に設定の横にある**Override on This Device**を選択します。こうすると、ほかのコンピューターの設定は変わりません。
   - **保存されたSSHのパスワードとパスフレーズ:** macOSのキーチェーン（Keychain）など、オペレーティングシステムのパスワードストアで、`LeapMux SSH Credentials`の項目を削除します。
2. `leapmux up`を使っている場合は、LeapMuxを停止し、バックグラウンドサービスを削除します。

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. LeapMux Desktopを終了し、プログラムを削除します。
   - **macOS:** **LeapMux Desktop**をゴミ箱（Trash）に移動します。Computer Useをオンにした場合、各Workerのデータディレクトリに**LeapMux Computer Use**のコピーが残ります。そのコピーだけを削除するには、そこにある`LeapMux Computer Use.app`を削除します。SoloモードでのWorkerのデフォルトのディレクトリは`~/.local/share/leapmux/solo/worker`です。アクセス権を取り消すには、「システム設定」（System Settings）で[2つの権限](/docs/getting-started/operating-system-permissions/#computer-use)を両方ともオフにします。
   - **Windows:** Windowsの設定で**LeapMux Desktop**をアンインストールします。
   - **DebianとUbuntu:** `sudo apt remove leapmux-desktop`を実行します。
   - **`.AppImage`:** ファイルを削除します。
   - **インストールスクリプト:** `~/.local/bin`から`leapmux`と`lmx`を削除します。macOSでは`LeapMux Service.app`も削除します。Linuxでは`leapmux-computer-use`も削除します。
   - **Homebrew:** パッケージの名前を指定して`brew uninstall`を実行します。Macでは、一方のパッケージを削除しても、もう一方のパッケージと両者の共有データはそのまま残ります。
4. ワークスペース、会話、ログも削除するには、データフォルダーを削除します。この操作は元に戻せません。
   - **macOSとLinux:** `~/.config/leapmux`、`~/.local/share/leapmux`、`~/.local/state/leapmux`、`~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux`と`%LOCALAPPDATA%\leapmux`

   LeapMux Desktopのログだけを削除するには、`~/.local/state/leapmux`にある`desktop/logs`フォルダーを削除します。Windowsでは、`%LOCALAPPDATA%\leapmux\state`にあります。
5. LeapMux Desktopのウィンドウは、表示したメッセージとコードのコピーを保存しています。次のフォルダーも削除します。
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop`と`~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

LeapMuxをWebブラウザーで使っていた場合は、そのブラウザーで、LeapMuxのアドレスのサイトデータを消去してください。

LeapMuxが作成したworktreeは、通常のgit worktreeです。自分で削除するまで、ディスクに残ります。

## そのほかのインストール方法 {#other-ways-to-install}

- **コンテナー:** サーバー用のイメージについては、「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。イメージにはコーディングエージェントが含まれていないため、自分で追加する必要があります。
- **ソースからのビルド:** 必要なツールとビルドコマンドについては、[CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md)を参照してください。

## 問題が起きた場合 {#if-something-goes-wrong}

- **スタート画面から先に進めない、またはアプリが開かない:** 「[LeapMux Desktopの問題を解決する](/docs/troubleshooting/desktop-app/)」を参照してください。
- **ターミナルで`leapmux`が見つからない:** 新しいターミナルウィンドウを開いてください。それでも見つからない場合は、インストールスクリプトが表示したフォルダーを`PATH`に追加してください。
- **`leapmux up`が起動しない:** 「[サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/)」を参照してください。
