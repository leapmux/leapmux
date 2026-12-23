---
title: "LeapMux Desktop 문제 해결하기"
description: "Connect가 계속 비활성화되어 있거나, 시작 화면에 오류가 표시되거나, 창을 닫으면 에이전트가 종료되거나, leapmux 명령이 없을 때 LeapMux Desktop의 문제를 해결하는 방법을 설명합니다."
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

LeapMux Desktop이 시작되지 않거나, 연결되지 않거나, 에이전트를 종료시킬 때 이 페이지를 참고하세요. 모든 확인은 문제가 나타나는 컴퓨터에서 하세요.

**시작 화면**은 LeapMux Desktop을 열면 처음 나오는 화면으로, **Solo**와 **Distributed** 카드가 있습니다.

## 시작 화면에서 전체 디스크 접근 권한을 요청할 때(macOS) {#the-start-screen-asks-for-full-disk-access-macos}

시작 화면에 **Full Disk Access required** 카드가 표시되고, **Connect**를 클릭할 수 없습니다.

Solo 모드에서는 LeapMux Desktop이 이 Mac에서 에이전트를 실행하고 홈 디렉터리의 폴더를 표시합니다. 사용자가 LeapMux Desktop에 접근 권한을 주기 전까지 macOS는 이 폴더 중 일부를 차단합니다.

1. 카드에서 **Open System Settings**를 클릭하세요. 전체 디스크 접근 권한(Full Disk Access) 페이지가 열립니다.
2. 목록에서 **LeapMux Desktop**을 켜세요.
3. LeapMux Desktop으로 돌아가세요. 잠시 후 앱이 스스로 다시 시작되고 **Connect**를 사용할 수 있습니다.

**Distributed**에서는 에이전트가 다른 컴퓨터에서 실행되므로 이 권한이 필요하지 않습니다. 다만 **Run local Worker on this device** 설정을 켜면 이 Mac에서도 에이전트가 실행되므로 예외입니다. 이때 권한이 없으면 **Preferences → Desktop**에 경고와 **Open Settings** 버튼이 표시됩니다. 권한을 준 뒤 LeapMux Desktop을 종료하고 다시 여세요.

## 시작 화면에 "the data directory is in use by another instance"가 표시될 때 {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

이 컴퓨터에서 LeapMux가 이미 실행 중입니다. 대개는 `leapmux up`으로 시작한 경우입니다. Solo 모드의 LeapMux Desktop은 `leapmux up`과 같은 데이터를 사용하므로, 한 번에 둘 중 하나만 실행할 수 있습니다.

실행 중인 인스턴스를 확인하려면 터미널에 다음 명령을 입력하세요.

```sh
leapmux daemon solo status
```

그다음 아래 두 방법 중 하나를 선택하세요.

- **실행 중인 인스턴스를 계속 사용하기:** 시작 화면에서 **Distributed**를 선택하고 `http://127.0.0.1:4327`을 입력한 다음, **Connect**를 클릭하고 로그인하세요. 이 주소를 웹 브라우저에서 열어도 됩니다. 어느 쪽에서든 같은 워크스페이스가 보입니다.
- **LeapMux Desktop 사용하기:** 이 방법은 실행 중인 인스턴스의 에이전트와 터미널을 종료시킵니다. 다음 두 명령을 실행한 뒤 **Connect**를 다시 클릭하세요.

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  두 번째 명령은 백그라운드 서비스를 제거합니다. 이 명령을 실행하지 않으면 컴퓨터에 로그인하거나 컴퓨터를 켤 때 서비스가 다시 시작되어 같은 오류가 또 표시됩니다.

`leapmux daemon solo status`에 실행 중인 인스턴스가 나오지 않거나 `leapmux` 명령을 설치한 적이 없다면, 이전에 실행한 LeapMux Desktop의 일부가 아직 실행 중인 것입니다. 컴퓨터를 다시 시작하세요.

## 시작 화면에 "cannot reach Hub"가 표시될 때 {#the-start-screen-says-cannot-reach-hub}

**Distributed**에 입력한 주소에서 LeapMux Desktop이 Hub를 찾지 못했습니다.

1. 이 컴퓨터의 웹 브라우저에서 같은 주소를 여세요.
2. 브라우저에 LeapMux 페이지가 나오지 않으면 Hub가 실행 중이 아니거나 네트워크에서 Hub에 접속할 수 없는 것입니다. VPN을 확인하고, Hub를 운영하는 사람에게 문의하세요.
3. 브라우저에 페이지가 나오면 두 주소를 비교하세요. 주소의 앞부분을 생략하면 LeapMux Desktop은 `https://`를 사용합니다. HTTPS를 쓰지 않는 Hub라면 `http://192.168.1.20:4327`처럼 전체 주소를 입력하세요.

## 앱이 잘못된 모드나 Hub로 열릴 때 {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

LeapMux Desktop은 시작할 때 마지막으로 선택한 곳에 연결합니다. 다시 선택하려면 **Menu** 버튼(☰)을 클릭하고 **Switch Mode…**\ 를 클릭하세요. Hub의 로그인 페이지가 보이면 페이지 끝에 있는 **Switch Mode…**\ 를 클릭하세요. 그러면 시작 화면이 나타납니다.

모드를 바꾸면 LeapMux Desktop이 이 컴퓨터에서 실행하는 에이전트와 터미널이 종료됩니다. 그중 하나라도 아직 작업 중이면 LeapMux가 먼저 확인을 요청합니다.

## 창을 닫은 뒤 에이전트가 종료되었을 때 {#my-agents-stopped-when-i-closed-the-window}

창을 닫으면 LeapMux Desktop이 종료되고, 앱이 실행하던 에이전트도 함께 종료됩니다. 이를 막으려면 다음과 같이 하세요.

1. **Preferences → Desktop**을 여세요.
2. macOS에서는 **Menu bar icon**을, Windows와 Linux에서는 **Tray icon**을 켜세요.

이제부터는 창을 닫아도 창이 숨겨지기만 합니다. 창을 다시 보려면 아이콘의 메뉴에서 **Show LeapMux**를 선택하세요.

대화는 사라지지 않았습니다. LeapMux Desktop을 열고 에이전트의 탭을 선택하세요. 중단된 턴은 LeapMux가 다시 실행하지 않습니다. 채팅의 메시지 입력란인 컴포저 위에 **Resume**이 보이면 클릭하세요. 그다음 "중단된 부분부터 계속해 주세요" 같은 메시지를 보내세요. 절전 모드나 로그아웃 같은 다른 경우는 모두 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에 나와 있습니다.

## Linux에서 트레이 아이콘이 표시되지 않을 때 {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop**의 **Tray icon** 아래에 "LeapMux could not create a tray icon on this desktop"이 표시됩니다. 트레이 아이콘에 필요한 라이브러리가 시스템에 없는 것입니다.

1. 라이브러리를 설치하세요. Debian과 Ubuntu에서는 `sudo apt install libayatana-appindicator3-1`을 실행하세요.
2. **Preferences → Desktop**에서 **Tray icon**을 껐다가 다시 켜세요.

아이콘이 나타나기 전까지는 창을 닫으면 LeapMux Desktop이 종료됩니다.

## 런처에 "No agents available"이 표시될 때 {#the-launcher-shows-no-agents-available}

런처는 탭을 여는 양식입니다. LeapMux Desktop은 에이전트를 설치하지 않습니다. 이 컴퓨터에서 사용하는 셸에서 작동하는 에이전트를 찾을 뿐입니다. Windows에서는 이 셸이 PowerShell이므로, WSL에만 설치한 에이전트는 찾지 못합니다.

LeapMux에서 터미널 탭을 열고 그곳에서 에이전트를 시작하세요. 예를 들어 `claude`를 실행합니다. 에이전트가 작동하면 런처의 에이전트 메뉴에서 **Refresh Agents and Models**를 클릭하세요. 셸이 명령을 찾지 못하면 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/)를 참고하세요.

## 터미널에서 `leapmux`를 찾을 수 없다고 나올 때 {#a-terminal-says-that-leapmux-is-not-found}

이 섹션은 LeapMux 안의 탭이 아니라 LeapMux 밖에서 여는 터미널에 관한 내용입니다. 할 일은 LeapMux Desktop을 설치한 방법에 따라 다릅니다.

- **macOS:** **Preferences → Developer Tools**를 여세요. 이 컴퓨터의 행에서 **Terminal** 열의 스위치를 켜세요. 그다음 새 터미널 창을 여세요.
- **Windows, 그리고 Linux의 `.deb` 패키지:** 설치 프로그램이 명령을 추가합니다. 새 터미널 창을 여세요.
- **Linux의 `.AppImage` 파일:** 이 파일에는 명령이 들어 있지 않으므로 LeapMux의 터미널 탭에서도 명령을 쓸 수 없습니다. [`leapmux` 명령도 설치하세요](/docs/getting-started/installation/#install-the-leapmux-command).

## LeapMux Desktop이 열리지 않을 때 {#leapmux-desktop-does-not-open}

터미널에서 앱을 시작하세요. macOS와 Linux에서는 앱이 터미널에 오류를 출력합니다.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

`.AppImage` 파일이라면 파일 자체를 실행하세요. `fusermount`를 찾지 못한다고 출력되면 `--appimage-extract-and-run` 옵션을 추가하세요.

출력에 ``version `GLIBC_2.39' not found``가 있으면 시스템이 너무 오래되어 LeapMux Desktop을 실행할 수 없습니다. LeapMux Desktop이 어떤 시스템을 지원하는지, 오래된 시스템에서는 무엇을 대신 사용할 수 있는지는 [LeapMux 설치하기](/docs/getting-started/installation/#install-leapmux-desktop)를 참고하세요.
{{< /tab >}}
{{< tab name="Windows" >}}
Windows에서는 앱이 터미널에 아무것도 출력하지 않습니다. 대신 앱의 [로그 파일](#where-the-log-of-leapmux-desktop-is)을 읽으세요. 그다음 [설치 프로그램](/download/#windows)을 다시 실행하세요. 앱에는 Microsoft Edge WebView2가 필요하며, 없으면 설치 프로그램이 추가합니다.
{{< /tab >}}
{{< /tabs >}}

[문제를 신고](/docs/troubleshooting/#report-a-problem)할 때 출력과 [로그 파일](#where-the-log-of-leapmux-desktop-is)을 첨부하세요.

## LeapMux Desktop의 로그 위치 {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop은 시작할 때마다 로그 파일을 하나씩 만듭니다. Solo 모드에서는 앱 안에서 실행되는 Hub와 Worker의 메시지도 이 파일에 들어 있습니다.

폴더를 열려면 **Menu** 버튼(☰)을 클릭하고 **About LeapMux Desktop…**\ 을 선택한 다음 **Open Log Folder**를 클릭하세요. 대화 상자에는 현재 파일의 경로도 표시됩니다. 시작 화면에서도 오류 아래에 같은 경로와 버튼이 표시됩니다.

앱이 열리지 않으면 폴더를 직접 여세요.

| 시스템 | 폴더 |
| --- | --- |
| macOS와 Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

파일을 이름순으로 정렬하면 마지막 파일이 가장 최근 파일입니다. LeapMux Desktop은 이번 실행의 파일과 이전 열 번의 실행에서 만든 파일을 보관합니다. 실행마다 약 12 MiB를 보관하며, 파일 이름은 `.log`, `.log.1`, `.log.2`로 끝납니다. 셋 중 `.log` 파일이 가장 최근 파일입니다.

LeapMux는 비밀번호, 토큰, 채팅의 텍스트를 이 파일에 기록하지 않습니다. 하지만 폴더와 브랜치의 이름, Hub와 터널의 주소는 파일에 들어 있습니다. 에이전트와 Git의 오류 메시지도 들어 있으며, 다른 프로그램이 기록하는 내용은 LeapMux가 확인할 수 없습니다. 다른 사람에게 보내기 전에 파일을 읽어 보세요.

### 창의 메시지 {#messages-of-the-window}

채팅을 렌더링하는 동안 발생한 오류처럼 창 자체에서 나온 메시지는 로그 파일에 없습니다. 이런 메시지는 Web Inspector에 표시되며, 앱이 실행되는 동안에만 볼 수 있습니다.

1. **Menu** 버튼(☰)을 클릭하고 **Open Web Inspector**를 선택하세요. `⌥⌘I` / `Ctrl+Alt+I`를 눌러도 됩니다.
2. Web Inspector에서 **Console** 탭을 선택하세요.
3. 더 자세한 내용을 보려면 **Preferences → Advanced**에서 **Debug logging**을 켜세요.
4. 문제가 생기는 단계를 반복하고 메시지를 복사하세요.

앱 대신 `leapmux up`으로 LeapMux를 실행한다면, `leapmux daemon solo logs`로 로그를 출력할 수 있습니다.
