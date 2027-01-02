---
title: "LeapMuxをダウンロード"
description: "macOS、Windows、Linux用のLeapMux Desktopをダウンロードします。leapmuxコマンドは、インストールスクリプト、Homebrew、アーカイブファイル、またはコンテナーでインストールできます。"
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## アーカイブファイルからインストールする {#install-from-an-archive}

アーカイブファイルには、特定のシステム用の`leapmux`コマンドが入っています。LinuxとWindows用のアーカイブファイルには、コンピュータータブに必要な`leapmux-computer-use`も入っています。2つのプログラムは、同じフォルダーに置いてください。アーカイブファイルは、Windowsの場合、またはインストールスクリプトを使えない場合に使用してください。上の一覧から、使用しているシステム用のファイルをダウンロードしてください。以下のコマンドの`<version>`、`<os>`、`<arch>`は、ファイル名の対応する部分に置き換えてください。

{{< tabs >}}
{{< tab name="macOSとLinux" selected=true >}}
1. ダウンロード先のフォルダーでアーカイブファイルを展開し、展開されたフォルダーに移動します。

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. LeapMuxを起動します。

   ```sh
   ./leapmux up
   ```

3. 2つの質問に答えます。2つ目の質問では`y`を入力します。Enterキーだけを押すと、起動がキャンセルされます。
4. ブラウザーで`http://127.0.0.1:4327`を開き、パスワードを設定します。

LeapMuxは毎回このフォルダーから起動するため、フォルダーはそのまま残してください。LeapMuxを停止するには、`./leapmux down`を実行してください。
{{< /tab >}}
{{< tab name="Windows" >}}
1. ダウンロード先のフォルダーでアーカイブファイルを展開し、展開されたフォルダーに移動します。

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. LeapMuxを起動します。

   ```powershell
   .\leapmux.exe up
   ```

3. 2つの質問に答えます。2つ目の質問では`y`を入力します。Enterキーだけを押すと、起動がキャンセルされます。Windowsアカウントのパスワードも求められます。WindowsがLeapMuxをバックグラウンドで起動するときに、このパスワードが必要なためです。
4. ブラウザーで`http://127.0.0.1:4327`を開き、パスワードを設定します。

LeapMuxは毎回このフォルダーから起動するため、フォルダーはそのまま残してください。LeapMuxを停止するには、`.\leapmux.exe down`を実行してください。
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
ブラウザーのないコンピューターでは、GitHub CLIでアーカイブファイルをダウンロードできます。まず、リリースの一覧を表示してください。

```sh
gh release list --repo leapmux/leapmux
```

次に、目的のリリースのアーカイブファイルをダウンロードしてください。`<tag>`は、一覧にあるタグに置き換えてください。

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

別のシステムの場合は、パターンの末尾を`linux_arm64.tar.gz`、`darwin_arm64.tar.gz`、または`windows_amd64.zip`にしてください。
{{< /tab >}}
{{< /tabs >}}

## コンテナーで実行する {#run-in-a-container}

次のコマンドは、このコンピューターだけで使うLeapMuxを、1つのコンテナーで実行します。

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

`http://127.0.0.1:4327`を開き、管理者アカウントを作成してください。このアカウントは、新しくインストールしたLeapMuxを最初に開いた人のものになります。そのため、ほかのコンピューターからの接続を許可する前に作成してください。

イメージにはコーディングエージェントが含まれていないため、エージェントを追加するまで、LeapMuxには「No agents available」と表示されます。追加の方法、更新、コンテナーの実行ユーザー、チーム用のサーバーについては、「[コンテナーで実行する](/docs/self-hosting/containers/)」を参照してください。

## 次のステップ {#next-steps}

- [クイックスタート](/docs/getting-started/quick-start/): 約5分で、2つのエージェントを並べて実行します。
- [LeapMuxをインストールする](/docs/getting-started/installation/): 要件、初回の起動、LeapMuxの更新と削除の方法を確認します。
- [対応エージェント](/agents/): {{< agent-provider-count >}}種類のコーディングエージェントのそれぞれで使える機能を確認します。
