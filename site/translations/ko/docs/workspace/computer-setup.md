---
title: "Computer Use 설정하기"
description: "보조 앱을 설치하고, 권한을 부여하고, Worker에서 Computer Use를 켜서 사용자와 에이전트가 그 컴퓨터의 데스크톱을 탭에서 열 수 있게 합니다."
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

이 페이지에서는 Worker가 실행되는 컴퓨터에서 [컴퓨터 탭](/docs/workspace/computer/)을 쓸 수 있도록 준비합니다. Worker가 실행되는 컴퓨터마다 한 번만 설정하세요.

Computer Use는 모든 Worker에서 기본적으로 꺼져 있습니다. 이 기능은 Worker가 실행되는 컴퓨터에서 명령을 실행하거나 LeapMux Desktop에서 설정을 변경하는 방법으로만 켤 수 있습니다.

## 필요한 것 {#what-you-need}

Computer Use를 쓰려면 Worker가 실행되는 컴퓨터에 두 번째 프로그램인 **LeapMux Computer Use**가 필요합니다. 이 보조 앱은 화면을 캡처하고 입력을 전달합니다. 데스크톱 앱과 명령줄 패키지 모두에 포함되어 있습니다. 컨테이너 이미지에는 포함되어 있지 않습니다.

- **macOS:** macOS 14 이상과 LeapMux Computer Use의 [두 가지 권한](/docs/getting-started/operating-system-permissions/#computer-use)이 필요합니다.
- **Windows:** 로그인한 사용자의 데스크톱 세션에서 Worker를 실행하세요. 백그라운드에서 Worker를 실행하려면 [로그인 시 시작](/docs/getting-started/operating-system-permissions/#windows)을 선택하세요.
- **Linux:** 격리된 데스크톱을 쓰려면 `sway` 또는 `Xvfb`를 설치하세요. 로그인한 사용자의 데스크톱을 쓰려면 X11 세션이 필요하며, 제어 표시기를 그리려면 Pango와 Cairo가 필요합니다. [중지 단축키](/docs/getting-started/operating-system-permissions/#linux)를 감지하려면 키보드 입력을 읽을 권한이 필요합니다. LeapMux Computer Use에는 Ubuntu 24.04와 Debian 13에 포함된 것과 같은 glibc 2.39 이상이 필요합니다.

LeapMux가 더 높은 권한의 서비스를 설치하거나 다른 사용자의 세션으로 전환하는 경우는 없습니다.

LeapMux가 SSH로 시작하는 Worker에는 `leapmux` 프로그램만 설치됩니다. Mac에서 LeapMux Desktop 없이 Computer Use를 쓰려면 [명령줄 패키지 전체](/docs/getting-started/installation/#install-the-leapmux-command)를 설치하고 그 패키지에 포함된 Worker를 실행하세요. Linux에서는 해당 컴퓨터에 패키지를 설치하고 다음 명령을 실행하세요.

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### macOS 권한 {#permissions-for-macos}

[macOS 설정 단계](/docs/getting-started/operating-system-permissions/#computer-use)에 따라 **LeapMux Computer Use**에 권한을 부여하세요. 그런 다음 Worker가 실행 중인 상태에서 `leapmux daemon worker computer check`를 실행하세요.

### Linux용 프로그램 {#programs-for-linux}

아래 프로그램은 각각 기능 하나를 추가합니다. 프로그램이 없어도 컴퓨터 탭의 나머지 기능은 작동합니다.

| 프로그램 | 데스크톱 | 기능 |
| --- | --- | --- |
| `wmctrl` | X11, `Xvfb` | 창 이동, 크기 조정, 포커스, 닫기 |
| `xclip` | X11, `Xvfb` | 클립보드 사용 |
| `parec` | X11 | 데스크톱의 소리 재생 |
| `wl-copy`, `wl-paste` | `sway` | 클립보드 사용 |
| `Xwayland` | `sway` | X11 애플리케이션 실행 |
| `gtk-launch` | 모든 데스크톱 | 설치된 애플리케이션 열기 |
| `dbus-daemon`, `at-spi2-core` 패키지 | `sway`, `Xvfb` | 애플리케이션의 버튼과 입력란 읽기 |

snap 패키지는 가상 데스크톱에서 시작되지 않습니다. Ubuntu에서는 Firefox와 Chromium이 snap 패키지이므로, 가상 데스크톱에서 쓰려면 Google Chrome 같은 다른 브라우저 패키지를 설치하세요.

물리 데스크톱에서는 `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1` 변수를 설정하고 Qt 애플리케이션을 시작하세요. 변수가 없으면 에이전트는 화면 낭독기가 실행되는 동안에만 이 애플리케이션의 버튼과 입력란을 읽을 수 있습니다.

## Computer Use 켜기 {#turn-computer-use-on}

Computer Use에는 두 가지 모드가 있습니다. `observe` 모드에서는 사용자와 에이전트가 데스크톱을 보고, 스크린샷을 찍고, 데스크톱의 텍스트를 읽을 수 있습니다. `control` 모드에서는 사용자와 에이전트가 마우스와 키보드도 쓸 수 있습니다.

{{< callout type="warning" >}}
**`control` 모드는 데스크톱을 에이전트에게 맡깁니다.** 제어권을 가진 에이전트는 열려 있는 모든 애플리케이션을 사용자가 로그인한 상태 그대로 쓸 수 있습니다. 시스템의 비밀번호 확인 창과 관리자 권한 확인 창에도 응답할 수 있습니다. 사용자의 비밀번호를 알면 화면 잠금도 해제할 수 있습니다. 이를 받아들일 수 있는 컴퓨터에서만 이 모드를 켜세요.
{{< /callout >}}

런처나 컴퓨터 탭에서 명령을 검토하세요. 해당 Worker에서 실행하려면 **Run in Terminal**을 클릭하세요. 직접 실행하려면 **Copy**를 클릭하세요. 터미널은 페이지 옆의 플로팅 창으로 열리며, 명령이 끝나면 페이지가 자동으로 다시 검사합니다. 휴대폰에서는 터미널이 같은 타일에 열립니다.

Worker가 실행되는 컴퓨터의 셸에서 모드를 선택하려면 다음 명령 중 하나를 실행하세요.

```bash
# 데스크톱을 보고 제어하기
leapmux daemon worker computer enable --mode control

# 또는 보기, 스크린샷, 텍스트 읽기만 하기
leapmux daemon worker computer enable --mode observe
```

이 명령은 이 컴퓨터에서 실행 중인 Worker의 정책을 바꾸고, 그 Worker의 데이터 디렉터리를 출력합니다. 실행 중인 Worker가 두 개 이상이면 아무것도 바꾸지 않고 Worker 목록을 표시합니다. 이때는 원하는 Worker의 `--data-dir`을 지정해 다시 실행하세요.

자체 데이터 디렉터리를 쓰는 Worker가 중지되어 있거나, Worker가 다른 `XDG_STATE_HOME`으로 실행 중이면, 이 페이지의 모든 `leapmux daemon worker computer` 명령에 `--data-dir`을 추가하세요. 이 플래그가 없으면 명령이 다른 Worker를 바꿀 수 있습니다.

정책, 보조 앱, 빠진 항목을 확인하려면 다음을 실행하세요.

```bash
leapmux daemon worker computer check
```

Worker가 실행 중이면 이 명령은 Worker가 보고하는 내용을 표시합니다. 그렇지 않으면 이 셸에서 Worker를 시작했을 때 그 Worker가 감지할 내용을 표시합니다. 다른 방법으로 시작하는 Worker에서는 결과가 다를 수 있습니다.

온라인 상태인 Worker의 권한과 비디오 인코더를 아무 컴퓨터에서나 확인하려면 다음을 실행하세요.

```bash
leapmux doctor --computer
```

이제 [컴퓨터 탭을 열 수 있습니다](/docs/workspace/computer/#open-a-computer-tab). 아직 빠진 항목이 있으면 탭에 표시됩니다.

{{< screenshot src="computer-setup-card" alt="컴퓨터 탭에 표시된 macOS Computer Use setup 카드. LeapMux Computer Use는 설치되어 실행 중이며 화면을 녹화하는 권한이 있습니다. 모든 애플리케이션을 제어하는 권한에는 X 표시가 있고, 그 아래에 해결 단계가 안내되어 있습니다." caption="X 표시가 있는 항목을 모두 해결한 다음 Check Again을 클릭하세요." >}}

## Computer Use 끄기 {#turn-computer-use-off}

다음 명령은 이 컴퓨터에서 찾은 모든 Worker에서 Computer Use를 끄고, 세션을 즉시 종료합니다.

```bash
leapmux daemon worker computer disable
```

`--data-dir`을 지정하면 해당 Worker의 설정만 바꿉니다.

macOS에서 Computer Use를 꺼도 Worker의 데이터 디렉터리에 LeapMux Computer Use 사본이 남습니다. 시스템 설정(System Settings)의 권한도 그대로 유지됩니다. 접근 권한을 회수하려면 시스템 설정에서 해당 권한을 끄세요.

변경을 적용하지 않은 Worker가 있거나 어떤 Worker가 실행 중인지 명령이 확인할 수 없더라도, 명령은 나머지 Worker의 설정을 바꿉니다. 그런 다음 각 문제를 표시하고 종료 코드 `1`로 종료됩니다. 이 경우 Computer Use가 아직 켜져 있을 수 있습니다. 실패한 Worker를 다시 시작하세요. 명령의 출력에 표시되지 않은 Worker가 있으면 그 Worker의 `--data-dir`을 지정해 명령을 다시 실행하세요.

## Linux Worker의 비디오 {#video-on-a-linux-worker}

LeapMux는 컴퓨터의 하드웨어 인코더(VA-API 또는 NVENC)를 사용합니다. 하드웨어 인코더가 없으면 Worker가 버전이 고정된 Cisco의 OpenH264 라이브러리를 다운로드합니다. 대신 JPEG를 계속 쓰려면 다운로드를 금지하세요.

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

다운로드를 다시 허용하려면 `--allow-openh264-download=true`를 사용하세요. `--mode`가 없으면 이전에 선택한 모드가 그대로 유지됩니다.

## 관련 문서 {#related}

- [컴퓨터 탭](/docs/workspace/computer/): 데스크톱을 열고, 제어권을 공유하고, 녹화합니다.
- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 다른 컴퓨터를 추가합니다.
