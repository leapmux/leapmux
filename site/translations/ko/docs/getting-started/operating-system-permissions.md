---
title: "운영 체제 권한"
description: "macOS, Linux, Windows에서 LeapMux에 필요한 파일과 데스크톱 접근 권한을 부여합니다. 어떤 프로그램에 권한이 필요한지, 백그라운드 서비스는 어떻게 설정하는지 알아봅니다."
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

에이전트를 실행하는 컴퓨터에서 권한을 부여하세요. 원격 워크스페이스를 표시하기만 하는 컴퓨터에는 이 권한이 전혀 필요하지 않습니다.

| 시스템 | 파일 | Computer Use를 켠 경우 | 백그라운드 서비스 |
| --- | --- | --- | --- |
| [macOS](#macos) | Worker를 실행하는 프로그램에 전체 디스크 접근 권한(Full Disk Access)이 필요합니다. | LeapMux Computer Use에 화면을 녹화하고 모든 앱을 제어할 권한이 필요합니다. | 부팅 시 시작을 사용하기 전에 LeapMux Service에 파일 접근 권한을 부여하세요. |
| [Linux](#linux) | 해당 계정으로 파일에 접근할 수 있어야 합니다. | 물리 X11 데스크톱에서만 키보드 접근 권한이 필요합니다. | 로그인 시 시작을 선택하면 서비스가 사용자 계정으로 실행됩니다. 부팅 시 시작하도록 서비스를 설치하려면 `sudo`가 필요합니다. |
| [Windows](#windows) | 보통 추가 권한이 필요하지 않습니다. | 로그인한 사용자의 데스크톱을 쓰세요. 보통 추가 권한이 필요하지 않습니다. | 로그인 시 시작을 선택하면 서비스가 사용자의 데스크톱을 씁니다. 부팅 시 시작을 선택하면 비밀번호가 필요하고 데스크톱은 쓸 수 없습니다. |

Hub 자체는 에이전트를 실행하지 않습니다. Hub에는 에이전트의 파일이나 화면에 접근할 권한이 필요하지 않습니다.

## macOS {#macos}

접근 권한이 필요한 프로그램에만 권한을 부여하세요. 전체 디스크 접근 권한을 부여하면 해당 프로그램과 그 프로그램이 시작하는 에이전트 및 셸이 Mac 전체에서 보호된 파일을 읽고 변경할 수 있습니다.

- **Solo**를 쓰거나 Distributed 모드에서 로컬 Worker를 실행한다면 **LeapMux Desktop**을 선택하세요.
- `leapmux` 명령으로 Worker를 서비스로 실행한다면 **LeapMux Service**를 선택하세요. 두 프로그램을 모두 써서 에이전트를 실행한다면 각각에 권한을 부여해야 합니다.
- 데스크톱 접근에 필요한 두 권한은 선택 사항입니다. 이 권한은 **LeapMux Computer Use**에만 부여하세요. 제어권을 가진 에이전트는 시스템 확인 창과 비밀번호 입력 창에 응답할 수 있습니다.

### 서로 비슷한 두 대화 상자 {#two-similar-dialogs}

‘전체 디스크 접근 권한’(Full Disk Access)은 이름이 그대로입니다. macOS 27.3 이상에서는 LeapMux Computer Use의 ‘손쉬운 사용’(Accessibility) 권한이 ‘시스템 및 앱 보호 기능 오버라이드’(System & App Protection Override)로 표시됩니다. 어느 한쪽 권한을 부여해도 다른 쪽 권한까지 부여되지는 않습니다.

| 권한 | 프로그램 | 처음 선택할 항목 | 마지막에 클릭할 버튼 |
| --- | --- | --- | --- |
| 전체 디스크 접근 권한(Full Disk Access) | LeapMux Desktop 또는 LeapMux Service | 시스템 보호 기능 우회(**Bypass System Protections**) | 전체 디스크 접근 권한 켜기(**Turn On Full Disk Access**) |
| 시스템 및 앱 보호 기능 오버라이드(System & App Protection Override) | LeapMux Computer Use | 시스템 보호 기능 오버라이드(**Override System Protections**) | 시스템 및 앱 보호 기능 오버라이드 허용(**Allow System & App Protection Override**) |

[Apple의 경고 설명](https://support.apple.com/en-us/149699)을 참고하세요. macOS 27.0~27.2에서는 제어 권한이 ‘기기 제어 및 데이터 접근’(Device Control and Data Access)으로 표시됩니다. 이전 버전에서는 ‘손쉬운 사용’(Accessibility)을 여세요. 조직에서 관리하는 Mac에서는 관리자가 이 설정을 제어할 수 있습니다.

### 전체 디스크 접근 권한(Full Disk Access) {#full-disk-access}

LeapMux Desktop에서 **Solo**를 클릭하세요. 시작 화면에서 권한을 요청하면 **Open System Settings**를 클릭하세요. 서비스로 실행한다면 명령이 출력한 경로를 사용하세요. 어느 쪽이든 ‘개인정보 보호 및 보안’(Privacy & Security)이 열립니다.

1. ‘전체 디스크 접근 권한’(**Full Disk Access**)을 열고 **+**\ 를 클릭하세요.
2. 응용 프로그램(Applications) 폴더에서 **LeapMux Desktop**을 선택하세요. 서비스라면 대신 `⇧⌘G`를 누르고 출력된 경로를 입력한 다음 `Return`을 누르세요. **Add**를 클릭하세요.
3. ‘폴더 선택’(**Choose Folders**) 대신 ‘시스템 보호 기능 우회’(**Bypass System Protections**)를 클릭하세요.

{{< screenshot src="settings-fda-choice" alt="Bypass System Protections와 Choose Folders가 있는 파일 접근 권한 대화 상자." >}}

4. 경고 세 개를 모두 읽으세요. 아래로 스크롤하면 모두 볼 수 있습니다. 각 경고 옆의 **OK**를 클릭한 다음 ‘전체 디스크 접근 권한 켜기’(**Turn On Full Disk Access**)를 클릭하세요.

{{< screenshot src="settings-fda-warnings" alt="전체 디스크 접근 권한을 켜기 전에 표시되는 경고 세 개." >}}

Mac 비밀번호를 입력하고 `Return`을 누르세요. macOS가 앱을 언제 종료할지 물으면 **Quit Later**를 클릭하세요. 스위치가 켜져 있는지 확인하세요.

{{< screenshot src="settings-fda-granted" alt="LeapMux Desktop의 전체 디스크 접근 권한이 켜진 상태." >}}

‘폴더 선택’(**Choose Folders**)을 클릭했다면 ‘파일 및 폴더’(Files & Folders)에서 ‘완료’(**Done**)를 클릭하세요. **Back**을 한 번 클릭해 ‘전체 디스크 접근 권한’으로 돌아가세요. **+**\ 를 클릭하고 프로그램을 다시 추가하세요.

시작 화면에서 **Launch**를 클릭하기 전에 **Computer Use**도 켤 수 있습니다. LeapMux Desktop을 실행하면 한 번 다시 시작됩니다. **Quit Now**를 클릭했다면 LeapMux Desktop을 다시 여세요. 전체 디스크 접근 권한이 있으면 **Solo**가 바로 시작됩니다.

Distributed 모드에서 로컬 Worker를 사용한다면 파일 접근 권한을 부여한 뒤 LeapMux Desktop을 종료하고 다시 여세요.

### Computer Use {#computer-use}

macOS용 패키지 두 가지 모두에 LeapMux Computer Use가 포함되어 있습니다. 명령만 쓴다면 서비스를 설정할 때 Computer Use를 켜겠다고 답하거나 로컬 터미널에서 [Computer Use를 켜세요](/docs/workspace/computer-setup/#turn-computer-use-on).

각 Worker는 자체 패키지에 포함된 보조 앱을 실행합니다. Worker는 이 앱을 자체 데이터 디렉터리에 복사합니다. 같은 디렉터리에서 LeapMux Desktop과 서비스를 번갈아 쓰면 다음에 실행하는 Worker가 자체 패키지에 맞게 그 사본을 업데이트합니다. 두 사본은 시스템 설정(System Settings)에서 같은 항목을 공유합니다.

#### 화면 녹화하기 {#record-the-screen}

1. macOS 대화 상자에서 **Open System Settings**를 클릭하세요. 대화 상자가 표시되지 않으면 ‘개인정보 보호 및 보안 → 화면 및 시스템 오디오 녹음’(**Privacy & Security → Screen & System Audio Recording**)을 여세요. 이전 버전에서는 ‘화면 기록’(Screen Recording)으로 표시됩니다.

{{< screenshot src="settings-dialog" alt="LeapMux Computer Use의 화면 녹화 권한 요청." >}}

2. **LeapMux Computer Use**를 켜세요. macOS가 비밀번호를 요청하면 Mac 비밀번호를 입력하고 `Return`을 누르세요.

3. macOS가 앱을 다시 열지 물으면 **Quit & Reopen**을 선택하세요.

macOS가 화면에 직접 접근할 권한을 요청하면 **Allow**를 클릭하세요. LeapMux Computer Use는 이 권한을 확인하기 위해 화면을 한 번 캡처하고 이미지를 즉시 폐기합니다. macOS가 Worker마다 한 번씩 묻고 약 한 달 뒤에 다시 물을 수 있습니다. **Allow**를 직접 클릭하거나 제어권을 가진 에이전트가 클릭하게 하세요.

#### 모든 앱 제어하기 {#control-all-apps}

1. ‘개인정보 보호 및 보안’(Privacy & Security)에서 ‘시스템 및 앱 보호 기능 오버라이드’(**System & App Protection Override**)를 여세요.

2. **+**\ 를 클릭하세요. **Recently Requested**에서 **LeapMux Computer Use**를 선택하세요. 아이콘에는 모니터 화면 안에 반짝이는 별이 그려져 있습니다. LeapMux Desktop도 여기에 표시될 수 있습니다.

{{< screenshot src="settings-recent" alt="Recently Requested에 표시된 LeapMux Computer Use." >}}

3. ‘앱 선택’(**Choose Apps**) 대신 ‘시스템 보호 기능 오버라이드’(**Override System Protections**)를 클릭하세요. 앱을 개별적으로 선택했다면 LeapMux Computer Use를 선택하고 **−**\ 를 클릭하세요. 2단계부터 다시 시작하세요.

{{< screenshot src="settings-choice" alt="모든 앱을 제어하려면 Override System Protections를 선택하세요." >}}

4. 경고 다섯 개를 모두 읽으세요. 아래로 스크롤하면서 각 경고 옆의 **OK**를 클릭하세요.
5. ‘시스템 및 앱 보호 기능 오버라이드 허용’(**Allow System & App Protection Override**)을 클릭하세요. Mac 비밀번호를 입력하고 `Return`을 누르세요.

해당 항목에 **Control your entire Mac and all apps**라고 표시되는지 확인하세요. Worker가 실행 중인 상태에서 `leapmux daemon worker computer check`를 실행하세요. `Physical mode: available`이 표시되는지 확인하세요.

두 목록 중 어느 한쪽에라도 LeapMux Computer Use가 없다면 `leapmux daemon worker computer check`를 실행하세요. 출력된 Worker 데이터 디렉터리 경로 끝에 `/LeapMux Computer Use.app`을 붙이세요. **+**\ 를 클릭하고 메뉴가 표시되면 **Choose App…**\ 을 선택하세요. `⇧⌘G`를 누르고 경로를 입력한 다음 `Return`을 누르세요. **Add**를 클릭하세요. Solo 모드의 기본 경로는 `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`입니다.

## Linux {#linux}

Worker가 데스크톱, 키링, 오디오 중 하나라도 사용해야 한다면 로그인 시 시작을 선택하세요. Fedora에서는 로그인 시 시작과 부팅 시 시작 모두 Worker가 별도의 권한 없이 홈 폴더의 파일에 접근할 수 있습니다. 부팅 시 시작하면 Worker에 데스크톱 세션이나 사용자 버스가 없습니다. 로그인할 때 키링에 연결되더라도 키링의 잠금이 풀리지는 않습니다.

가상 데스크톱은 Sway나 Xvfb를 씁니다. 물리 키보드에 접근할 권한은 필요하지 않습니다. 물리 데스크톱을 쓰려면 로그인한 사용자의 X11 세션에서 Worker를 실행하세요. 제어 표시기를 그리려면 Pango와 Cairo를 설치하세요. LeapMux는 물리 Wayland 데스크톱을 제어할 수 없습니다.

LeapMux Computer Use는 [중지 단축키](/docs/workspace/computer/#stop-control-at-the-machine)를 감지하기 위해 키보드 입력을 읽습니다. 계정이 `input` 그룹에 속하면 그 계정으로 실행하는 프로그램이 다른 애플리케이션의 키보드 입력을 읽을 수 있습니다. Worker가 키보드 입력을 읽을 수 없을 때만 관리자에게 Worker의 계정을 이 그룹에 추가해 달라고 요청하세요.

로컬에서 `leapmux daemon worker computer check`를 실행해 계정에 맞는 명령을 확인하세요. 모든 세션에서 로그아웃한 다음 다시 로그인하세요. 부팅 시 시작을 쓴다면 컴퓨터를 다시 시작하세요. 검사를 다시 실행해 `Physical mode: available`이 표시되는지 확인하세요. 실행 중인 Worker에 디스플레이가 있어도 SSH 셸에는 없을 수 있습니다. 실행 중인 Worker의 결과를 사용하세요.

### Ubuntu의 브라우저 탭 {#browser-tabs-on-ubuntu}

Chrome for Testing은 샌드박스에 AppArmor 프로필을 사용합니다. 이 프로필은 LeapMux 브라우저 디렉터리 안에서 프로필의 경로 패턴에 맞는 모든 프로그램에 사용자 네임스페이스 생성을 허용합니다. 해당 디렉터리에 대한 쓰기 권한을 제한하세요.

LeapMux Desktop의 `.deb` 패키지는 기본 프로필을 설치합니다. 다른 방법으로 설치했다면 Worker의 계정으로 `leapmux daemon worker browser setup`을 실행하세요. `browser install --dir`을 썼다면 `browser setup --dir`에도 같은 디렉터리를 지정하세요. 명령을 검토한 뒤 승인하세요. 승인을 거절하거나 터미널 없이 실행하면 설정 과정에서 명령을 출력합니다.

`.deb` 패키지를 제거하면 명령으로 공유 기본 프로필을 먼저 설치했더라도 그 프로필까지 제거됩니다. 남아 있는 Worker에 이 프로필이 여전히 필요하다면 설정 명령을 다시 실행하세요.

프로필을 제거하면 브라우저가 시작되지 않을 수 있습니다. 예외를 제거하려면 다음 명령을 순서대로 실행하세요. 디렉터리를 직접 지정했다면 두 명령의 경로를 모두 설정 명령이 출력한 경로로 바꾸세요.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

그 밖의 요구 사항은 [Worker의 브라우저 지원](/docs/self-hosting/worker-browser/)을 참고하세요.

### 부팅 시 SELinux {#selinux-at-boot}

Fedora에서는 그래픽 세션이 있으면 로그인 시 시작하는 서비스를 홈 폴더에서 실행할 수 있습니다. 부팅 시 시작이 필요한데 서비스가 `203/EXEC` 오류로 시작되지 않으면 SELinux 감사 로그를 확인하세요. SELinux가 홈 폴더에서 실행하는 것을 차단했다면 신뢰할 수 있는 사본을 홈 폴더 밖에 설치하세요.

두 방법 모두 `/usr/local/bin/leapmux`를 덮어씁니다. 명령을 실행하기 전에 원본과 대상을 확인하세요.

설치 스크립트를 쓴다면 설치와 업데이트에 같은 명령을 사용하세요.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Homebrew를 쓴다면 업그레이드할 때마다 다음 명령으로 파일을 다시 복사하세요.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

`enable`, `start`, `restart`를 실행할 때는 `/usr/local/bin/leapmux`를 사용하고 옵션은 그대로 두세요.

## Windows {#windows}

Computer Use를 쓰려면 로그인 시 시작을 선택하세요. 그러면 Worker가 로그인한 사용자의 데스크톱 세션에서 실행됩니다. Solo 모드에서는 `leapmux up --startup=login`을 실행하세요. 등록된 Worker를 쓰려면 `leapmux daemon worker start --startup=login`을 실행하세요. 로그인 시 시작에는 계정 비밀번호도 관리자 승인도 필요하지 않습니다.

로그인한 세션에서 LeapMux Desktop을 열거나 Worker를 포그라운드로 실행해도 됩니다. 포그라운드로 실행할 때는 터미널을 열어 두세요.

- Solo 모드에서는 `leapmux daemon solo run`을 실행하세요.
- 등록된 Worker를 쓰려면 `leapmux daemon worker run`을 실행하세요.

{{< callout type="warning" >}}
부팅 시 시작을 승인하면 Windows는 사용자가 선택한 계정에 ‘서비스로 로그온’(**Log on as a service**) 권한을 부여합니다. 서비스를 제거해도 해당 계정에 이 권한이 남습니다.

다른 사람의 부팅 시 시작 요청을 승인하면 Windows는 설정 과정에서 그 사람의 LeapMux 사본에 모든 관리자 권한을 부여해 실행합니다. 그 사람과 해당 LeapMux 사본을 모두 신뢰할 때만 요청을 승인하세요.
{{< /callout >}}

아무도 로그인하지 않은 동안에도 작업을 실행하려면 부팅 시 시작을 선택하세요. 계정 비밀번호와 관리자 승인이 필요합니다. Windows 서비스는 인터랙티브 데스크톱이 없는 세션 0에서 실행됩니다. 권한을 변경해도 이 세션에서 데스크톱을 쓸 수는 없습니다.

Windows 보안이 파일 쓰기를 차단하면 **Protection history → Protected folder access blocked**를 여세요. **App or process blocked**를 확인하세요. 신뢰하는 프로그램만 허용하세요. **Actions → Allow on device**를 선택하고 확인하세요. LeapMux를 허용해도 에이전트가 따로 실행하는 프로그램까지 허용되지는 않습니다.

Hub가 이 컴퓨터 외부에서도 연결을 받으면 Windows 보안이 네트워크 접근 권한을 요청할 수 있습니다. 로컬에서만 쓴다면 **Cancel**을 클릭하세요. 원격으로 쓴다면 “Show more”에서 프로그램과 네트워크를 확인하세요. 필요한 네트워크만 허용하세요.
