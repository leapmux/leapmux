---
title: "SSHのオプションとホスト鍵"
description: "LeapMuxで、SSHマシンのユーザー、ポート、鍵、フォルダー、トランスポート、プログラムの入手元を設定する方法と、LeapMuxが受け入れるSSHホスト鍵を説明します。"
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

このページでは、LeapMuxが[SSHで接続する](/docs/machines/ssh-hosts/)マシンのオプションと、ホスト鍵の規則を説明します。LeapMuxは`~/.ssh/config`を読み取るため、ほとんどのマシンではオプションを指定する必要がありません。

`ssh`は、1つのWorkerが実行します。このページでは、このWorkerをゲートウェイと呼びます。Soloモードでは、自分のコンピューターがゲートウェイです。ほかの構成については、「[sshを実行するマシンを選ぶ](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)」を参照してください。

## 詳細オプション {#advanced-options}

**Connect SSH Host**フォームで、**Advanced Options**をクリックします。保存済みのマシンのフォームを開くには、**Workers**セクションにあるマシンのメニューで**Edit SSH Host…**\ を選択します。空の欄には、`~/.ssh/config`の値が使われます。

| オプション | 機能 | デフォルト |
| --- | --- | --- |
| **User**、**Port**、**ProxyJump** | SSH設定の値を置き換えます。 | |
| **Identity file** | 使用する秘密鍵です。`~/.ssh`の中にある必要があります。 | |
| **Remote dir** | LeapMuxがマシンでプログラムとデータを保存する場所です。 | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [LeapMuxのプログラムをマシンに配置する方法](#binary-source)です。 | **Auto** |
| **Transport** | [マシンがHubに接続する方法](#transport)です。 | **Auto** |
| **Auto-connect when LeapMux starts** | LeapMuxが起動するたびに、マシンを接続します。 | オフ |
| **Forward local SSH agent** | マシンのプログラムがユーザーのSSH鍵を使えるようにします。信頼できるマシンでだけ使ってください。 | オフ |
| **Require non-interactive SSH only** | パスワードやパスフレーズの入力を一切求めません。 | オフ |

## トランスポート {#transport}

トランスポートとは、マシンとHub（メッセージを受け渡すLeapMuxの構成要素）の間の通信経路です。**Auto**は、常に**SSH bridge**を使います。

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| 通信の経路 | SSH接続を通る | マシンからHubへ直接 |
| マシンに必要な接続先 | なし | HubのHTTPまたはHTTPSアドレス |
| ゲートウェイの電源が切れているとき | マシンに接続できない | マシンに接続できる |
| **Disconnect SSH**を実行した後 | マシンはオフラインになる | マシンはオンラインのまま |

**Direct**は、サーバー上のHubを使っていて、マシンがそのHubのアドレスに接続でき、ゲートウェイの電源が切れている間もマシンに接続したい場合に選択してください。

### SoloモードでのDirect {#direct-in-solo-mode}

Soloモードでは、**Auto**のままにしてください。このモードではHubがユーザーのコンピューターで動作するため、このコンピューターの電源が切れている間は、マシンに接続できません。**Direct**を選択しても、この点は変わりません。

それでも**Direct**を使う場合は、先に、マシンから接続できるアドレスを自分のコンピューターに設定してください。

1. マシンから接続できる[ネットワークアドレスを追加](/docs/machines/phone-and-other-devices/)します。**All interfaces**ではなく、1つのアドレスを選択します。
2. `leapmux up`を使っている場合、または複数のアドレスを追加した場合は、**Preferences → Administration → General**を開きます。**Public base URL**に、`http://192.168.1.20:4327`のような、マシンが使うアドレスを設定します。

この手順を行わないと、マシンはアドレスを受け取れないか、`127.0.0.1`または`localhost`を含むアドレスを受け取ります。このようなアドレスは自分のコンピューターでしか機能しないため、マシンがオンラインになることはありません。

## プログラムの入手元 {#binary-source}

接続するマシンには、LeapMuxのプログラムが必要です。**Auto**は、次のうち、最初に使えるものを使います。

1. LeapMuxが以前マシンに配置した、同じバージョンのコピー
2. マシンにインストールされている、同じバージョンの`leapmux`コマンド
3. ゲートウェイのプログラム（両方のマシンのシステムが同じ場合）
4. リリースのダウンロード（マシン自体またはゲートウェイが実行）

ほかの選択肢では、プログラムの入手元が限定されます。

| 選択肢 | LeapMuxが使うもの |
| --- | --- |
| **Upload** | 以前配置したコピーです。コピーがない場合は、ゲートウェイがプログラムを送るため、マシンにインターネット接続は不要です。 |
| **Download** | 以前配置したコピーです。コピーがない場合は、マシン自体がリリースをダウンロードします。 |
| **Existing** | マシンにインストールされている`leapmux`コマンドだけです。ゲートウェイのLeapMuxと同じバージョンである必要があります。 |

[更新](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)した後は、**Binary source**を変更しても、LeapMuxはこのマシンで更新済みのプログラムを使い続けます。このプログラムを置き換えるには、LeapMuxの外のターミナルで`leapmux ssh update <host>`を実行してください。

## ホスト鍵 {#host-keys}

ホスト鍵は、サーバーが目的のマシンであることを証明します。LeapMuxが新しい鍵と変更された鍵をどう扱うかは、ゲートウェイのSSH設定にある`StrictHostKeyChecking`で決まります。

| 設定 | 新しい鍵 | 変更された鍵 |
| --- | --- | --- |
| `ask`または`yes`（何も設定していない場合を含む） | LeapMuxがユーザーに確認する | 拒否する |
| `accept-new` | 受け入れる | 拒否する |
| `no`または`off` | 受け入れる | 受け入れます。ただし、その場合、SSHはパスワード認証とエージェント転送を拒否します。 |

新しい鍵についてLeapMuxに確認を求められた場合は、受け入れる前に[フィンガープリントを比較](/docs/machines/ssh-hosts/#check-the-key-of-the-machine)してください。変更された鍵をLeapMuxが拒否した場合は、「[SSH host key changed（SSHホスト鍵が変更された場合）](/docs/machines/ssh-hosts/#ssh-host-key-changed)」の手順に従ってください。

## 関連ページ {#related}

- [SSHでマシンを追加する](/docs/machines/ssh-hosts/): マシンの接続、切断、更新を行います。
- [マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): SSH接続のエラーメッセージを調べます。
- [信頼モデル](/docs/security/trust-model/#machines-over-ssh): 侵害されたHubがゲートウェイを通じて実行できることを確認します。
- [SSHのコマンド](/docs/reference/commands/workers-and-events/#leapmux-ssh): これらのオプションに対応するフラグを調べます。
