---
title: "LeapMux 다운로드"
description: "macOS, Windows, Linux용 LeapMux Desktop을 다운로드하거나, 설치 스크립트, Homebrew, 압축 파일, 컨테이너로 leapmux 명령을 설치하세요."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## 압축 파일로 설치하기 {#install-from-an-archive}

각 압축 파일에는 특정 시스템용 `leapmux` 명령이 들어 있습니다. Linux와 Windows용 압축 파일에는 컴퓨터 탭에 필요한 `leapmux-computer-use`도 들어 있습니다. 두 프로그램을 같은 폴더에 두세요. 압축 파일은 Windows를 사용하거나 설치 스크립트를 사용할 수 없을 때 이용하세요. 위의 목록에서 시스템에 맞는 파일을 다운로드하세요. 아래 명령에서 `<version>`, `<os>`, `<arch>`를 파일 이름의 해당 부분으로 바꾸세요.

{{< tabs >}}
{{< tab name="macOS와 Linux" selected=true >}}
1. 파일을 다운로드한 폴더에서 압축을 풀고, 압축을 푼 폴더로 이동하세요.

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. LeapMux를 시작하세요.

   ```sh
   ./leapmux up
   ```

3. 두 가지 질문에 답하세요. Enter만 누르면 시작이 취소되므로, 두 번째 질문에는 `y`를 입력하세요.
4. 브라우저에서 `http://127.0.0.1:4327`을 열고 비밀번호를 설정하세요.

LeapMux는 매번 이 폴더에서 시작되므로 폴더를 그대로 두세요. LeapMux를 중지하려면 `./leapmux down`을 실행하세요.
{{< /tab >}}
{{< tab name="Windows" >}}
1. 파일을 다운로드한 폴더에서 압축을 풀고, 압축을 푼 폴더로 이동하세요.

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. LeapMux를 시작하세요.

   ```powershell
   .\leapmux.exe up
   ```

3. 두 가지 질문에 답하세요. Enter만 누르면 시작이 취소되므로, 두 번째 질문에는 `y`를 입력하세요. LeapMux는 Windows 계정의 비밀번호도 묻습니다. Windows가 LeapMux를 백그라운드에서 시작하려면 이 비밀번호가 필요하기 때문입니다.
4. 브라우저에서 `http://127.0.0.1:4327`을 열고 비밀번호를 설정하세요.

LeapMux는 매번 이 폴더에서 시작되므로 폴더를 그대로 두세요. LeapMux를 중지하려면 `.\leapmux.exe down`을 실행하세요.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
브라우저가 없는 컴퓨터에서는 GitHub CLI로 압축 파일을 다운로드할 수 있습니다. 먼저 릴리스 목록을 확인하세요.

```sh
gh release list --repo leapmux/leapmux
```

그런 다음 원하는 릴리스의 압축 파일을 다운로드하세요. `<tag>`를 목록에 있는 태그로 바꾸세요.

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

다른 시스템에서는 패턴의 끝을 `linux_arm64.tar.gz`, `darwin_arm64.tar.gz`, `windows_amd64.zip` 중 하나로 바꾸세요.
{{< /tab >}}
{{< /tabs >}}

## 컨테이너에서 실행하기 {#run-in-a-container}

다음 명령은 이 컴퓨터에서만 접속할 수 있도록 LeapMux를 컨테이너 하나에서 실행합니다.

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

`http://127.0.0.1:4327`을 열고 관리자 계정을 만드세요. 새로 설치한 LeapMux를 처음 여는 사람이 이 계정을 갖게 되므로, 다른 컴퓨터의 접속을 허용하기 전에 만드세요.

이미지에는 코딩 에이전트가 들어 있지 않으므로, 에이전트를 추가할 때까지 LeapMux에 "No agents available"이 표시됩니다. 추가하는 방법은 [컨테이너에서 실행하기](/docs/self-hosting/containers/)에서 설명합니다. 업데이트, 컨테이너의 실행 사용자, 팀용 서버 구성도 함께 다룹니다.

## 다음 단계 {#next-steps}

- [빠른 시작](/docs/getting-started/quick-start/): 약 5분 만에 에이전트 두 개를 나란히 실행합니다.
- [LeapMux 설치하기](/docs/getting-started/installation/): 요구 사항, 처음 실행하는 방법, LeapMux를 업데이트하고 제거하는 방법을 알아봅니다.
- [지원하는 에이전트](/agents/): 코딩 에이전트 {{< agent-provider-count >}}종에서 각각 어떤 기능이 작동하는지 확인합니다.
