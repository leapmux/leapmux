---
title: "開発者ツールをセットアップする"
description: "leapmuxコマンド、シェルの補完、Agent Skillsを、アプリまたはleapmux setupで各マシンにインストールします。修復と削除の方法も説明します。"
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

開発者ツールとは、自分のターミナルで使う`leapmux`コマンドと、エージェントが使うAgent Skillsのことです。このページでは、これらをインストール、修復、削除する方法を説明します。LeapMuxは、マシン上のユーザーのOSアカウント用に、次のものをインストールします。

| スイッチ | インストールされるもの | 場所 |
| --- | --- | --- |
| **Terminal** | `leapmux`、`lmx`、およびBash、Zsh、Fish、PowerShell、Nushell、Elvish用の補完機能 | `~/.local/bin`（Windowsでは`%LOCALAPPDATA%\leapmux\data\bin`） |
| **Coding agents** | [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills`と、`~/.claude/skills`など、LeapMuxが見つけたエージェントのフォルダー |

macOSとLinuxでは、LeapMuxは両方のコマンドをシンボリックリンクとしてインストールします。`lmx`は同じフォルダーにある`leapmux`を指します。LeapMux DesktopとWorkerは、同じOSアカウントで動作する場合、この2つのリンクを共有します。両方が同じビルドを使っていれば、どちらを起動しても、シェルが実行する`leapmux`の実体は変わりません。

## アプリでインストールする {#install-them-in-the-app}

LeapMuxは、マシンが接続されるたびに、そのマシンの開発者ツールをチェックします。デフォルトでは、2つのスイッチの少なくとも一方がオフの場合や、ツールの修復が必要な場合にバナーが表示されます。ファイルが見つからない場合や、古いバージョンのままの場合も修復の対象です。オフラインのマシンや、LeapMuxが接続できないマシンはチェックしません。

**Review…**\ を選択すると、**Preferences → Developer Tools**に該当するマシンが表示されます。LeapMux Desktopに**Set Up**が表示された場合は、このボタンをクリックするだけで、使用中のコンピューターに不足しているツールをまとめて有効にできます。ツールを変更せずに[セットアップのリマインダーをオフにする](/docs/preferences/settings/#developer-tools)こともできます。

1. **Preferences → Developer Tools**を開きます。一覧には、Worker（エージェントを実行するマシン）が表示されます。LeapMux Desktopでは、使用中のコンピューターも表示されます。
2. マシンの**Terminal**、**Coding agents**、またはその両方をオンにします。マシンが複数ある場合は、**Turn On Terminal for All**と**Turn On Coding Agents for All**で、すべてのマシンをまとめてオンにできます。
3. そのマシンで新しいターミナルウィンドウを開き、`leapmux --version`を実行します。

{{< screenshot src="preferences-devtools" alt="Linuxマシンの行とWindowsマシンの行が1つずつあるDeveloper Toolsページ。各行にスイッチTerminalとCoding agentsがあり、Windowsの行に「1 issue」という表示とボタンFix (1)がある状態" caption="マシンごとに1つの行があります。スイッチがオンで、修復が必要なものがある場合に、ボタンFixが表示されます。" >}}

- **修復:** **Fix**は1つのスイッチを修復し、**Fix All**はすべてを修復します。ボタンの数字は、LeapMuxが置き換えるファイルの数です。LeapMuxは、先に各ファイルのコピーを保存します。コピーの一覧は**Changes**に表示されます。
- **更新:** LeapMux Desktopと各Workerは、起動時にそれぞれのマシンのツールを更新します。**Coding agents**がオンの場合は、LeapMuxが管理するスキルを更新しますが、ユーザーが編集したコピーはそのまま残します。後から別のエージェントをインストールした場合は、**Fix**をクリックすると、そのエージェントのフォルダーにスキルが追加されます。
- **削除:** スイッチをオフにします。LeapMuxは、自身がインストールしたファイルを削除しますが、ユーザーが変更したファイルは残します。
- **シェルの起動:** LeapMuxは、シェルの起動ファイルに1行を追加します。その行を確認するには、マシンの行を開き、**Show Startup Line**を選択します。この行を削除した場合、LeapMuxが再び追加するのは、**Add It Back**を選択したときだけです。Fishでは、行の代わりにファイルを追加します。

## シェルからインストールする {#install-them-from-a-shell}

`leapmux setup`は、このコマンドを実行したコンピューターで同じ処理を行います。何かを変更する前に、変更の計画を表示し、実行するかどうかを尋ねます。

```sh
leapmux setup
```

- どちらか一方だけをセットアップするには、`terminal`または`agents`を追加します。削除するには、`--off`を追加します。
- `--dry-run`は計画を表示するだけです。`--yes`は確認の質問を省略します。
- `--force`は、ユーザーが変更したファイルも置き換えます。その前にコピーを保存します。
- `leapmux setup status`は、オンになっているものと、修復が必要なものを表示します。

ほかのWorkerをセットアップするには、アプリのスイッチを使ってください。`leapmux setup --worker name:build-box`を使うとシェルからもセットアップできますが、`--scope "worker:setup"`を指定した別のサインインが必要です。このサインインは通常のサインインを置き換えるため、作業が終わったら`--scope`なしでもう一度サインインしてください。

すべてのフラグは、「[コマンドリファレンス](/docs/reference/commands/devtools/)」にあります。補完機能を自分で読み込むには、`leapmux completion <shell>`が出力するスクリプトを使ってください。

## 問題が起きた場合 {#if-something-goes-wrong}

- **Windowsで、スイッチTerminalに、別の`leapmux`プログラムがあると表示される:** LeapMuxは、自身がインストールしていないプログラムを置き換えません。そのプログラムを別の場所に移動し、スイッチをもう一度オンにしてください。
- **シェルが`leapmux`を見つけられない:** 新しいターミナルウィンドウを開いてください。それでも見つからない場合は、LeapMuxのターミナルタブで`leapmux setup status`を実行してください。

## 関連ページ {#related}

- [コマンドラインを使う](/docs/cli/cli-guide/): サインインし、最初のコマンドを実行します。
- [Agent Skills](/docs/cli/agent-skills/): エージェントがスキルを使ってできることを確認します。
