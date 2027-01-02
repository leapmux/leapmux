---
title: "Computer Useをセットアップする"
description: "コンパニオンアプリをインストールし、権限を付与して、WorkerのComputer Useをオンにします。自分とエージェントが、そのデスクトップをタブで開けるようになります。"
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

このページでは、Workerのマシンで[コンピュータータブ](/docs/workspace/computer/)を使うための準備を説明します。Workerを実行するマシンごとに1回だけセットアップしてください。

Computer Useは、すべてのWorkerでデフォルトでオフになっています。オンにする方法は、Workerのマシンでコマンドを実行するか、LeapMux Desktopで設定を変更するかの2つだけです。

## 必要なもの {#what-you-need}

Computer Useには、Workerのマシンで動作する2つ目のプログラム、**LeapMux Computer Use**が必要です。このコンパニオンアプリは、画面をキャプチャし、入力を行います。デスクトップアプリとコマンドのどちらのパッケージにも含まれています。コンテナーイメージには含まれていません。

- **macOS:** macOS 14以降と、LeapMux Computer Useの[2つの権限](/docs/getting-started/operating-system-permissions/#computer-use)が必要です。
- **Windows:** ログイン中のユーザーのデスクトップセッションでWorkerを実行してください。バックグラウンドでWorkerを実行する場合は、[ログイン時の自動起動](/docs/getting-started/operating-system-permissions/#windows)を使ってください。
- **Linux:** 隔離されたデスクトップを使うには、`sway`または`Xvfb`をインストールしてください。ログイン中のユーザーのデスクトップを使うには、X11セッションと、操作中であることを示すインジケーターを描画するためのPangoとCairoが必要です。[停止ショートカット](/docs/getting-started/operating-system-permissions/#linux)を使うには、キーボードの入力を読み取る権限が必要です。LeapMux Computer Useには、glibcのバージョン2.39以降が必要です。Ubuntu 24.04とDebian 13は、この要件を満たしています。

LeapMuxが高い権限を持つサービスをインストールすることはなく、別のユーザーのセッションに切り替えることもありません。

LeapMuxがSSH経由で起動するWorkerには、`leapmux`プログラムだけがインストールされます。LeapMux DesktopがないMacでComputer Useを使うには、[コマンドのパッケージ](/docs/getting-started/installation/#install-the-leapmux-command)を丸ごとインストールし、そのパッケージのWorkerを実行してください。Linuxでは、そのマシンにパッケージをインストールし、次のコマンドを実行してください。

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### macOSの権限 {#permissions-for-macos}

**LeapMux Computer Use**を使うには、[macOSでの設定手順](/docs/getting-started/operating-system-permissions/#computer-use)に従ってください。その後、Workerが動作している状態で`leapmux daemon worker computer check`を実行してください。

### Linux用のプログラム {#programs-for-linux}

これらのプログラムは、それぞれ1つの機能を追加します。プログラムがなくても、コンピュータータブのほかの部分は動作します。

| プログラム | デスクトップ | 機能 |
| --- | --- | --- |
| `wmctrl` | X11と`Xvfb` | ウィンドウの移動、サイズ変更、フォーカス、クローズ |
| `xclip` | X11と`Xvfb` | クリップボードの使用 |
| `parec` | X11 | デスクトップの音声の再生 |
| `wl-copy`、`wl-paste` | `sway` | クリップボードの使用 |
| `Xwayland` | `sway` | X11アプリケーションの実行 |
| `gtk-launch` | すべてのデスクトップ | インストール済みのアプリケーションの起動 |
| `dbus-daemon`と`at-spi2-core`パッケージ | `sway`と`Xvfb` | アプリケーションのボタンと入力欄の読み取り |

snapは、仮想デスクトップでは起動しません。UbuntuのFirefoxとChromiumはsnapです。そのため、仮想デスクトップで使うには、Google Chromeなど、別のブラウザーのパッケージをインストールしてください。

物理デスクトップでは、変数`QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`を設定してQtアプリケーションを起動してください。設定しない場合、エージェントがこれらのアプリケーションのボタンと入力欄を読み取れるのは、スクリーンリーダーが動作している間だけです。

## Computer Useをオンにする {#turn-computer-use-on}

Computer Useには2つのモードがあります。`observe`モードでは、自分とエージェントが、デスクトップの閲覧、スクリーンショットの撮影、デスクトップのテキストの読み取りを行えます。`control`モードでは、自分とエージェントがマウスとキーボードも使えます。

{{< callout type="warning" >}}
**`control`モードでは、デスクトップをエージェントに任せることになります。** 操作権を持つエージェントは、開いているすべてのアプリケーションを、ユーザーがサインインした状態のまま使えます。システムが表示する、パスワードや管理者権限の確認画面にも応答できます。ユーザーのパスワードを知っている場合は、画面のロックも解除できます。それを許容できるマシンでだけ、このモードを有効にしてください。
{{< /callout >}}

ランチャーまたはコンピュータータブで、コマンドの内容を確認してください。このWorkerで実行するには**Run in Terminal**を、自分で実行するには**Copy**をクリックしてください。ターミナルはページの横のフローティングウィンドウに開き、コマンドが終了するとページが自動的に再チェックを行います。スマートフォンではターミナルが同じタイルに開きます。

Workerのマシンのシェルでモードを選択するには、次のコマンドのいずれかを実行してください。

```bash
# デスクトップを閲覧し、操作する
leapmux daemon worker computer enable --mode control

# または、閲覧、スクリーンショット、テキストの読み取りだけを行う
leapmux daemon worker computer enable --mode observe
```

このコマンドは、このマシンで動作しているWorkerのポリシーを変更し、そのWorkerのデータディレクトリを表示します。複数のWorkerが動作している場合は、何も変更せずにそれらを一覧表示します。対象のWorkerの`--data-dir`を指定して、もう一度実行してください。

独自のデータディレクトリを使うWorkerが停止している場合、またはWorkerが別の`XDG_STATE_HOME`で動作している場合は、このページのすべての`leapmux daemon worker computer`コマンドに`--data-dir`を追加してください。このフラグがないと、コマンドが別のWorkerを変更する場合があります。

ポリシー、コンパニオンアプリ、不足しているものを確認するには、次のコマンドを実行してください。

```bash
leapmux daemon worker computer check
```

Workerが動作している場合、このコマンドは、Workerが報告する内容を表示します。動作していない場合は、このシェルから起動するWorkerが検出する内容を表示します。別の方法で起動するWorkerでは、結果が異なることがあります。

オンラインのWorkerの権限と映像エンコーダーを、任意のマシンから確認するには、次のコマンドを実行してください。

```bash
leapmux doctor --computer
```

これで、[コンピュータータブを開く](/docs/workspace/computer/#open-a-computer-tab)準備ができました。まだ不足しているものがある場合は、タブに表示されます。

{{< screenshot src="computer-setup-card" alt="コンピュータータブに表示されたmacOS Computer Use setupカード。LeapMux Computer Useはインストール済みで動作中、画面を記録する権限は付与済みで、すべてのアプリケーションを制御する権限には×印と、付与する手順の説明がある画面" caption="×印の付いた項目にそれぞれ対処してから、Check Againをクリックしてください。" >}}

## Computer Useをオフにする {#turn-computer-use-off}

次のコマンドは、このマシンで見つかったすべてのWorkerでComputer Useをオフにし、セッションをすぐに終了します。

```bash
leapmux daemon worker computer disable
```

`--data-dir`を指定すると、指定したWorkerだけを変更します。

macOSでは、Computer Useをオフにしても、WorkerのデータディレクトリにLeapMux Computer Useのコピーが残ります。「システム設定」（System Settings）で付与した権限も残ります。アクセス権を取り消すには、「システム設定」でこれらの権限をオフにしてください。

変更を受け付けないWorkerがある場合や、どのWorkerが動作しているかをコマンドが確認できない場合も、コマンドはほかのWorkerを変更します。その後、それぞれの問題を表示し、終了コード`1`で終了します。この場合、Computer Useがまだオンになっている可能性があります。変更に失敗したWorkerを再起動してください。コマンドの出力に表示されないWorkerについては、そのWorkerの`--data-dir`を指定して、コマンドをもう一度実行してください。

## LinuxのWorkerでの映像 {#video-on-a-linux-worker}

LeapMuxは、マシンのハードウェアエンコーダー（VA-APIまたはNVENC）を使います。マシンにハードウェアエンコーダーがない場合、Workerは、CiscoのOpenH264ライブラリの、固定されたバージョンをダウンロードします。代わりにJPEGを使い続けるには、ダウンロードを禁止してください。

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

ダウンロードをもう一度許可するには、`--allow-openh264-download=true`を使います。`--mode`を付けない場合、以前に選択したモードは変わりません。

## 関連ページ {#related}

- [コンピュータータブ](/docs/workspace/computer/): デスクトップを開き、操作を共有し、録画します。
- [自分のマシン（Worker）](/docs/machines/workers/): 別のマシンを追加します。
