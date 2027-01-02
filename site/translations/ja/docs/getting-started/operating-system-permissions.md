---
title: "OS の権限"
description: "macOS、Linux、Windowsで、LeapMuxに必要なファイルとデスクトップへのアクセスを許可します。どのプログラムにどの権限が必要か、バックグラウンドサービスではどう設定するかを説明します。"
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

エージェントを実行するコンピューターで権限を付与してください。リモートのワークスペースを表示するだけのコンピューターには、ここで説明する権限はどれも必要ありません。

| OS | ファイル | Computer Useをオンにする場合 | バックグラウンドサービス |
| --- | --- | --- | --- |
| [macOS](#macos) | Workerを実行するプログラムにフルディスクアクセス（Full Disk Access）が必要です。 | LeapMux Computer Useに画面の収録とすべてのアプリの制御を許可します。 | システム起動時の自動起動を使う前に、LeapMux Serviceにファイルへのアクセスを許可してください。 |
| [Linux](#linux) | アカウントにファイルへのアクセス権が必要です。 | キーボードへのアクセスが必要なのは、X11の物理デスクトップだけです。 | ログイン時の自動起動では、自分のアカウントを使います。システム起動時の自動起動を設定するには、インストール時に`sudo`が必要です。 |
| [Windows](#windows) | 通常、追加の権限は必要ありません。 | ログイン中のデスクトップを使ってください。通常、追加の権限は必要ありません。 | ログイン時の自動起動では、自分のデスクトップを使います。システム起動時の自動起動にはパスワードが必要で、デスクトップは使えません。 |

Hub単体ではエージェントを実行しないため、エージェントのファイルや画面へのアクセス権は必要ありません。

## macOS {#macos}

アクセス権は、必要なプログラムにだけ付与してください。フルディスクアクセス（Full Disk Access）を許可すると、そのプログラムと、そこから起動したエージェントやシェルは、Mac上のどのフォルダーでも、保護されたファイルを読み取ったり変更したりできます。

- **Solo**を使う場合、またはDistributedモードでローカルのWorkerを使う場合は、**LeapMux Desktop**を選択してください。
- `leapmux`コマンドでWorkerをサービスとして実行する場合は、**LeapMux Service**を選択してください。両方のプログラムでエージェントを実行する場合は、それぞれに権限を付与する必要があります。
- デスクトップに関する2つの権限は任意です。これらの権限は、**LeapMux Computer Use**にだけ付与してください。操作権を持つエージェントは、システムの確認画面やパスワードの入力画面にも応答できます。

### よく似た2つのダイアログ {#two-similar-dialogs}

「フルディスクアクセス」（Full Disk Access）の名前は変わりません。macOS 27.3以降では、LeapMux Computer Useの「アクセシビリティ」（Accessibility）権限が「システムとアプリの保護の上書き」（System & App Protection Override）と表示されます。どちらの権限を付与しても、もう一方の権限は付与されません。

| 権限 | プログラム | 最初に選ぶ項目 | 最後にクリックするボタン |
| --- | --- | --- | --- |
| フルディスクアクセス（Full Disk Access） | LeapMux DesktopまたはLeapMux Service | 「システムの保護を回避」（**Bypass System Protections**） | 「フルディスクアクセスをオンにする」（**Turn On Full Disk Access**） |
| システムとアプリの保護の上書き（System & App Protection Override） | LeapMux Computer Use | 「システム保護を上書き」（**Override System Protections**） | 「システムとアプリの保護の上書きを許可」（**Allow System & App Protection Override**） |

警告の内容については、[Appleの説明](https://support.apple.com/en-us/149699)を参照してください。macOS 27.0～27.2では、制御に使う権限の名前は「デバイスの制御とデータへのアクセス」（Device Control and Data Access）です。それより前のバージョンでは、「アクセシビリティ」（Accessibility）を開いてください。組織が管理するMacでは、管理者がこれらの設定を制御できます。

### フルディスクアクセス（Full Disk Access） {#full-disk-access}

LeapMux Desktopで**Solo**をクリックしてください。スタート画面で権限を求められた場合は、**Open System Settings**をクリックしてください。サービスの場合は、コマンドが表示するパスを使ってください。どちらの場合も、「プライバシーとセキュリティ」（Privacy & Security）が開きます。

1. 「フルディスクアクセス」（**Full Disk Access**）を開き、**+**\ をクリックします。
2. 「アプリケーション」（Applications）で**LeapMux Desktop**を選択します。サービスの場合は、代わりに`⇧⌘G`を押し、コマンドが表示したパスを入力して`Return`を押します。**Add**をクリックします。
3. 「フォルダを選択」（**Choose Folders**）ではなく、「システムの保護を回避」（**Bypass System Protections**）をクリックします。

{{< screenshot src="settings-fda-choice" alt="Bypass System ProtectionsとChoose Foldersが表示されたファイルアクセスのダイアログ" >}}

4. 3つの警告をすべて読みます。下にスクロールするとすべて表示されます。各警告の横にある**OK**をクリックしてから、「フルディスクアクセスをオンにする」（**Turn On Full Disk Access**）をクリックします。

{{< screenshot src="settings-fda-warnings" alt="フルディスクアクセスをオンにする前に表示される3つの警告" >}}

Macのパスワードを入力して`Return`を押してください。macOSからアプリをいつ終了するかを尋ねられた場合は、**Quit Later**をクリックしてください。スイッチがオンになっていることを確認してください。

{{< screenshot src="settings-fda-granted" alt="LeapMux Desktopのフルディスクアクセスがオンになった画面" >}}

「フォルダを選択」（**Choose Folders**）をクリックした場合は、「ファイルとフォルダ」（Files & Folders）で「完了」（**Done**）をクリックしてください。**Back**を1回クリックして「フルディスクアクセス」（Full Disk Access）に戻ってください。**+**\ をクリックし、プログラムをもう一度追加してください。

スタート画面では、**Launch**をクリックする前に**Computer Use**をオンにすることもできます。起動時にLeapMux Desktopが1回再起動します。**Quit Now**をクリックした場合は、LeapMux Desktopをもう一度開いてください。フルディスクアクセス（Full Disk Access）を許可してあれば、**Solo**がそのまま起動します。

DistributedモードでローカルのWorkerを使う場合は、ファイルへのアクセスを許可した後にLeapMux Desktopを終了し、もう一度開いてください。

### Computer Use {#computer-use}

macOS用のどちらのパッケージにも、LeapMux Computer Useが含まれています。コマンドだけを使う場合は、サービスのセットアップ中に表示される案内に従ってComputer Useをオンにしてください。ローカルのターミナルで「[Computer Useをオンにする](/docs/workspace/computer-setup/#turn-computer-use-on)」の手順を行うこともできます。

各Workerは、それぞれのパッケージに含まれるコンパニオンアプリを実行します。Workerはこのアプリをデータディレクトリにコピーします。同じデータディレクトリを使ってLeapMux Desktopとサービスを切り替えると、次に起動するWorkerが、そのWorkerのパッケージに合わせてコピーを更新します。どちらのコピーも「システム設定」（System Settings）では同じ項目を使います。

#### 画面を収録する {#record-the-screen}

1. macOSのダイアログで**Open System Settings**をクリックします。ダイアログが表示されない場合は、「プライバシーとセキュリティ」→「画面収録とシステムオーディオ録音」（**Privacy & Security → Screen & System Audio Recording**）を開きます。以前のバージョンでは「画面収録」（Screen Recording）と表示されます。

{{< screenshot src="settings-dialog" alt="LeapMux Computer Useが画面収録の許可を求めるダイアログ" >}}

2. **LeapMux Computer Use**をオンにします。macOSからパスワードを求められた場合は、Macのパスワードを入力して`Return`を押します。

3. macOSから確認を求められた場合は、**Quit & Reopen**を選択します。

macOSから画面への直接アクセスの許可を求められたら、**Allow**をクリックしてください。この権限を確認するために、LeapMux Computer Useは画面を1枚キャプチャし、すぐに破棄します。macOSはWorkerごとに1回、さらに約1か月後にもう一度、許可を求めることがあります。**Allow**をクリックするか、操作権を持つエージェントにクリックさせてください。

#### すべてのアプリを制御する {#control-all-apps}

1. 「プライバシーとセキュリティ」（Privacy & Security）で「システムとアプリの保護の上書き」（**System & App Protection Override**）を開きます。

2. **+**\ をクリックします。**Recently Requested**で**LeapMux Computer Use**を選択します。画面と光のマークが描かれたアイコンが目印です。ここにはLeapMux Desktopも表示されることがあります。

{{< screenshot src="settings-recent" alt="Recently Requestedに表示されたLeapMux Computer Use" >}}

3. 「アプリを選択」（**Choose Apps**）ではなく、「システム保護を上書き」（**Override System Protections**）をクリックします。アプリを個別に選択した場合は、LeapMux Computer Useを選択し、**−**\ をクリックします。手順2からやり直します。

{{< screenshot src="settings-choice" alt="すべてのアプリを制御するためにOverride System Protectionsを選択する画面" >}}

4. 5つの警告をすべて読みます。下にスクロールし、各警告の横にある**OK**をクリックします。
5. 「システムとアプリの保護の上書きを許可」（**Allow System & App Protection Override**）をクリックします。Macのパスワードを入力して`Return`を押します。

項目に**Control your entire Mac and all apps**と表示されていることを確認してください。Workerが動作している状態で`leapmux daemon worker computer check`を実行してください。`Physical mode: available`と表示されることを確認してください。

どちらかの一覧にLeapMux Computer Useが表示されない場合は、`leapmux daemon worker computer check`を実行してください。表示されたWorkerのデータディレクトリの末尾に`/LeapMux Computer Use.app`を追加してください。**+**\ をクリックし、メニューが表示された場合は**Choose App…**\ を選択してください。`⇧⌘G`を押し、パスを入力して`Return`を押してください。**Add**をクリックしてください。Soloモードでのデフォルトのパスは`~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`です。

## Linux {#linux}

Workerがデスクトップ、キーリング、音声を使う場合は、ログイン時の自動起動を選択してください。Fedoraでは、ログイン時とシステム起動時のどちらでも、Workerは追加の権限なしでホームフォルダー内のファイルにアクセスできます。システム起動時には、Workerはデスクトップセッションもユーザーバスも使えません。ログイン時にキーリングに接続しても、キーリングのロックは解除されません。

仮想デスクトップはSwayまたはXvfbを使います。物理キーボードへのアクセスは必要ありません。物理デスクトップを使う場合は、ログイン中のユーザーのX11セッションでWorkerを実行してください。操作中であることを示すインジケーターを表示するために、PangoとCairoをインストールしてください。LeapMuxはWaylandの物理デスクトップを制御できません。

LeapMux Computer Useは、[停止ショートカット](/docs/workspace/computer/#stop-control-at-the-machine)を検出するためにキーボードの入力を読み取ります。アカウントを`input`グループに追加すると、そのアカウントで動作するプログラムは、ほかのアプリケーションへのキー入力も読み取れるようになります。Workerがキーボードの入力を読み取れない場合に限り、Workerのアカウントをこのグループに追加するよう管理者に依頼してください。

ローカルで`leapmux daemon worker computer check`を実行し、自分のアカウント用のコマンドを確認してください。すべてのセッションからログアウトし、もう一度ログインしてください。システム起動時の自動起動を使う場合は、コンピューターを再起動してください。もう一度確認コマンドを実行し、`Physical mode: available`と表示されることを確認してください。動作中のWorkerがディスプレイを使えても、SSHシェルからは使えないことがあります。動作中のWorkerの結果を使ってください。

### Ubuntuでのブラウザータブ {#browser-tabs-on-ubuntu}

Chrome for Testingは、サンドボックスにAppArmorプロファイルを使います。このプロファイルは、LeapMuxのブラウザーディレクトリ内でパスが条件に一致するほかのすべてのプログラムにも、ユーザー名前空間の作成を許可します。このディレクトリへの書き込みを制限してください。

LeapMux Desktopの`.deb`パッケージは、デフォルトのプロファイルをインストールします。ほかの方法でインストールした場合は、Workerのアカウントで`leapmux daemon worker browser setup`を実行してください。`browser install --dir`を使った場合は、`browser setup --dir`にも同じディレクトリを指定してください。承認する前に、コマンドの内容を確認してください。承認しなかった場合や、ターミナルを使わずに実行した場合は、セットアップ時にコマンドが表示されます。

`.deb`パッケージを削除すると、共有のデフォルトプロファイルも削除されます。コマンドで先にプロファイルをインストールしていた場合も同じです。残っているWorkerが引き続きこのプロファイルを必要とする場合は、セットアップをもう一度実行してください。

プロファイルを削除すると、ブラウザーが起動しなくなることがあります。この例外を削除するには、次のコマンドを順番に実行してください。独自のディレクトリを使う場合は、両方のコマンドのパスを、セットアップ時に表示されたパスに置き換えてください。

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

ほかの要件については、「[Workerのブラウザー対応](/docs/self-hosting/worker-browser/)」を参照してください。

### システム起動時のSELinux {#selinux-at-boot}

Fedoraでは、グラフィカルセッションがあれば、ログイン時にホームフォルダーからサービスを起動できます。システム起動時の自動起動が必要で、サービスの起動が`203/EXEC`で失敗する場合は、SELinuxの監査ログを確認してください。SELinuxがホームフォルダーからの実行をブロックした場合は、信頼できるコピーをホームフォルダーの外にインストールしてください。

どちらの方法でも、`/usr/local/bin/leapmux`を置き換えます。コマンドを実行する前に、コピー元とコピー先を確認してください。

インストールスクリプトを使う場合は、インストール時も更新時も同じコマンドを使ってください。

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Homebrewを使う場合は、アップグレードのたびに次のコマンドでコピーしてください。

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

`enable`、`start`、`restart`には、同じオプションを指定して`/usr/local/bin/leapmux`を使ってください。

## Windows {#windows}

Computer Useを使う場合は、ログイン中のデスクトップセッションでWorkerが動作するように、ログイン時の自動起動を選択してください。Soloモードでは`leapmux up --startup=login`を実行してください。登録済みのWorkerでは`leapmux daemon worker start --startup=login`を実行してください。ログイン時の自動起動には、アカウントのパスワードも管理者の承認も必要ありません。

ログイン中のセッションでLeapMux Desktopを開くことも、Workerをフォアグラウンドで実行することもできます。フォアグラウンドで実行する場合は、ターミナルを開いたままにしてください。

- Soloモードでは、`leapmux daemon solo run`を実行してください。
- 登録済みのWorkerでは、`leapmux daemon worker run`を実行してください。

{{< callout type="warning" >}}
システム起動時の自動起動を承認すると、Windowsは選択したアカウントに「サービスとしてログオン」（**Log on as a service**）の権利を付与します。サービスを削除した後も、この権利はアカウントに残ります。

ほかの人のためにシステム起動時の自動起動を承認すると、Windowsはセットアップ中に、その人のLeapMuxをすべての管理者権限で実行します。その人と、その人が使うLeapMuxの両方を信頼できる場合に限り、リクエストを承認してください。
{{< /callout >}}

無人で作業を実行する場合は、システム起動時の自動起動を選択してください。アカウントのパスワードと管理者の承認が必要です。Windowsサービスはセッション0で動作します。セッション0には、対話型のデスクトップがありません。権限を変更しても使えるようにはなりません。

Windowsセキュリティが書き込みをブロックした場合は、「保護の履歴」で、保護されたフォルダーへのアクセスをブロックした記録（**Protection history → Protected folder access blocked**）を開いてください。**App or process blocked**を確認してください。信頼できるプログラムだけを許可してください。**Actions → Allow on device**を選択し、確認してください。LeapMuxを許可しても、エージェントが実行する別のプログラムは許可されません。

Hubがこのコンピューターの外からの接続を受け付ける場合、Windowsセキュリティがネットワークへのアクセス許可を求めることがあります。ローカルで使う場合は、**Cancel**をクリックしてください。リモートで使う場合は、「Show more」でプログラムとネットワークを確認してください。必要なネットワークだけを許可してください。
