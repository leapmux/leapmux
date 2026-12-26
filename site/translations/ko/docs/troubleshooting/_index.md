---
title: "문제 해결"
description: "화면에 보이는 증상을 찾고, 아무것도 바꾸지 않는 방법으로 확인한 뒤, 해결 방법이 있는 페이지로 이동하세요. 로그의 위치와 문제를 신고하는 방법도 설명합니다."
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

이 페이지의 표에서 지금 겪는 증상을 찾아 옆에 적힌 대로 확인하세요. 그다음 증상을 클릭하면 해결 방법이 열립니다. 어떤 확인을 실행해도 구성은 바뀌지 않습니다.

## 가장 흔한 문제 {#the-most-frequent-problems}

아래 확인에는 `leapmux` 명령이 필요하지 않습니다.

| 증상 | 먼저 확인할 것 |
| --- | --- |
| [런처에 "No agents available"이 표시되거나, 사용하려는 에이전트가 없음](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | LeapMux에서 터미널 탭을 열고 그곳에서 에이전트를 시작해 보세요. 예를 들어 `claude`를 실행합니다. |
| [창을 닫았더니 에이전트가 종료됨](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | **Preferences → Desktop**에서 **Menu bar icon**(macOS) 또는 **Tray icon**이 켜져 있는지 확인하세요. |
| [메시지를 보내도 에이전트가 아무 일도 하지 않음](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | 채팅의 메시지 입력란인 컴포저 위를 보세요. 에이전트가 무언가를 묻고 있는지, 대기열이 일시 정지되어 있는지 확인하세요. |
| [**Workers** 섹션에서 컴퓨터에 빨간색 점이 표시됨](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | 컴퓨터가 켜져 있고, 절전 모드가 아니며, 네트워크에 연결되어 있는지 확인하세요. |
| [LeapMux Desktop이 연결되지 않음](/docs/troubleshooting/desktop-app/) | **Connect** 버튼 아래의 메시지를 읽으세요. |

## 알맞은 페이지 찾기 {#find-the-right-page}

```mermaid
flowchart TD
  Open{"LeapMux가 열립니까?"}
  Open -- "아니요, 데스크톱 앱이 열리지 않습니다" --> Desktop["LeapMux Desktop"]
  Open -- "아니요, 웹 페이지가 열리지 않습니다" --> Services["서비스와 컨테이너"]
  Open -- "로그인할 수 없습니다" --> Auth["로그인과 데이터"]
  Open -- "예" --> Machine{"컴퓨터가 연결되어 있습니까?"}
  Machine -- "아니요" --> Network["컴퓨터와 네트워크"]
  Machine -- "예" --> What{"무엇이 작동하지 않습니까?"}
  What -- "에이전트 또는 터미널" --> Agents["에이전트와 터미널"]
  What -- "아티팩트 또는 아티팩트 미리 보기" --> Artifacts["아티팩트"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

왼쪽 사이드바의 **Workers** 섹션에 초록색 점이 있으면 그 컴퓨터가 연결되어 있다는 뜻입니다.

## 확인할 컴퓨터 알아보기 {#know-which-machine-to-check}

LeapMux는 세 구성 요소로 이루어지며, 각 구성 요소가 서로 다른 컴퓨터에서 실행될 수 있습니다. 확인은 문제와 관련된 컴퓨터에서 해야만 도움이 됩니다.

| 구성 요소 | 역할 | 실행되는 위치 |
| --- | --- | --- |
| 앱 | 탭 표시 | 지금 사용 중인 컴퓨터나 휴대폰 |
| Worker | 에이전트와 터미널 실행 | 코드가 있는 컴퓨터 |
| Hub | 앱과 Worker 연결, 계정 보관 | 서버 |

LeapMux Desktop을 Solo 모드로 사용하거나 `leapmux up`을 사용하면 세 구성 요소가 모두 컴퓨터 한 대에서 실행됩니다.

[`leapmux` 명령](/docs/cli/cli-guide/)이 있으면 지금 사용 중인 컴퓨터에서 `leapmux doctor`부터 실행하세요. 이 명령은 Hub, 로그인 상태, 컴퓨터의 키, 연결된 각 컴퓨터를 확인합니다. LeapMux의 터미널 탭에서는 이 명령을 바로 사용할 수 있지만, `.AppImage` 버전의 LeapMux Desktop은 예외입니다.

`leapmux doctor`가 "no local daemon running"을 출력할 수 있습니다. LeapMux Desktop을 사용하거나 Hub가 다른 컴퓨터에서 실행될 때는 정상입니다.

## LeapMux Desktop {#leapmux-desktop}

앱을 실행하는 컴퓨터에서 확인하세요. 모든 해결 방법은 [LeapMux Desktop 문제 해결하기](/docs/troubleshooting/desktop-app/)에 있습니다.

| 증상 | 먼저 확인할 것 |
| --- | --- |
| [앱이 열리지 않음](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | macOS와 Linux에서는 터미널에서 앱을 시작하고 출력을 읽으세요. |
| [**Connect**를 클릭할 수 없고, 앱이 전체 디스크 접근 권한을 요청함](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | 시스템 설정 → 개인정보 보호 및 보안 → 전체 디스크 접근 권한(Full Disk Access)을 열고, LeapMux Desktop이 켜져 있는지 확인하세요. |
| ["the data directory is in use by another instance"](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| ["cannot reach Hub"](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | 같은 주소를 웹 브라우저에서 여세요. |
| [앱이 잘못된 Hub로 열림](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | 로그인 페이지에서 "Hub:" 뒤의 주소를 읽으세요. |
| [Linux에서 트레이 아이콘이 표시되지 않음](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | **Preferences → Desktop**에서 **Tray icon** 아래의 메시지를 읽으세요. |
| [LeapMux 밖의 터미널에서 `leapmux`를 찾지 못함](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | macOS에서는 **Preferences → Developer Tools**의 **Terminal** 열을 보고, 이 컴퓨터의 스위치가 켜져 있는지 확인하세요. |

## 에이전트와 터미널 {#agents-and-terminals}

모든 해결 방법은 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/)에 있습니다.

| 증상 | 먼저 확인할 것 | 확인할 위치 |
| --- | --- | --- |
| [런처에 에이전트가 없음](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | 로그인한 컴퓨터 중 하나 |
| [에이전트가 시작되지 않음](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | 터미널 탭에서 같은 에이전트를 시작하고 오류를 읽으세요. | 에이전트를 실행하는 컴퓨터 |
| [ZCode에 보내는 첫 메시지가 실패할 때](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | ZCode 데스크톱 앱을 열고, 로그인되어 있는지 확인하세요. | 에이전트를 실행하는 컴퓨터 |
| [명령이나 API 키가 터미널에서는 작동하지만 에이전트에서는 작동하지 않음](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | LeapMux에서 새 터미널 탭을 열고 그 명령을 실행하세요. | 에이전트를 실행하는 컴퓨터 |
| [탭이 사라진 경우](/docs/workspace/tabs/#a-tab-is-gone) | 탭 표시줄의 화살표 메뉴를 열고, **Reopen Closed Tab**을 클릭할 수 있는지 확인하세요. | 앱 |
| [터미널에 입력할 수 없고 "Press Enter to restart"가 표시될 때](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | 셸이 종료된 상태입니다. 메시지 위에 있는 줄을 읽으세요. | 앱 |
| [런처에 사용하려는 셸이 없음](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | 로그인한 컴퓨터 중 하나 |
| [`leapmux`가 "no Hub selected"를 출력할 때](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | 오류가 난 탭이나 터미널 |
| ["This Worker cannot run a browser"](/docs/self-hosting/worker-browser/) | 탭에서 이 메시지 아래에 표시된 이유를 확인하세요. | 앱 |

## 컴퓨터와 네트워크 {#machines-and-network}

모든 해결 방법은 [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/)에 있습니다.

컴퓨터가 오프라인이면 다음을 순서대로 확인하세요. `https://hub.example.com`은 사용하는 Hub의 주소로 바꾸세요.

1. 로그인한 컴퓨터 중 하나에서 `leapmux worker list`를 실행하면 Hub에 어떤 컴퓨터가 보이는지 알 수 있습니다.
2. 문제가 있는 컴퓨터에서 `leapmux daemon worker status`를 실행하면 Worker가 실행 중인지, 그리고 등록되어 있는지 알 수 있습니다.
3. 문제가 있는 컴퓨터에서 `leapmux daemon worker logs -n 100`을 실행하면 연결하지 못하는 이유를 알 수 있습니다.
4. 문제가 있는 컴퓨터에서 `curl -sI https://hub.example.com/`을 실행하면 Hub가 응답하는지 알 수 있습니다.

SSH로 추가한 컴퓨터라면 두 번째와 세 번째 확인 대신, 로그인한 컴퓨터에서 `leapmux ssh list`를 실행하세요. 그다음 [컴퓨터가 SSH로 연결되지 않을 때](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)를 참고하세요.

| 증상 | 먼저 확인할 것 | 확인할 위치 |
| --- | --- | --- |
| [Hub가 등록 키를 거부함](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | 관리자의 컴퓨터 |
| ["Worker public key changed"](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | 메시지가 표시되는 컴퓨터 |
| ["SSH host key changed"](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>`를 실행하면 이전 키가 출력됩니다. | SSH 연결을 여는 컴퓨터 |
| [컴퓨터에 "Connection interrupted"가 표시됨](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | 지금 사용 중인 컴퓨터가 절전 모드에 들어갔거나 네트워크가 바뀌었는지 확인하세요. | 앱 |
| [컴퓨터의 로그에 HTTP 401 또는 403이 있음](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | 문제가 있는 컴퓨터 |
| [페이지는 열리지만 터미널이 비어 있음](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | 서버 |
| [프록시를 거치면 계속 다시 로그인해야 함](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | 관리자의 컴퓨터 |
| [모든 세션에 프록시의 주소가 표시됨](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | **Preferences → Administration → Network Access**에서 신뢰하는 프록시를 확인하세요. | 앱(관리자 계정) |

## 로그인과 데이터 {#sign-in-and-data}

모든 해결 방법은 [로그인과 데이터 문제 해결하기](/docs/troubleshooting/auth-and-data/)에 있습니다.

| 증상 | 먼저 확인할 것 | 확인할 위치 |
| --- | --- | --- |
| [Hub가 비밀번호를 거부함](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | 관리자의 컴퓨터 |
| [LeapMux가 첫 관리자를 만들라고 요청함](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | 새로 설치한 Hub인지 확인하세요. 새 Hub가 아니라면 빈 데이터 디렉터리로 시작된 것입니다. | 서버 |
| [로그인 페이지에 **Sign Up** 링크가 없음](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | 관리자의 컴퓨터 |
| [패스키를 사용할 수 없음](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Hub의 주소가 HTTPS를 사용하는지, 그리고 IP 주소가 아니라 호스트 이름으로 되어 있는지 확인하세요. | 앱 |
| [브라우저에 패스키가 나타나지 않음](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | 패스키가 이 기기에 있는지, 아니면 다른 기기에 있는지 확인하세요. | 브라우저 |
| [로그인 제공자로 로그인할 수 없거나, 제공자의 버튼이 없음](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | 관리자의 컴퓨터 |
| [명령이나 앱에서 `permission_denied` 오류가 발생함](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | 명령을 실행하는 컴퓨터 |
| [앱에서 `invalid_grant` 오류가 발생함](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | 로그인한 컴퓨터 중 하나 |
| [다시 시작한 뒤 워크스페이스가 사라짐](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`를 실행하거나, `docker inspect <container>`로 볼륨을 확인하세요. | 서버 |
| [백업을 복원한 뒤 Hub가 시작되지 않음](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | 서버 |
| [브라우저 또는 앱의 로컬 저장소가 손상됨](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | **Menu → Troubleshooting…**\ 을 열고 로컬 저장소를 초기화하세요. | 앱 |

## 서비스와 컨테이너 {#services-and-containers}

서비스나 컨테이너가 실행되는 컴퓨터에서 확인하세요. `<mode>`는 `solo`, `hub`, `worker`, `dev` 중 하나입니다. 모든 해결 방법은 [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/)에 있습니다.

| 증상 | 먼저 확인할 것 |
| --- | --- |
| ["Startup wait expired"](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| ["Shutdown could not be confirmed."](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [재부팅하거나 비정상 종료된 뒤 LeapMux가 실행되지 않을 때](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [Windows 비밀번호를 바꾼 뒤 서비스가 시작되지 않음](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| ["the data directory … belongs to …"](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [4327번 포트가 사용 중임](/docs/troubleshooting/services-and-containers/#address-already-in-use) | macOS와 Linux에서는 `sudo lsof -nP -iTCP:4327`, Windows에서는 `netstat -ano` |
| [다른 컴퓨터나 휴대폰에서 LeapMux를 열 수 없음](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status`가 주소를 표시합니다. `127.0.0.1`이 들어간 주소는 같은 컴퓨터에서만 작동합니다. |
| [컨테이너가 바로 종료되거나 데이터를 쓰지 못함](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## 아티팩트 {#artifacts}

모든 해결 방법은 [아티팩트 문제 해결하기](/docs/troubleshooting/artifacts/)에 있습니다.

| 증상 | 먼저 확인할 것 | 확인할 위치 |
| --- | --- | --- |
| [에이전트가 아티팩트를 게시하지 못함](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | 같은 컴퓨터의 터미널 탭 |
| [CSV 또는 TSV 표에 오류가 표시됨](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | 메시지에 표시된 레코드 번호를 확인하세요. | 앱 |
| ["Cannot open the artifact link"](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | 링크를 만든 계정으로 로그인되어 있는지 확인하세요. | 앱 |
| [HTML 미리 보기가 정적인 페이지로만 표시됨](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | 미리 보기 위의 메시지를 읽으세요. | 앱 |

## 에이전트에 원인 찾기 맡기기 {#ask-an-agent-to-find-the-cause}

LeapMux의 에이전트가 이런 확인을 대신 실행할 수 있습니다. 문제가 있는 컴퓨터에서 에이전트를 열고 아래 프롬프트를 보내세요. 마지막 줄에는 문제를 설명하세요.

{{< copy-prompt label="코딩 에이전트에 LeapMux 진단을 맡기는 프롬프트" >}}
https://leapmux.dev/docs/troubleshooting/index.md 페이지를 읽고, LeapMux가 예상대로 작동하지 않는 이유를 찾으세요. 읽기 전용 명령만 실행하고, 아무것도 변경하지 마세요. 원인, 근거, 해결 방법을 알려 주세요. 문제는 다음과 같습니다:
{{< /copy-prompt >}}

## 로그 찾기 {#find-the-logs}

| 실행 대상 | 로그를 읽는 방법 |
| --- | --- |
| LeapMux Desktop | **Menu** 버튼(☰)을 클릭하고 **About LeapMux Desktop…**\ 을 선택한 다음 **Open Log Folder**를 클릭하세요. [앱이 열리지 않을 때](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)는 폴더를 직접 여세요. |
| `leapmux up` | `leapmux daemon solo logs` |
| Worker | `leapmux daemon worker logs` |
| Hub | `leapmux daemon hub logs` |
| 컨테이너 | `docker logs <container>` |

해당 구성 요소가 실행되는 컴퓨터에서 명령을 실행하세요. 더 많은 줄을 보려면 `-n 500`을 추가하고, 새로 기록되는 줄을 바로 보려면 `-f`를 추가하세요. `leapmux up`, Worker, Hub의 로그 파일은 `~/.local/state/leapmux/<mode>/logs/`에 있으며, Windows에서는 `%LOCALAPPDATA%\leapmux\state\<mode>\logs`에 있습니다.

백그라운드 서비스의 로그로 문제의 원인을 알 수 없으면 LeapMux가 더 자세한 내용을 기록하게 하세요. 이때 Worker의 로그에는 채팅의 텍스트와 파일의 내용도 들어가므로 로그를 공개하지 마세요. 다음 단계에서 `<mode>`는 `solo`, `hub`, `worker` 중 하나입니다.

1. 3단계에서 다시 시작하면 그 컴퓨터의 에이전트와 터미널이 종료되므로, 먼저 작업이 끝날 때까지 기다리세요. Hub를 다시 시작할 때는 에이전트가 종료되지 않습니다.
2. [설정 파일](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`에 `log_level: debug` 줄을 추가하세요. 파일이 없으면 새로 만드세요.
3. `leapmux daemon <mode> restart`를 실행하세요.
4. 문제가 생긴 작업을 반복하고 로그를 다시 읽으세요.
5. 추가한 줄을 지우고 한 번 더 다시 시작하세요. 그러지 않으면 LeapMux가 디버그 로그를 계속 기록합니다.

## 문제 신고하기 {#report-a-problem}

[GitHub에서 이슈를 열고](https://github.com/leapmux/leapmux/issues) 다음 정보를 적으세요.

1. 어떤 작업을 했는지, 어떤 결과를 예상했는지, 실제로는 어떻게 되었는지 적으세요. 메시지는 그대로 복사하세요.
2. 버전을 적으세요. `leapmux version`을 실행하거나, **Menu** 버튼(☰)을 클릭하고 **About LeapMux Desktop…**\ 을 선택하면 확인할 수 있습니다. 웹 브라우저에서는 **About…**\ 을 선택하세요.
3. 운영체제와 LeapMux를 실행하는 방식을 적으세요. LeapMux Desktop, `leapmux up`, 컨테이너, 직접 운영하는 Hub 중 하나입니다.
4. 문제가 발생한 시각의 로그를 첨부하세요.

이슈는 누구나 읽을 수 있으므로, 먼저 비밀번호, 토큰, 비공개 경로를 지우세요.
