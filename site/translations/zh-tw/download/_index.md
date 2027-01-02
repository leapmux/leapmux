---
title: "下載 LeapMux"
description: "下載適用於 macOS、Windows 或 Linux 的 LeapMux Desktop，或使用安裝指令碼、Homebrew、壓縮檔或容器安裝 leapmux 命令。"
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## 使用壓縮檔安裝 {#install-from-an-archive}

每個壓縮檔都包含適用於一種系統的 `leapmux` 命令。適用於 Linux 與 Windows 的壓縮檔也包含電腦分頁所需的 `leapmux-computer-use`。請將這兩個程式放在同一個資料夾中。如果使用 Windows，或無法使用安裝指令碼，請使用壓縮檔。從上方的清單下載適用於您系統的檔案。在下列命令中，將 `<version>`、`<os>` 與 `<arch>` 替換為檔案名稱中的對應部分。

{{< tabs >}}
{{< tab name="macOS 與 Linux" selected=true >}}
1. 在下載資料夾中，將壓縮檔解壓縮，然後切換到解壓縮後的資料夾：

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. 啟動 LeapMux：

   ```sh
   ./leapmux up
   ```

3. 回答兩個問題。在第二個問題輸入 `y`，因為只按 Enter 鍵會取消啟動。
4. 在瀏覽器中開啟 `http://127.0.0.1:4327`，然後設定密碼。

LeapMux 每次都會從此資料夾啟動，因此請保留此資料夾。若要停止 LeapMux，請執行 `./leapmux down`。
{{< /tab >}}
{{< tab name="Windows" >}}
1. 在下載資料夾中，將壓縮檔解壓縮，然後切換到解壓縮後的資料夾：

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. 啟動 LeapMux：

   ```powershell
   .\leapmux.exe up
   ```

3. 回答兩個問題。在第二個問題輸入 `y`，因為只按 Enter 鍵會取消啟動。LeapMux 還會要求輸入您 Windows 帳號的密碼，因為 Windows 需要此密碼才能在背景啟動 LeapMux。
4. 在瀏覽器中開啟 `http://127.0.0.1:4327`，然後設定密碼。

LeapMux 每次都會從此資料夾啟動，因此請保留此資料夾。若要停止 LeapMux，請執行 `.\leapmux.exe down`。
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
在沒有瀏覽器的電腦上，您可以使用 GitHub CLI 下載壓縮檔。請先列出所有版本：

```sh
gh release list --repo leapmux/leapmux
```

然後下載其中一個版本的壓縮檔。請將 `<tag>` 替換為清單中的標籤：

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

如果是其他系統，請將比對模式（pattern）的結尾改為 `linux_arm64.tar.gz`、`darwin_arm64.tar.gz` 或 `windows_amd64.zip`。
{{< /tab >}}
{{< /tabs >}}

## 在容器中執行 {#run-in-a-container}

下列命令會在單一容器中執行 LeapMux，僅供這台電腦使用：

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

開啟 `http://127.0.0.1:4327`，然後建立管理員帳號。第一個開啟新安裝的 LeapMux 的人會取得此帳號，因此請先建立帳號，再允許其他電腦連線。

映像檔不包含程式開發代理程式，因此在您新增代理程式之前，LeapMux 會顯示「No agents available」（沒有可用的代理程式）。如需新增方式，以及更新、容器使用者與團隊伺服器的說明，請參閱[在容器中執行](/docs/self-hosting/containers/)。

## 後續步驟 {#next-steps}

- [快速入門](/docs/getting-started/quick-start/)：約 5 分鐘即可並排執行 2 個代理程式。
- [安裝 LeapMux](/docs/getting-started/installation/)：查看系統需求、首次啟動的步驟，以及更新與移除 LeapMux 的方式。
- [支援的代理程式](/agents/)：查看 {{< agent-provider-count >}} 種程式開發代理程式各自支援的功能。
