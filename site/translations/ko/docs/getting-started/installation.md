---
title: "LeapMux 설치하기"
description: "macOS, Windows, Linux에 LeapMux Desktop이나 leapmux 명령을 설치합니다. 요구 사항을 확인하고, 처음 열고, 업데이트하고, 제거하는 방법을 설명합니다."
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

이 페이지에서는 컴퓨터에 LeapMux를 설치하는 모든 방법을 다룹니다. 설치한 뒤 바로 첫 에이전트를 시작하려면 [빠른 시작](/docs/getting-started/quick-start/)을 따라 하세요.

- **LeapMux Desktop:** 자체 창이 있는 앱입니다. 평소 작업하는 컴퓨터에 적합합니다.
- **`leapmux` 명령:** LeapMux는 백그라운드에서 실행되고, 웹 브라우저에서 사용합니다. 서버나, 앱을 열어 두지 않아도 에이전트가 실행되어야 하는 컴퓨터에 적합합니다.

인터페이스는 둘 다 같습니다. 두 방식의 비교는 [구성 선택하기](/docs/getting-started/choose-a-setup/)를 참고하세요.

## 요구 사항 {#requirements}

| 시스템 | LeapMux Desktop | `leapmux` 명령 |
| --- | --- | --- |
| Apple Silicon 기반 macOS | 지원 | 지원 |
| Intel 기반 macOS | 지원하지 않음 | [소스에서 빌드](#other-ways-to-install)하는 경우에만 지원 |
| x64 기반 Windows | 지원 | 지원 |
| x64 또는 ARM64 기반 Linux | 지원 | 지원 |

다음도 필요합니다.

- [지원하는 코딩 에이전트](/agents/) 하나 이상. 에이전트를 실행할 컴퓨터에 설치되어 있고 로그인된 상태여야 합니다. LeapMux는 에이전트를 설치하지 않습니다. LeapMux는 WSL에만 있는 에이전트를 찾지 못하므로, Windows에서는 에이전트를 Windows 자체에 설치하세요.
- Git. 에이전트마다 워크트리를 따로 쓰려는 경우에 필요합니다.

## LeapMux Desktop 설치하기 {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [`.dmg` 파일을 다운로드](/download/#macos)하고 여세요.
2. **LeapMux Desktop**을 응용 프로그램(Applications) 폴더로 드래그하세요.

[Homebrew](https://brew.sh/)를 사용한다면 대신 다음 명령을 실행하세요.

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [`.msi` 파일을 다운로드](/download/#windows)하세요.
2. 설치 프로그램에는 코드 서명이 없습니다. 실행하기 전에 파일을 확인하려면 다운로드한 폴더에서 PowerShell을 열고 SHA-256 체크섬을 계산하세요.

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   `Hash` 아래의 값이 [다운로드 페이지](/download/#windows)의 체크섬과 같아야 합니다. 대소문자는 구분하지 않습니다.
3. 파일을 실행하세요. 관리자 권한 없이 현재 계정에 LeapMux를 설치합니다. Windows에서 알 수 없는 게시자라는 경고가 나오면 "추가 정보"(More info)를 클릭한 다음 "실행"(Run anyway)을 클릭하세요.

설치 프로그램은 `leapmux` 명령도 `PATH`에 추가합니다.
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop을 실행하려면 시스템의 C 라이브러리인 glibc 2.39 이상이 필요합니다. Ubuntu는 24.04부터, Debian은 13부터 이 조건을 충족합니다. 설치된 glibc 버전은 `ldd --version`으로 확인하세요. glibc가 2.39보다 오래된 시스템에서는 LeapMux Desktop 대신 [`leapmux` 명령을 설치하고](#install-the-leapmux-command), 웹 브라우저에서 LeapMux를 사용하세요. 이 명령에는 glibc가 필요하지 않습니다.

패키지는 두 가지이며, [둘 다 다운로드](/download/#linux)할 수 있습니다.

- **`.deb`(Debian, Ubuntu용):** 이 패키지는 `leapmux` 명령도 설치합니다. 다운로드한 폴더에서 다음 명령을 실행하세요.

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`(다른 배포판용):** 설치 없이 실행하는 단일 파일입니다. 다운로드한 폴더에서 다음 명령을 실행하세요.

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  AppImage가 `fusermount`를 찾지 못한다고 알리면 두 번째 명령에 `--appimage-extract-and-run` 옵션을 추가하세요.

AppImage에는 `leapmux` 명령이 들어 있지 않습니다. 에이전트는 작동하지만 다른 에이전트를 시작하거나 다른 에이전트에 메시지를 보낼 수 없으며, [Agent Skills](/docs/cli/agent-skills/)도 작동하지 않습니다. 이 기능을 사용하려면 [`leapmux` 명령도 설치하세요](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## LeapMux Desktop 처음 열기 {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="Solo 카드와 Distributed 카드가 있는 LeapMux Desktop의 시작 화면" caption="시작 화면입니다. Solo는 모든 것을 이 컴퓨터에서 실행합니다." >}}

이 컴퓨터에서 시작하려면 **Solo**를 클릭하세요. macOS에서 앱이 접근 권한을 요청하면 **LeapMux Desktop**에 [전체 디스크 접근 권한(Full Disk Access)을 부여하세요](/docs/getting-started/operating-system-permissions/#full-disk-access). **Computer Use**도 켤 수 있습니다. **Launch**를 클릭해 앱을 한 번 다시 시작하세요.

팀의 Hub를 사용하려면 **Distributed**를 클릭하세요. **Hub URL**을 입력하고 **Connect**를 클릭하세요. 선택을 바꾸려면 **Back**을 클릭하거나 `Escape`를 누르세요.

LeapMux는 선택한 내용을 기억합니다. 나중에 바꾸려면 왼쪽 위의 **Menu** 버튼을 클릭하고 **Switch Mode…**\ 를 선택하세요.

macOS에서는 앱이 평소 쓰는 터미널에 `leapmux` 명령을 설치하지 않습니다. 명령을 추가하려면 **Preferences → Developer Tools**를 열고 **Terminal** 스위치를 켜세요. 이 도구에 관한 설명은 [개발자 도구 설정하기](/docs/cli/developer-tools/)에 있습니다.

## `leapmux` 명령 설치하기 {#install-the-leapmux-command}

macOS와 Linux에서는 설치 스크립트가 프로그램을 다운로드하고, SHA-256 체크섬을 확인한 다음, `leapmux`와 짧은 이름인 `lmx`를 `~/.local/bin`에 설치합니다. macOS에서 두 명령은 이 폴더의 `LeapMux Service.app` 안에 있는 실행 파일을 가리킵니다. 기존 명령이 일반 실행 파일이면 업데이트할 때 링크로 바뀝니다. 이 앱에는 LeapMux Computer Use가 포함되어 있습니다. Linux에서는 설치 프로그램이 `leapmux-computer-use`를 두 명령과 같은 디렉터리에 설치합니다.

{{< install-command kind="install-script" >}}

실행하기 전에 [스크립트를 읽어 볼 수 있습니다](/install.sh). 변수 세 개로 스크립트의 동작을 바꿀 수 있습니다. `curl … | LEAPMUX_CHANNEL=prerelease sh`처럼 `sh`에 변수를 지정하세요.

- `LEAPMUX_INSTALL_DIR`: 프로그램을 설치할 다른 폴더를 지정합니다.
- `LEAPMUX_CHANNEL`: `stable` 또는 `prerelease`를 선택합니다. 지정하지 않으면 최신 안정 릴리스를 설치하고, 안정 릴리스가 없는 동안에는 최신 사전 릴리스를 설치합니다.
- `LEAPMUX_VERSION`: 특정 릴리스를 설치합니다. `1.2.3` 같은 버전이나 `prerelease-20261222-083440` 같은 사전 릴리스의 태그를 지정하세요. [릴리스 목록](https://github.com/leapmux/leapmux/releases)에서 찾을 수 있습니다. 사전 릴리스는 최신 세 개만 계속 제공됩니다. `LEAPMUX_CHANNEL`과 함께 사용하지 마세요.

[Homebrew](https://brew.sh/)를 사용한다면 대신 다음 명령을 실행하세요.

{{< install-command kind="homebrew-cli" >}}

Windows를 사용하거나 스크립트 없이 설치하려면 [압축 파일을 사용하세요](/download/#install-from-an-archive).

설치를 확인하세요.

```sh
leapmux --version
```

그런 다음 LeapMux를 시작하고 두 가지 질문에 답하세요.

```sh
leapmux up
```

질문의 내용과 브라우저에서 처음 접속하는 방법은 [빠른 시작](/docs/getting-started/quick-start/#install-and-open-leapmux)에서 설명합니다. 여러 사람이 사용하는 서버라면 [구성 선택하기](/docs/getting-started/choose-a-setup/#a-team)에서 이어서 진행하세요.

## 업데이트 {#update}

LeapMux는 자동으로 업데이트되지 않습니다. 업데이트하면 그 순간에 작업 중인 에이전트가 중지됩니다. 워크스페이스와 대화는 보통 그대로 남습니다.

{{< callout type="warning" >}}
LeapMux는 정식 출시 전 소프트웨어이므로, 새 버전이 이전 버전의 데이터베이스를 읽지 못할 수 있습니다. 대화를 보존해야 한다면 업데이트하기 전에 LeapMux를 종료하거나 `leapmux down`을 실행하고, `~/.local/share/leapmux/solo` 폴더를 복사해 두세요. Windows에서는 `%LOCALAPPDATA%\leapmux\data\solo` 폴더입니다.
{{< /callout >}}

- **LeapMux Desktop:** 앱을 종료하고 최신 설치 프로그램을 다운로드한 다음, 이전 버전에 덮어 설치하세요. Homebrew를 사용한다면 `brew upgrade`를 실행하세요.
- **`leapmux` 명령:** 설치 스크립트를 다시 실행하거나 `brew upgrade`를 실행하세요. 그래도 이전 버전이 계속 실행 중이므로 LeapMux를 다시 시작하세요.

  ```sh
  leapmux down
  leapmux up
  ```

서버라면 먼저 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)를 읽으세요. 백업, 컴퓨터를 업그레이드하는 순서, 이전 버전으로 되돌리는 방법을 설명합니다.

Homebrew 패키지는 릴리스 채널 하나에 속합니다. 접미사 `@prerelease`가 붙은 패키지는 사전 릴리스만 받습니다. 안정 채널로 바꾸려면 그 패키지를 먼저 제거한 다음 다른 패키지를 설치하세요.

## 제거 {#remove}

1. LeapMux가 자체 폴더 밖에 저장한 것을 제거하세요.
   - **Developer Tools:** **Preferences → Developer Tools**에서 **Terminal**과 **Coding agents**를 끄세요.
   - **Start at login:** LeapMux Desktop에서 **Preferences → Desktop**을 열고 **Start at login**을 끄세요. 다른 컴퓨터에서도 같은 계정을 사용한다면, 끄기 전에 설정 옆의 **Override on This Device**를 선택하세요. 그러면 다른 컴퓨터에서는 이 설정이 유지됩니다.
   - **저장된 SSH 비밀번호와 암호 문구(passphrase):** macOS 키체인(Keychain) 같은 운영체제의 비밀번호 저장소에서 `LeapMux SSH Credentials` 항목을 삭제하세요.
2. `leapmux up`을 사용한다면 LeapMux를 중지하고 백그라운드 서비스를 제거하세요.

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. LeapMux Desktop을 종료하고 프로그램을 제거하세요.
   - **macOS:** **LeapMux Desktop**을 휴지통(Trash)으로 옮기세요. Computer Use를 켰다면 각 Worker의 데이터 디렉터리에 **LeapMux Computer Use** 사본이 남습니다. 그 사본만 제거하려면 해당 디렉터리에서 `LeapMux Computer Use.app`을 삭제하세요. Solo 모드에서 Worker의 기본 디렉터리는 `~/.local/share/leapmux/solo/worker`입니다. 접근 권한을 회수하려면 시스템 설정(System Settings)에서 [두 권한](/docs/getting-started/operating-system-permissions/#computer-use)을 모두 끄세요.
   - **Windows:** Windows 설정에서 **LeapMux Desktop**을 제거하세요.
   - **Debian과 Ubuntu:** `sudo apt remove leapmux-desktop`을 실행하세요.
   - **`.AppImage`:** 파일을 삭제하세요.
   - **설치 스크립트:** `~/.local/bin`에서 `leapmux`와 `lmx`를 삭제하세요. macOS에서는 `LeapMux Service.app`도 제거하세요. Linux에서는 `leapmux-computer-use`도 삭제하세요.
   - **Homebrew:** 패키지 이름을 지정해 `brew uninstall`을 실행하세요. Mac용 패키지 하나를 제거해도 다른 패키지와 두 패키지가 공유하는 데이터는 그대로 남습니다.
4. 워크스페이스, 대화, 로그까지 삭제하려면 데이터 폴더를 삭제하세요. 이 단계는 되돌릴 수 없습니다.
   - **macOS와 Linux:** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux`, `~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux`, `%LOCALAPPDATA%\leapmux`

   LeapMux Desktop의 로그만 삭제하려면 `~/.local/state/leapmux`에 있는 `desktop/logs` 폴더를 삭제하세요. Windows에서는 `%LOCALAPPDATA%\leapmux\state`에 있습니다.
5. LeapMux Desktop의 창에는 이미 본 메시지와 코드의 사본이 저장됩니다. 다음 폴더도 삭제하세요.
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop`, `~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

웹 브라우저에서 LeapMux를 사용했다면 그 브라우저에서 LeapMux 주소의 사이트 데이터를 지우세요.

LeapMux가 만든 워크트리는 일반적인 git 워크트리입니다. 직접 삭제할 때까지 디스크에 남아 있습니다.

## 다른 설치 방법 {#other-ways-to-install}

- **컨테이너:** 서버용 이미지는 [컨테이너에서 실행하기](/docs/self-hosting/containers/)에서 소개합니다. 이미지에는 코딩 에이전트가 들어 있지 않으므로 직접 추가해야 합니다.
- **소스에서 빌드:** 필요한 도구와 빌드 명령은 [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md)에 나와 있습니다.

## 문제가 생기면 {#if-something-goes-wrong}

- **시작 화면에서 다음으로 넘어갈 수 없거나 앱이 열리지 않는 경우:** [LeapMux Desktop 문제 해결하기](/docs/troubleshooting/desktop-app/)를 참고하세요.
- **터미널에서 `leapmux`를 찾지 못하는 경우:** 새 터미널 창을 여세요. 그래도 찾지 못하면 설치 스크립트가 출력한 폴더를 `PATH`에 추가하세요.
- **`leapmux up`이 시작되지 않는 경우:** [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/)를 참고하세요.
