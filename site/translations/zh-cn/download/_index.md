---
title: "下载 LeapMux"
description: "下载适用于 macOS、Windows 或 Linux 的 LeapMux Desktop，或者使用安装脚本、Homebrew、压缩包或容器安装 leapmux 命令。"
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## 使用压缩包安装 {#install-from-an-archive}

每个压缩包包含适用于一种系统的 `leapmux` 命令。适用于 Linux 和 Windows 的压缩包还包含电脑标签页所需的 `leapmux-computer-use`。请将这两个程序放在同一个文件夹中。请在 Windows 上使用压缩包，或者在无法使用安装脚本时使用。从上方的列表中下载适用于您的系统的文件。在以下命令中，将 `<version>`、`<os>` 和 `<arch>` 替换为文件名中的相应部分。

{{< tabs >}}
{{< tab name="macOS 和 Linux" selected=true >}}
1. 在下载文件所在的文件夹中，解压压缩包，然后进入解压后的文件夹：

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. 启动 LeapMux：

   ```sh
   ./leapmux up
   ```

3. 回答两个问题。对于第二个问题，输入 `y`，因为只按 Enter 键会取消启动。
4. 在浏览器中打开 `http://127.0.0.1:4327`，然后设置密码。

LeapMux 每次都从此文件夹启动，因此请保留该文件夹。如需停止 LeapMux，请运行 `./leapmux down`。
{{< /tab >}}
{{< tab name="Windows" >}}
1. 在下载文件所在的文件夹中，解压压缩包，然后进入解压后的文件夹：

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. 启动 LeapMux：

   ```powershell
   .\leapmux.exe up
   ```

3. 回答两个问题。对于第二个问题，输入 `y`，因为只按 Enter 键会取消启动。LeapMux 还会要求输入 Windows 账户的密码，因为 Windows 需要该密码才能在后台启动 LeapMux。
4. 在浏览器中打开 `http://127.0.0.1:4327`，然后设置密码。

LeapMux 每次都从此文件夹启动，因此请保留该文件夹。如需停止 LeapMux，请运行 `.\leapmux.exe down`。
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
在没有浏览器的电脑上，可以使用 GitHub CLI 下载压缩包。首先列出各个版本：

```sh
gh release list --repo leapmux/leapmux
```

然后下载某个版本的压缩包。将 `<tag>` 替换为列表中的一个标签：

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

对于其他系统，请将匹配模式的结尾改为 `linux_arm64.tar.gz`、`darwin_arm64.tar.gz` 或 `windows_amd64.zip`。
{{< /tab >}}
{{< /tabs >}}

## 在容器中运行 {#run-in-a-container}

以下命令在一个容器中运行 LeapMux，仅供这台电脑使用：

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

打开 `http://127.0.0.1:4327`，然后创建管理员账户。第一个打开新安装的 LeapMux 的人会获得此账户，因此请先创建该账户，再允许其他电脑连接。

镜像不包含编程智能体，因此在您添加智能体之前，LeapMux 会显示“No agents available”（没有可用的智能体）。[在容器中运行](/docs/self-hosting/containers/)介绍了添加方法，并涵盖更新、容器用户设置以及团队服务器等内容。

## 后续步骤 {#next-steps}

- [快速入门](/docs/getting-started/quick-start/)：大约 5 分钟即可让两个智能体并排运行起来。
- [安装 LeapMux](/docs/getting-started/installation/)：了解系统要求、首次启动，以及更新和卸载 LeapMux 的方法。
- [支持的智能体](/agents/)：了解 {{< agent-provider-count >}} 种编程智能体各自支持哪些功能。
