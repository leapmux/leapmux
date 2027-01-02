---
title: "Workerのブラウザー対応"
description: "ブラウザータブを使えるようにマシンを準備する方法です。Workerが実行するブラウザー、各プラットフォームとコンテナーで必要なもの、ページの接続先、設定できる制限を説明します。"
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

[ブラウザータブ](/docs/workspace/browser/)を使うには、Workerにブラウザーが必要です。最初のブラウザータブを開いたときにWorkerがブラウザーをダウンロードするため、macOSとWindows（x64）では、準備は必要ありません。Linuxでは、ブラウザーにシステムライブラリも必要です。コンテナーには、ブラウザーを含むイメージが必要です。このページでは、そのようなマシンを準備する方法、ページから接続できる範囲、制限の設定方法を説明します。

## 実行されるブラウザー {#which-browser-runs}

Workerは、次のいずれかのブラウザーを実行します。

1. `--browser-executable <path>`で設定したブラウザー。
2. 設定していない場合は、特定の1つのバージョンのChrome for Testing。Workerはこれをダウンロードし（約200 MB）、既知のSHA-256チェックサムと照合して、`~/.cache/leapmux/browser/chrome/`に保存します。Windowsでは、ディレクトリは`%LOCALAPPDATA%\leapmux\cache\browser\chrome`です。

Workerがインストール済みのChrome、Chromium、Edgeを自動的に選ぶことはありません。Chrome for Testingは独立したアプリケーションなので、組織がChromeに設定したポリシーは適用されません。

## マシンを準備する {#prepare-the-machine}

| プラットフォーム | 必要な作業 |
| --- | --- |
| macOSと、x64のWindows | なし |
| DebianとUbuntu（x64またはarm64） | 以下の手順に従ってください。 |
| Fedoraなど、glibcを使うほかのLinux | ディストリビューションのChromiumパッケージの依存関係をインストールしてください。 |
| Alpine Linux | `apk add chromium`を実行してから、`--browser-executable /usr/bin/chromium`を設定してください。 |
| コンテナー | `-browser`イメージを使ってください（「[コンテナー](#containers)」を参照）。 |
| そのほかのプラットフォーム | ChromiumまたはChromeをインストールしてから、`--browser-executable <path>`を設定してください。 |

DebianとUbuntuでは、Workerを実行するアカウントで、Workerのマシン上のターミナルを開いてください。次のコマンドを実行すると、Chrome for Testingをダウンロードし、不足しているライブラリをインストールして、サンドボックスをセットアップします。最後にブラウザーが起動するかどうかを確認します。

```sh
leapmux daemon worker browser setup
```

ブラウザータブにセットアップ用のコマンドが表示されたら、Workerで実行するには**Run in Terminal**を、自分で実行するには**Copy**をクリックしてください。ターミナルはタブの横のフローティングウィンドウに開き、コマンドが終了するとタブが自動的に再チェックを行います。スマートフォンではターミナルが同じタイルに開き、タブに戻ったときに再チェックが行われます。

**Yes**と答える前に、システムへの変更内容を確認してください。承認しなかった場合や、ターミナルを使わずに実行した場合は、自分で実行するコマンドが表示されます。セットアップをもう一度実行して結果を確認してください。確認に成功すると、ブラウザーのバージョンが表示されます。

`browser install --dir <path>`を使った場合は、`browser setup --dir`にも同じディレクトリを指定してください。`--browser-executable`には、セットアップ時に表示された実行ファイルのパスを指定してください。`--dir`を指定しない場合、明示的に設定したブラウザーがあれば、セットアップ時にはそのブラウザーを置き換えずに動作を確認します。

### Ubuntu 23.10以降のサンドボックス {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntuでは、Chromeのサンドボックスに必要なユーザー名前空間の使用が制限されることがあります。この制限があるシステムでは、LeapMux Desktopの`.deb`パッケージがデフォルトのAppArmorプロファイルをインストールします。ほかの方法でインストールした場合や、独自のキャッシュを使う場合は、Workerのマシンで`leapmux daemon worker browser setup`を実行してください。

このプロファイルは、Chrome for Testingに加えて、LeapMuxのブラウザーディレクトリ内でパスが条件に一致するほかのすべてのプログラムにも、ユーザー名前空間の作成を許可します。プロファイルを削除するコマンドと、`.deb`パッケージを削除したときの動作については、「[Ubuntuでのブラウザータブ](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu)」を参照してください。

### ブラウザーを実行するほかの方法 {#other-ways-to-run-the-browser}

**まず、インストール済みのGoogle ChromeまたはChromiumを使ってください。** この方法では、サンドボックスを有効にしたまま使えます。LeapMuxでは、特定のバージョンのChrome for Testingで動作を確認しています。インストール済みのバージョンは、これと異なる場合があります。LeapMuxにはChromeまたはChromiumが必要なため、Firefoxは使えません。snap版のChromiumでは動作を確認していません。

1. Workerのマシンで実行ファイルを探します。Ubuntu 24.04と26.04では、パッケージからインストールしたGoogle Chromeをおすすめします。LeapMuxのAppArmorプロファイルがなくてもサンドボックスが動作します。
2. 次の表にある設定ファイルに、実行ファイルのパスを追加します。たとえば、`browser_executable: /opt/google/chrome/chrome`と指定します。
3. 表の手順に従って再起動し、ブラウザータブをもう一度開きます。

**サンドボックスを使わない場合**

{{< callout type="warning" >}}
サンドボックスがないと、有害なページがブラウザーのバグを利用して、Workerのアカウントでコマンドを実行できてしまいます。その結果、そのアカウントのコードと認証情報を読み取られるおそれがあります。サンドボックスを無効にするのは、コンテナー内か、サンドボックスが動作しない環境に限ってください。
{{< /callout >}}

構成に応じて、次の表の設定ファイルに`browser_no_sandbox: true`を追加してください。コンテナーの場合は、代わりに環境変数を使ってください。

| 構成 | 設定ファイルまたは環境変数 | 再起動の方法 |
| --- | --- | --- |
| Workerのサービス | `~/.config/leapmux/worker/worker.yaml` | `leapmux daemon worker restart`を実行します。 |
| `leapmux up`で起動したSoloモードのサービス | `~/.config/leapmux/solo/solo.yaml` | `leapmux daemon solo restart`を実行します。 |
| SoloモードのLeapMux Desktop | `~/.config/leapmux/solo/solo.yaml` | トレイまたはメニューバーのアイコンから**Quit LeapMux**を選択し、LeapMux Desktopをもう一度開きます。ウィンドウを閉じるだけでは、Workerが動作し続けることがあります。 |
| コンテナー | Workerの場合は`LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true`、Soloモードの場合は`LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` | 新しい環境変数を指定してコンテナーを作り直します。 |

Windowsでは、`~/.config`を`%APPDATA%`に置き換えてください。独自のパスを使う場合は、「[設定](/docs/self-hosting/configuration/)」を参照してください。

サービスの場合は、設定ファイルを変更せずに、`leapmux daemon worker restart --browser-no-sandbox`または`leapmux daemon solo restart --browser-no-sandbox`を実行することもできます。サービスはこのフラグを保存します。フラグは設定ファイルよりも優先されます。サンドボックスを再び有効にするには、`--browser-no-sandbox=false`を指定して再起動してください。

DistributedモードのLeapMux Desktopで動作するローカルのWorkerでは、どちらの設定も使えません。Ubuntuでは、このマシンで`leapmux daemon worker browser setup`を実行し、ブラウザータブに戻ってください。

### コンテナー {#containers}

タグの末尾が`-browser`のLeapMuxイメージを使ってください。このイメージには、ブラウザーと必要なライブラリに加えて、中国語、日本語、韓国語、絵文字のフォントが含まれています。デフォルトのコンテナーではブラウザーのサンドボックスを使えないため、このイメージではサンドボックスを無効にしています。その場合、有害なページが、コンテナー内のすべてのものにアクセスできてしまいます。「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。

独自のイメージでは、ブラウザーをインストールし、`--browser-no-sandbox`を指定してWorkerを実行してください。

## オプションを設定する {#set-an-option}

各オプションは、`leapmux daemon worker start`のフラグ、設定ファイルのキー、または環境変数として設定します。その後、Workerを再起動してください。Soloモードに組み込まれているWorkerは、同じキーを`solo.yaml`から読み取ります。すべての形式とデフォルト値の一覧は、「[設定リファレンス](/docs/self-hosting/configuration-reference/)」にあります。

| 目的 | オプション |
| --- | --- |
| このWorkerでブラウザータブを無効にする | `--browser-enabled=false` |
| ブラウザーのダウンロードを禁止する | `--browser-download=false` |
| 別のブラウザーを実行する | `--browser-executable <path>` |
| 使われていないブラウザーを、15分より長く動作させておく | `--browser-idle-timeout 4h` |
| ブラウザータブの上限（16個）を増やす、または減らす | `--browser-max-sessions 32` |
| このMacで、ブラウザーのウィンドウを一切使えないようにする | `--browser-window off` |

Distributedモードでは、LeapMux Desktopがユーザーのコンピューターで実行するWorkerは、デフォルト値を使います。このWorkerには、ブラウザーのオプションはありません。

## ページから接続できる範囲 {#what-a-page-can-reach}

各接続はWorkerから始まるため、ページから接続できる範囲は、Workerから接続できる範囲と同じです。

- **許可:** Workerの`localhost`、Workerのプライベートネットワーク、インターネット。
- **拒否:** リンクローカルアドレス（クラウドプロバイダーのメタデータアドレス`169.254.169.254`を含む）、これらのメタデータサービスの名前、マルチキャストアドレス。

そのため、ページは、サインインを必要としない内部サービスを開けます。Workerは、エージェントとそのページが、接続できるものをすべて利用しても問題のないネットワークに配置してください。

各ブラウザータブには、さらに3つの規則が適用されます。

- **ホスト名が指すアドレスの種類は固定されます。** 公開アドレスを指していたホスト名が、後で`localhost`またはプライベートネットワークを指すようになった場合、Workerは接続を拒否します。これにより、DNSリバインディングと呼ばれる攻撃を防ぎます。
- **UDPは使いません。** ブラウザーは、QUICも、WebRTCのUDP接続も使いません。
- **ブラウザーが独自に通信することはありません。** Chrome for TestingがGoogleに対して自動的に行うリクエストを、Workerが無効にします。

### HTTPプロキシを使う環境 {#behind-an-http-proxy}

ブラウザーは、Workerの環境変数`HTTPS_PROXY`または`HTTP_PROXY`に設定されたプロキシを使います。`localhost`とWorker自身のアドレスを除く、すべてのホストへの接続でプロキシを使います。プライベートネットワークのホストに直接接続するには、`NO_PROXY`にそのホストを列挙してください。

各ホスト名のアドレスを調べるのは、Workerではなくプロキシです。Workerはこれらのアドレスを確認できないため、ページから接続させてはならないホストを拒否するように、プロキシを設定してください。

### 別のWorkerのネットワーク {#the-network-of-another-worker}

ユーザーは、あるWorkerでブラウザーを実行し、その接続には自分の別のWorkerを使うこともできます。この場合、接続に使うWorkerが、このセクションの規則を適用します。そのWorkerにブラウザーは必要ありません。そのWorkerで`--browser-enabled=false`を設定しても、この使い方を防ぐことはできません。これを防ぐには、そのWorkerで[ほかのWorkerからのアクセスをオフ](/docs/self-hosting/managing-workers/#refuse-your-other-workers)にしてください。

## ブラウザーが使うリソース {#what-a-browser-uses}

1つの共有ブラウザーが、Workerのすべての一時的なブラウザータブに対応します。使用中の永続プロファイルごとに、Workerのデータディレクトリ配下の専用`--user-data-dir`を使って独立したChromiumプロセスが動作します。ブラウザープロセスは、ユーザーがタブを開くと起動し、使用中のタブがない状態が15分続くと停止します。目安として、16個のタブで約1.3 GBのメモリを使います。

- **タブの数:** Workerが許可するブラウザータブは16個です。タブは、Workerの起動後に最初に使われてから閉じられるまで、ブラウザーが停止している間も数に含まれます。
- **永続プロファイル:** プロファイルのディレクトリはWorkerのデータディレクトリ配下に置かれ、ブラウザーのアイドル停止、クラッシュ、Workerの再起動の後も残ります。LeapMuxがプロファイルのディレクトリを削除するのは、そのプロファイルを削除した場合だけです。永続プロファイルを使うタブでも、ネットワーク、アップロード、ページ移動、操作権の交代に関する保護は、一時的なタブとまったく同じです。
- **録画:** 1つのWorkerのすべての録画が使う容量は、最大500 MBです。この上限は変更できません。
- **タブのファイル:** タブのダウンロードファイルと録画は、再起動後も含めて、タブを閉じるまでWorkerのデータディレクトリに残ります。

クラッシュした場合、ブラウザーは、誰かがタブを使ったときにだけ再び起動します。

## Macでのブラウザーのウィンドウ {#the-browser-window-on-a-mac}

macOSでは、マシンのディスプレイ上のウィンドウにページを表示できます。`--browser-window`には、3つの値があります。

- `auto`（デフォルト）は、LeapMux Desktopと、SoloモードおよびDevモードで、ウィンドウを使えるようにします。スタンドアロンのWorkerでは使えません。
- `on`は、どのWorkerでもウィンドウを使えるようにします。
- `off`は、ウィンドウを一切使えないようにします。

LinuxとWindowsでは、どの値を設定しても、ブラウザーのウィンドウはありません。SSHでだけ接続するMacなど、デスクトップにログインしていないMacでは、ブラウザーはウィンドウなしで動作します。

## 問題が起きた場合 {#if-something-goes-wrong}

ブラウザータブに、**This Worker cannot run a browser**というメッセージと、その理由が表示されます。よくある理由は次のとおりです。

- **「Chrome for Testing needs libraries that this system lacks」:** タブに表示されたコマンドを実行するか、「[マシンを準備する](#prepare-the-machine)」の手順に従ってください。
- **AppArmorと`kernel.apparmor_restrict_unprivileged_userns=1`に関するメッセージ:** 「[Ubuntu 23.10以降のサンドボックス](#the-sandbox-on-ubuntu-2310-and-later)」を参照してください。
- **「The browser refuses to run as root with its sandbox」:** `root`以外のユーザーとしてWorkerを実行してください。
- **「No browser is installed」:** `leapmux daemon worker browser install`を実行するか、`--browser-executable`を設定してください。
- **New Browserボタンが無効になっている:** ボタンにポインターを合わせると、理由が表示されます。LeapMuxがこのボタンを無効にするのは、ブラウザーを実行できるオンラインのWorkerが1つもない場合だけです。

ブラウザータブに戻ると、自動的に再チェックが行われます。タブを開いたままにしていた場合は、**Check Again**をクリックしてください。

## 関連ページ {#related}

- [ブラウザータブ](/docs/workspace/browser/): ユーザーがブラウザータブを使う方法を説明しています。
- [エージェントにブラウザーを使わせる](/docs/cli/agent-browser/): エージェントが読み取れる内容と、実行できる操作を説明しています。
- [信頼モデル](/docs/security/trust-model/): マシン上のエージェントがアクセスできる範囲を説明しています。
