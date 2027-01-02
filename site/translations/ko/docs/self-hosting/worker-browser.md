---
title: "Worker의 브라우저 지원"
description: "브라우저 탭을 위해 컴퓨터를 준비하는 방법입니다. Worker가 실행하는 브라우저, 플랫폼과 컨테이너별 준비 사항, 페이지가 접근할 수 있는 범위, 설정할 수 있는 한도를 설명합니다."
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

[브라우저 탭](/docs/workspace/browser/)을 쓰려면 탭이 속한 Worker에 브라우저가 있어야 합니다. 누군가 첫 브라우저 탭을 열 때 Worker가 브라우저를 다운로드하므로, macOS와 Windows(x64)에서는 아무것도 하지 않아도 됩니다. Linux에서는 브라우저에 시스템 라이브러리도 필요하고, 컨테이너에는 브라우저가 들어 있는 이미지가 필요합니다. 이 페이지에서는 이런 컴퓨터를 준비하는 방법, 페이지가 접근할 수 있는 범위, 한도를 설정하는 방법을 설명합니다.

## 실행되는 브라우저 {#which-browser-runs}

Worker는 다음 브라우저 중 하나를 실행합니다.

1. `--browser-executable <path>`로 지정한 브라우저
2. 지정하지 않았다면 정해진 한 버전의 Chrome for Testing. Worker가 이 브라우저(약 200 MB)를 다운로드하고, 알려진 SHA-256 체크섬과 대조한 다음, `~/.cache/leapmux/browser/chrome/`에 보관합니다. Windows에서는 디렉터리가 `%LOCALAPPDATA%\leapmux\cache\browser\chrome`입니다.

Worker는 설치된 Chrome, Chromium 또는 Edge를 자동으로 선택하지 않습니다. Chrome for Testing은 별개의 애플리케이션이며, 조직에서 Chrome에 설정한 정책은 적용되지 않습니다.

## 컴퓨터 준비하기 {#prepare-the-machine}

| 플랫폼 | 준비 작업 |
| --- | --- |
| macOS, x64용 Windows | 없음 |
| Debian과 Ubuntu(x64 또는 arm64) | 아래 단계를 따르세요. |
| Fedora 등 glibc를 쓰는 다른 Linux | 배포판에 있는 Chromium 패키지의 의존성을 설치하세요. |
| Alpine Linux | `apk add chromium`을 실행한 다음 `--browser-executable /usr/bin/chromium`을 설정하세요. |
| 컨테이너 | `-browser` 이미지를 사용하세요. [컨테이너](#containers)를 참고하세요. |
| 그 밖의 플랫폼 | Chromium이나 Chrome을 설치한 다음 `--browser-executable <path>`를 설정하세요. |

Debian과 Ubuntu에서는 Worker가 있는 컴퓨터에서 Worker를 실행하는 계정으로 터미널을 여세요. 다음 명령을 실행하면 Chrome for Testing을 다운로드하고, 빠진 라이브러리를 설치하고, 샌드박스를 설정한 다음 브라우저가 시작되는지 확인합니다.

```sh
leapmux daemon worker browser setup
```

브라우저 탭에 표시된 설정 명령을 해당 Worker에서 실행하려면 **Run in Terminal**을 클릭하세요. 직접 실행하려면 **Copy**를 클릭하세요. 터미널은 탭 옆의 플로팅 창으로 열리며, 명령이 끝나면 탭이 자동으로 다시 검사합니다. 휴대폰에서는 터미널이 같은 타일에 열리며, 탭으로 돌아오면 다시 검사합니다.

**Yes**로 답하기 전에 시스템 변경 사항을 검토하세요. 거절하거나 터미널 없이 실행하면 사용자가 직접 실행할 명령이 출력됩니다. 설정 명령을 다시 실행해 결과를 확인하세요. 검사에 성공하면 브라우저 버전이 출력됩니다.

`browser install --dir <path>`를 썼다면 `browser setup --dir`에도 같은 디렉터리를 지정하세요. `--browser-executable`에 설정 명령이 출력한 실행 파일 경로를 지정하세요. `--dir`을 생략하면 설정 명령은 명시적으로 지정한 브라우저를 교체하지 않고 검사합니다.

### Ubuntu 23.10 이상의 샌드박스 {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntu는 Chrome의 샌드박스에 필요한 사용자 네임스페이스를 제한할 수 있습니다. 이 제한이 있는 시스템에서는 LeapMux Desktop의 `.deb` 패키지가 기본 AppArmor 프로필을 설치합니다. 다른 방법으로 설치했거나 캐시 디렉터리를 직접 지정했다면 Worker가 있는 컴퓨터에서 `leapmux daemon worker browser setup`을 실행하세요.

이 프로필은 Chrome for Testing뿐만 아니라 LeapMux 브라우저 디렉터리 안에서 프로필의 경로 패턴에 맞는 모든 프로그램에 사용자 네임스페이스 생성을 허용합니다. [Ubuntu의 브라우저 탭](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu)에서 프로필을 제거하는 명령과 `.deb` 패키지를 제거하면 어떻게 되는지 확인하세요.

### 브라우저를 실행하는 다른 방법 {#other-ways-to-run-the-browser}

**컴퓨터에 설치된 Google Chrome이나 Chromium을 먼저 사용해 보세요.** 이렇게 하면 샌드박스가 켜진 상태로 유지됩니다. LeapMux는 특정 버전의 Chrome for Testing으로 테스트합니다. 컴퓨터에 설치된 버전은 이와 다를 수 있습니다. LeapMux에는 Chrome이나 Chromium이 필요하므로 Firefox는 쓸 수 없습니다. Chromium의 snap 패키지는 테스트하지 않았습니다.

1. Worker가 있는 컴퓨터에서 실행 파일을 찾으세요. Ubuntu 24.04와 26.04에서는 Google Chrome 패키지를 설치해 사용하는 것을 권장합니다. 이 브라우저의 샌드박스는 LeapMux의 AppArmor 프로필 없이도 작동합니다.
2. 아래 표에서 해당하는 설정 파일을 찾아 실행 파일 경로를 추가하세요. 예를 들어 `browser_executable: /opt/google/chrome/chrome`을 추가합니다.
3. 표에 나온 방법으로 다시 시작하고 브라우저 탭을 다시 여세요.

**샌드박스 없이 실행하기**

{{< callout type="warning" >}}
샌드박스가 없으면 악성 페이지가 브라우저의 버그를 이용해 Worker의 계정으로 명령을 실행할 수 있습니다. 그러면 그 계정의 코드와 자격 증명을 읽을 수 있습니다. 컨테이너 안이나 샌드박스를 실행할 수 없는 환경에서만 샌드박스를 끄세요.
{{< /callout >}}

사용하는 구성에 맞는 설정 파일에 `browser_no_sandbox: true`를 추가하세요. 컨테이너에서는 대신 환경 변수를 사용하세요.

| 구성 | 설정 파일 또는 환경 변수 | 다시 시작하는 방법 |
| --- | --- | --- |
| Worker 서비스 | `~/.config/leapmux/worker/worker.yaml` | `leapmux daemon worker restart`를 실행하세요. |
| `leapmux up`으로 시작한 Solo 서비스 | `~/.config/leapmux/solo/solo.yaml` | `leapmux daemon solo restart`를 실행하세요. |
| Solo 모드의 LeapMux Desktop | `~/.config/leapmux/solo/solo.yaml` | 트레이 아이콘이나 메뉴 막대 아이콘의 메뉴에서 **Quit LeapMux**를 선택한 다음 LeapMux Desktop을 다시 여세요. 창만 닫으면 Worker가 계속 실행될 수 있습니다. |
| 컨테이너 | Worker는 `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true`, Solo 모드는 `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` | 새 환경 변수로 컨테이너를 다시 만드세요. |

Windows에서는 `~/.config`를 `%APPDATA%`로 바꾸세요. 경로를 직접 지정하려면 [설정](/docs/self-hosting/configuration/)을 참고하세요.

서비스라면 설정 파일을 수정하지 않고 `leapmux daemon worker restart --browser-no-sandbox`나 `leapmux daemon solo restart --browser-no-sandbox`를 실행해도 됩니다. 서비스는 이 플래그를 저장하며, 플래그는 설정 파일보다 우선합니다. 샌드박스를 다시 켜려면 `--browser-no-sandbox=false`를 지정해 다시 시작하세요.

Distributed 모드에서 LeapMux Desktop이 실행하는 로컬 Worker에는 두 설정 모두 없습니다. Ubuntu에서는 이 컴퓨터에서 `leapmux daemon worker browser setup`을 실행하고 브라우저 탭으로 돌아가세요.

### 컨테이너 {#containers}

태그가 `-browser`로 끝나는 LeapMux 이미지를 사용하세요. 이 이미지에는 브라우저와 그 라이브러리, 그리고 한국어, 중국어, 일본어, 이모지 글꼴이 들어 있습니다. 기본 설정의 컨테이너에서는 브라우저의 샌드박스를 실행할 수 없으므로, 이 이미지는 샌드박스를 끕니다. 그래서 악성 페이지가 컨테이너 안의 모든 것에 접근할 수 있습니다. [컨테이너에서 실행하기](/docs/self-hosting/containers/)를 참고하세요.

자체 이미지에서는 브라우저를 설치하고 `--browser-no-sandbox`로 Worker를 실행하세요.

## 옵션 설정하기 {#set-an-option}

각 옵션은 `leapmux daemon worker start`의 플래그, 설정 파일의 키, 또는 환경 변수로 설정하세요. 그런 다음 Worker를 다시 시작하세요. Solo 모드에 포함된 Worker는 `solo.yaml`에서 같은 키를 읽습니다. 모든 형식과 기본값은 [설정 참조](/docs/self-hosting/configuration-reference/)에 있습니다.

| 하려는 일 | 옵션 |
| --- | --- |
| 이 Worker에서 브라우저 탭 끄기 | `--browser-enabled=false` |
| 브라우저 다운로드 금지 | `--browser-download=false` |
| 다른 브라우저 실행 | `--browser-executable <path>` |
| 사용하지 않는 브라우저를 15분보다 오래 실행 상태로 유지 | `--browser-idle-timeout 4h` |
| 브라우저 탭을 16개보다 많이 또는 적게 허용 | `--browser-max-sessions 32` |
| 이 Mac에서 브라우저 창을 제공하지 않기 | `--browser-window off` |

Distributed 모드에서 LeapMux Desktop이 사용자의 컴퓨터에서 실행하는 Worker는 기본값을 사용합니다. 이 Worker에는 브라우저 옵션이 없습니다.

## 페이지가 접근할 수 있는 범위 {#what-a-page-can-reach}

모든 연결은 Worker에서 시작되므로, 페이지는 Worker가 접근할 수 있는 곳에 접근할 수 있습니다.

- **허용:** Worker의 `localhost`, Worker의 사설 네트워크, 인터넷
- **거부:** 클라우드 제공업체의 메타데이터 주소(`169.254.169.254`)를 포함한 링크 로컬 주소, 이런 메타데이터 서비스의 이름, 멀티캐스트 주소

따라서 페이지는 로그인이 필요 없는 내부 서비스를 열 수 있습니다. Worker는 에이전트와 페이지가 접근할 수 있는 모든 것을 사용해도 되는 네트워크에 두세요.

각 브라우저 탭에는 다음 세 가지 규칙이 더 적용됩니다.

- **이름이 가리키는 주소의 종류는 바뀔 수 없습니다.** 공개 호스트 이름이 나중에 `localhost`나 사설 네트워크를 가리키게 되면 Worker가 연결을 거부합니다. 이 규칙은 DNS 리바인딩이라고 하는 공격을 막습니다.
- **UDP 없음:** 브라우저는 QUIC를 쓰지 않으며, WebRTC에 UDP 연결도 쓰지 않습니다.
- **브라우저 자체 트래픽 없음:** Worker는 Chrome for Testing이 Google에 자체적으로 보내는 요청을 비활성화합니다.

### HTTP 프록시 뒤에서 {#behind-an-http-proxy}

브라우저는 Worker의 `HTTPS_PROXY` 또는 `HTTP_PROXY` 변수에 있는 프록시를 사용합니다. `localhost`와 Worker 자신의 주소를 제외한 모든 호스트에 프록시를 사용합니다. 사설 네트워크의 호스트에 직접 연결하려면 `NO_PROXY`에 그 호스트를 나열하세요.

각 호스트 이름의 주소는 Worker가 아니라 프록시가 조회합니다. Worker는 이 주소를 확인할 수 없으므로, 페이지가 접근하면 안 되는 호스트를 거부하도록 프록시를 설정하세요.

### 다른 Worker의 네트워크 {#the-network-of-another-worker}

사용자는 한 Worker에서 브라우저를 실행하면서, 브라우저의 연결은 자신의 다른 Worker를 통해 나가게 할 수 있습니다. 그러면 그 다른 Worker가 이 섹션의 규칙을 적용합니다. 그 Worker에는 브라우저가 필요 없으며, 그곳에 `--browser-enabled=false`를 설정해도 이런 사용을 막지 못합니다. 막으려면 그 Worker에서 [내 다른 Worker의 접근을 차단하세요](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

## 브라우저가 사용하는 리소스 {#what-a-browser-uses}

공유 브라우저 하나가 Worker의 모든 임시 브라우저 탭을 처리합니다. 활성 상태인 각 영구 프로필은 Worker의 데이터 디렉터리 아래에 전용 `--user-data-dir`을 두고 격리된 자체 Chromium 프로세스를 실행합니다. 브라우저 프로세스는 누군가 탭을 열 때 시작되고, 사용 중인 탭이 없는 상태로 15분이 지나면 중지됩니다. 탭 16개를 쓰면 시스템 메모리를 대략 1.3 GB 사용합니다.

- **탭의 수:** Worker는 브라우저 탭을 16개까지 허용합니다. 탭은 Worker가 시작된 뒤 처음 사용할 때부터 닫을 때까지 개수에 포함되며, 브라우저가 중지되었을 때도 마찬가지입니다.
- **영구 프로필:** 프로필 디렉터리는 Worker의 데이터 디렉터리 아래에 있으며, 브라우저 유휴 중지, 비정상 종료, Worker 재시작 뒤에도 유지됩니다. LeapMux는 사용자가 프로필을 삭제할 때만 프로필 디렉터리를 삭제합니다. 영구 프로필 탭에도 임시 탭과 똑같은 네트워크, 업로드, 탐색, 제어권 전환 보호 기능이 적용됩니다.
- **녹화:** 한 Worker의 모든 녹화는 합해서 최대 500 MB를 사용합니다. 이 한도는 변경할 수 없습니다.
- **탭의 파일:** 탭에서 다운로드한 파일과 녹화 파일은 탭을 닫을 때까지 Worker의 데이터 디렉터리에 남으며, 다시 시작한 뒤에도 마찬가지입니다.

비정상 종료된 뒤에는 누군가 탭을 사용할 때만 브라우저가 다시 시작됩니다.

## Mac의 브라우저 창 {#the-browser-window-on-a-mac}

macOS에서는 사용자가 컴퓨터의 디스플레이에 창을 띄워 페이지를 표시할 수 있습니다. `--browser-window` 설정에는 세 가지 값이 있습니다.

- 기본값인 `auto`는 LeapMux Desktop, Solo 모드, dev 모드에서는 창을 제공하지만, 독립 실행형 Worker에서는 제공하지 않습니다.
- `on`은 모든 Worker에서 창을 제공합니다.
- `off`는 창을 전혀 제공하지 않습니다.

Linux와 Windows에서는 어떤 값을 설정해도 브라우저 창이 없습니다. SSH로만 접속하는 Mac처럼 화면에서 직접 로그인한 사용자가 없는 Mac에서는 브라우저가 창 없이 실행됩니다.

## 문제가 생기면 {#if-something-goes-wrong}

브라우저 탭에 **This Worker cannot run a browser**와 그 이유가 표시됩니다. 가장 흔한 이유는 다음과 같습니다.

- **“Chrome for Testing needs libraries that this system lacks”:** 탭에 표시된 명령을 실행하거나, [컴퓨터 준비하기](#prepare-the-machine)의 안내를 따르세요.
- **AppArmor와 `kernel.apparmor_restrict_unprivileged_userns=1`에 관한 문구:** [Ubuntu 23.10 이상의 샌드박스](#the-sandbox-on-ubuntu-2310-and-later)를 참고하세요.
- **“The browser refuses to run as root with its sandbox”:** `root`가 아닌 사용자로 Worker를 실행하세요.
- **“No browser is installed”:** `leapmux daemon worker browser install`을 실행하거나 `--browser-executable`을 설정하세요.
- **New Browser 버튼이 비활성화된 경우:** 버튼에 포인터를 올려 이유를 확인하세요. LeapMux는 온라인 상태인 Worker 중 브라우저를 실행할 수 있는 것이 하나도 없을 때만 버튼을 비활성화합니다.

브라우저 탭으로 돌아가면 LeapMux가 다시 검사합니다. 탭을 계속 열어 두었다면 **Check Again**을 클릭하세요.

## 관련 문서 {#related}

- [브라우저 탭](/docs/workspace/browser/): 사용자가 브라우저 탭을 쓰는 방법
- [에이전트가 브라우저를 사용하게 하기](/docs/cli/agent-browser/): 에이전트가 읽을 수 있는 것과 할 수 있는 일
- [신뢰 모델](/docs/security/trust-model/): 컴퓨터의 에이전트가 접근할 수 있는 것
